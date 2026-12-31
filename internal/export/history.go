package export

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/chance"
	"github.com/AkileshD/Eco-BPF-real-/internal/energy"
	"github.com/AkileshD/Eco-BPF-real-/internal/gohttp"
	"github.com/AkileshD/Eco-BPF-real-/internal/owner"
	"github.com/AkileshD/Eco-BPF-real-/internal/service"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

// History keeps every interval on disk for as long as its size limit allows, so a past
// spike can still be looked at after a restart (S28).
//
// It writes one file a minute. A minute of stacks is mostly the same names again and
// again, so a table of names plus gzip makes it small. A file holds two JSON values
// (zcat shows them): the minute's summary, which is all that /history and /programs read,
// and what went into the attribution of each interval. Reading an interval back runs the
// same code as the live agent, so the joules are the same.
//
// A crash loses at most the minute that was not on disk yet.
type History struct {
	// NoSync does not wait until a minute is on the disk. It is for made-up minutes, which
	// come thousands at a time and are no loss in a crash.
	NoSync bool

	dir   string
	limit int64
	space func(dir string) (free, all int64, err error) // of the disk. Tests replace it

	mu       sync.Mutex
	files    []historyFile // oldest first
	used     int64
	minute   *minute       // being collected
	err      error         // why the last minute could not be saved
	clockSet time.Duration // see Meta
}

// historyFile is one saved minute. Its name is the time it starts at, in UTC. If the times in
// it are different, the clock was set after it was written, and all of them are off by that.
type historyFile struct {
	name  string
	start time.Time
	size  int64
	ours  bool // saved since the agent started
}

const (
	historyName  = "20060102T150405.000Z.json.gz"
	historyDraft = "unfinished" // becomes a historyFile once it is written
	historyTop   = 10           // the functions that used the most, in a summary
	historyEach  = 3            // and as many of each of the historyTop biggest programs
	historyMost  = 200          // programs in a summary; hardly any minute has more
	historyPages = 50           // pages of each web server; a bot can ask for any number of them

	// A minute ends early if nothing was recorded for this long: the computer slept.
	historyGap = 30 * time.Second

	// The history stops growing if less than this is free on the disk, or less than a twentieth
	// of a small disk. It is only a guest on somebody's server.
	historyKeepFree = 1 << 30
)

// OpenHistory uses dir for the history, and never more than limit bytes of it. It keeps
// what an earlier run saved there.
func OpenHistory(dir string, limit int64) (*History, error) {
	h := &History{dir: dir, limit: limit, space: diskSpace, minute: newMinute()}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir) // sorted by name, so by time
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		start, notOurs := time.Parse(historyName, e.Name())
		info, err := e.Info()
		if notOurs != nil || err != nil {
			continue
		}
		h.files = append(h.files, historyFile{name: e.Name(), start: start, size: onDisk(info.Size())})
		h.used += onDisk(info.Size())
	}
	// Find out now, not in a minute, whether the folder can be written.
	draft := filepath.Join(dir, historyDraft)
	if err := os.WriteFile(draft, nil, 0o600); err != nil {
		return nil, err
	}
	return h, errors.Join(os.Remove(draft), h.makeRoom(0))
}

// Name implements Exporter.
func (h *History) Name() string { return "history" }

// Export implements Exporter. The file is written once the minute is full.
func (h *History) Export(m Meta, res energy.Result) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if m.ClockSet != h.clockSet {
		h.move(m.ClockSet - h.clockSet)
		h.clockSet = m.ClockSet
	}
	var err error
	if len(h.minute.Intervals) > 0 && m.End.Add(-m.Dt).Round(0).Sub(h.minute.summary.To) > historyGap {
		err = h.save()
	}
	h.minute.add(m, res)
	if h.minute.summary.Seconds >= 60 {
		err = errors.Join(err, h.save())
	}
	if err != nil {
		return fmt.Errorf("a minute was not saved: %w", err)
	}
	return nil
}

// move gives everything from this run the time it would have now, after the clock was set.
func (h *History) move(by time.Duration) {
	m := h.minute
	m.summary.From, m.summary.To = m.summary.From.Add(by), m.summary.To.Add(by)
	m.Intervals = slices.Clone(m.Intervals) // Between can be reading the old ones
	m.moveIntervals(by)
	for i := range h.files {
		if by > 0 { // the newest first, so that no file gets the name of one that has not moved yet
			i = len(h.files) - 1 - i
		}
		f := &h.files[i]
		if !f.ours {
			continue
		}
		start := f.start.Add(by)
		if name := start.UTC().Format(historyName); os.Rename(filepath.Join(h.dir, f.name), filepath.Join(h.dir, name)) == nil {
			f.name, f.start = name, start
		}
	}
	h.sort()
}

func (h *History) sort() {
	slices.SortStableFunc(h.files, func(a, b historyFile) int { return a.start.Compare(b.start) })
}

// Close writes the last minute, full or not.
func (h *History) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.save()
}

// save writes the collected minute and starts the next one. A minute that can't be
// written is lost: keeping it would only fill the memory instead of the disk.
func (h *History) save() error {
	if len(h.minute.Intervals) == 0 {
		return nil
	}
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	enc := json.NewEncoder(z)
	h.err = errors.Join(enc.Encode(h.minute.finish()), enc.Encode(h.minute.fewerPages()), z.Close())
	if h.err == nil {
		h.err = h.write(h.minute.summary.From, b.Bytes())
	}
	h.minute = newMinute()
	return h.err
}

// write makes room first, so the folder stays under the limit all the time.
func (h *History) write(start time.Time, data []byte) error {
	f := historyFile{name: start.UTC().Format(historyName), start: start, size: onDisk(int64(len(data))), ours: true}
	if f.size > h.limit {
		return fmt.Errorf("a minute of history needs %d bytes, and the limit is %d", f.size, h.limit)
	}
	if err := h.makeRoom(f.size); err != nil {
		return err
	}
	draft := filepath.Join(h.dir, historyDraft)
	if err := writeFile(draft, data, !h.NoSync); err != nil {
		os.Remove(draft)
		return err
	}
	if err := os.Rename(draft, filepath.Join(h.dir, f.name)); err != nil {
		return err
	}
	h.files = append(h.files, f)
	h.used += f.size
	if n := len(h.files); n > 1 && start.Before(h.files[n-2].start) {
		h.sort() // an earlier run had another clock
	}
	return nil
}

// makeRoom deletes the oldest minutes until size more bytes fit. On a disk that is nearly full,
// a new minute only gets the place of old ones.
func (h *History) makeRoom(size int64) error {
	limit := h.limit
	free, all, err := h.space(h.dir)
	if err == nil && free-size < min(historyKeepFree, all/20) {
		limit = min(limit, h.used)
	}
	for h.used+size > limit {
		if len(h.files) == 0 {
			return fmt.Errorf("the disk is nearly full (%d MB free)", free>>20)
		}
		oldest := h.files[0]
		if err := os.Remove(filepath.Join(h.dir, oldest.name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		h.files = h.files[1:]
		h.used -= oldest.size
	}
	return nil
}

// Between returns the intervals of a time span, oldest first, by the same rule as Select.
func (h *History) Between(from, to time.Time) ([]Interval, error) {
	h.mu.Lock()
	files, unsaved := h.overlapping(from, to), *h.minute // its slices only ever grow
	h.mu.Unlock()
	var out []Interval
	for _, f := range files {
		var m minute
		err := h.read(f, &m.summary, &m)
		if errors.Is(err, fs.ErrNotExist) {
			continue // it made room for a new minute just now
		}
		if err != nil {
			return nil, err
		}
		out = append(out, m.between(from, to)...)
	}
	return append(out, unsaved.between(from, to)...), nil
}

// Minutes returns the summaries of the saved minutes of a time span, oldest first, and
// how many files could not be read.
func (h *History) Minutes(from, to time.Time) (minutes []api.HistoryMinute, unreadable int) {
	h.mu.Lock()
	files := h.overlapping(from, to)
	h.mu.Unlock()
	minutes = []api.HistoryMinute{}
	for _, f := range files {
		var s api.HistoryMinute
		err := h.read(f, &s, nil)
		switch {
		case errors.Is(err, fs.ErrNotExist): // it made room for a new minute just now
		case err != nil:
			unreadable++
		case s.To.After(from):
			s.Programs = biggest(s.Programs)
			minutes = append(minutes, s)
		}
	}
	return minutes, unreadable
}

// biggest adds up the programs with the same name, whatever file they run, and returns the
// ones that used the most.
func biggest(programs []api.HistoryProgram) []api.HistoryProgram {
	at := map[string]int{}
	var out []api.HistoryProgram
	for _, p := range programs {
		if _, seen := at[p.Comm]; !seen {
			at[p.Comm] = len(out)
			out = append(out, api.HistoryProgram{Comm: p.Comm})
		}
		out[at[p.Comm]].EnergyJ += p.EnergyJ
	}
	slices.SortFunc(out, func(a, b api.HistoryProgram) int {
		return cmp.Or(cmp.Compare(b.EnergyJ, a.EnergyJ), cmp.Compare(a.Comm, b.Comm))
	})
	return out[:min(historyTop, len(out))]
}

// Programs returns every program that ran in a time span, out of the saved minutes that
// start in it, so two spans in a row never count a minute twice. With points > 0, each comes
// with its power over time, in about that many values.
func (h *History) Programs(from, to time.Time, points int) api.ProgramsResponse {
	h.mu.Lock()
	files := h.overlapping(from, to)
	h.mu.Unlock()
	r := api.ProgramsResponse{From: from, To: to, Programs: []api.Program{}}
	type key struct{ comm, file string }
	programs := map[key]*api.Program{}
	type use struct { // of a program in one part of the curve
		p      *api.Program
		part   int
		joules float64
	}
	var uses []use
	c := newCurve(max(1, int(to.Sub(from)/time.Minute)), max(1, points), 1)
	for _, f := range files {
		if f.start.Before(from) {
			continue
		}
		var s savedSummary
		err := h.read(f, &s, nil)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			r.Unreadable++
			continue
		}
		if s.Programs == nil {
			continue // saved before S36
		}
		r.Seconds += s.Seconds
		r.PackageJ += s.PackageJ
		part := 0
		if points > 0 {
			part = c.part(int(s.From.Unix()/60), s.To, s.Seconds)
			c.add(&c.Package, part, s.PackageJ)
			c.add(&c.Idle, part, s.PackageJ-s.ActiveJ)
			c.add(&c.Shown, part, s.ActiveJ)
		}
		for _, p := range s.Programs {
			k := key{p.Comm, p.File}
			sum := programs[k]
			if sum == nil {
				sum = &api.Program{Comm: p.Comm, File: p.File, Services: []string{}, First: s.From}
				programs[k] = sum
			}
			sum.Seconds += s.Seconds
			sum.EnergyJ += p.EnergyJ
			if points > 0 {
				uses = append(uses, use{sum, part, p.EnergyJ})
			}
			sum.Last = s.To
			for _, name := range p.Services {
				if !slices.Contains(sum.Services, name) {
					sum.Services = append(sum.Services, name)
				}
			}
		}
	}
	all := slices.SortedFunc(maps.Values(programs), func(a, b *api.Program) int {
		return cmp.Or(cmp.Compare(b.EnergyJ, a.EnergyJ), cmp.Compare(a.Comm, b.Comm), cmp.Compare(a.File, b.File))
	})
	if points > 0 {
		r.Curve = c.finish()
		// A build server can run 100,000 programs a day. The small ones get no curve then.
		drawn := map[*api.Program]bool{}
		for _, p := range all[:min(len(all), maxValues/max(1, len(c.Times)))] {
			drawn[p] = true
		}
		for _, u := range uses {
			if drawn[u.p] {
				c.add(&u.p.Curve, u.part, u.joules)
			}
		}
		for p := range drawn {
			c.watts(&p.Curve)
		}
	}
	for _, p := range all {
		slices.Sort(p.Services)
		r.Programs = append(r.Programs, *p)
	}
	return r
}

// overlapping returns the files that can hold intervals between from and to. A name only
// says when a minute starts, so it ends no later than where the next one starts.
func (h *History) overlapping(from, to time.Time) []historyFile {
	var out []historyFile
	for i, f := range h.files {
		if f.start.Before(to) && (i+1 == len(h.files) || h.files[i+1].start.After(from)) {
			out = append(out, f)
		}
	}
	return out
}

// read reads a file's summary (a *savedSummary, or the *api.HistoryMinute in it if that is all
// that is needed) and, unless m is nil, the minute itself.
func (h *History) read(f historyFile, summary any, m *minute) error {
	file, err := os.Open(filepath.Join(h.dir, f.name))
	if err != nil {
		return err
	}
	defer file.Close()
	z, err := gzip.NewReader(file)
	if err == nil {
		dec := json.NewDecoder(z)
		err = dec.Decode(summary)
		if err == nil && m != nil {
			err = dec.Decode(m)
			if err == nil {
				_, err = io.Copy(io.Discard, z) // reaches gzip's checksum
			}
		}
	}
	if err != nil {
		return fmt.Errorf("%s: %w", file.Name(), err)
	}
	s, ok := summary.(*api.HistoryMinute)
	if !ok {
		s = &summary.(*savedSummary).HistoryMinute
	}
	if by := f.start.Sub(s.From); by.Abs() >= time.Millisecond { // a name has no more than milliseconds
		s.From, s.To = s.From.Add(by), s.To.Add(by)
		if m != nil {
			m.moveIntervals(by)
		}
	}
	return nil
}

// Health describes the history for /health.
func (h *History) Health() *api.HistoryHealth {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := &api.HistoryHealth{LimitBytes: h.limit, UsedBytes: h.used, Minutes: len(h.files)}
	if len(h.files) > 0 {
		oldest := h.files[0].start
		out.Oldest = &oldest
	}
	if h.err != nil {
		out.LastError = h.err.Error()
	}
	return out
}

// savedSummary is what a history file starts with.
type savedSummary struct {
	api.HistoryMinute
	Programs []savedProgram `json:"programs"` // every program that ran, by energy descending; files from before S36 have none
}

type savedProgram struct {
	Comm     string   `json:"comm"`
	File     string   `json:"file"`
	Services []string `json:"services"`
	EnergyJ  float64  `json:"energy_j"`
}

// minute is what a history file holds behind its summary.
type minute struct {
	Names     [][2]string       `json:"names"`     // every function once, and the file it is in
	Services  []service.Service `json:"services"`  // every service once; files from before S30 have none
	Stacks    []savedStack      `json:"stacks"`    // every stack once
	Pages     []savedPage       `json:"pages"`     // every page of a web server once; null if the agent did not look, or was older than that
	Intervals []savedInterval   `json:"intervals"` // oldest first

	summary  api.HistoryMinute
	names    map[[2]string]int           // number in Names
	services map[service.Service]int     // number in Services
	stacks   map[string]int              // number in Stacks
	pages    map[savedPage]int           // number in Pages
	joules   []float64                   // of each stack, over the minute
	programs map[[2]string]*savedProgram // by comm and file
}

type savedStack struct {
	PID     uint32 `json:"pid"`
	Comm    string `json:"comm"`
	Service int    `json:"service"` // number in Services
	Frames  []int  `json:"frames"`  // numbers in Names, root first
}

// savedPage is one kind of request to one web server.
type savedPage struct {
	PID    uint32 `json:"pid"`
	Method string `json:"method,omitempty"`
	Host   string `json:"host,omitempty"`
	Path   string `json:"path,omitempty"`
	Other  bool   `json:"other,omitempty"` // all those that have no entry of their own
}

// savedInterval is what energy.Compute needs to work the interval out again.
type savedInterval struct {
	Seq       uint64     `json:"seq"`
	Start     time.Time  `json:"start"`
	End       time.Time  `json:"end"`
	PackageUJ uint64     `json:"package_uj"`
	IdleWatts float64    `json:"idle_watts"`
	Event     string     `json:"event"`
	Source    string     `json:"source"`
	CPUs      int        `json:"cpus"`
	Health    api.Health `json:"health"`
	// Stacks has three numbers for each stack: which one of minute.Stacks, its sample weight,
	// and how many samples of equal size that is. Files from before S48 have no third one.
	Stacks [][3]uint64 `json:"stacks"`
	// Requests has four numbers for each page: which one of minute.Pages, how many requests for
	// it began, their energy in µJ, and how many samples of equal size that is.
	Requests [][4]uint64 `json:"requests,omitempty"`
}

func newMinute() *minute {
	return &minute{names: map[[2]string]int{}, services: map[service.Service]int{}, stacks: map[string]int{}, pages: map[savedPage]int{}, programs: map[[2]string]*savedProgram{}}
}

func (m *minute) moveIntervals(by time.Duration) {
	for i := range m.Intervals {
		iv := &m.Intervals[i]
		iv.Start, iv.End = iv.Start.Add(by), iv.End.Add(by)
	}
}

func (m *minute) add(meta Meta, res energy.Result) {
	start, end := meta.End.Add(-meta.Dt).Round(0), meta.End.Round(0) // see NewInterval
	s := &m.summary
	if len(m.Intervals) == 0 {
		s.From = start
	}
	s.To = end
	s.PackageJ += res.PackageJ
	s.ActiveJ += res.ActiveJ
	if secs := meta.Dt.Seconds(); secs > 0 {
		s.Seconds += secs
		s.PeakWatts = max(s.PeakWatts, res.PackageJ/secs)
	}

	type function struct {
		pid  uint32
		name string
	}
	module := make(map[function]string, len(res.Rows))
	for _, r := range res.Rows {
		module[function{r.PID, r.Function}] = r.Module
	}
	process := make(map[uint32]savedStack, len(res.Processes)) // without frames
	for _, p := range res.Processes {
		svc := meta.Services.Of(p.CgroupID)
		process[p.PID] = savedStack{PID: p.PID, Comm: p.Comm, Service: number(&m.Services, m.services, svc)}
		file := "?"
		if meta.File != nil {
			file = meta.File(p.PID)
		}
		m.addProgram(p.Comm, file, svc.Name, p.EnergyJ)
	}
	iv := savedInterval{
		Seq: meta.Seq, Start: start, End: end, PackageUJ: uint64(res.Report.PackageUJ), IdleWatts: meta.IdleWatts,
		Event: meta.Event, Source: meta.Source, CPUs: meta.CPUs, Health: meta.Health,
		Stacks: make([][3]uint64, 0, len(res.Report.Stacks)),
	}
	for _, st := range res.Report.Stacks {
		s := process[st.TGID]
		key := fmt.Sprint(s.PID, " ", s.Service, " ", s.Comm, "\x00", strings.Join(st.Frames, "\x00"))
		n, seen := m.stacks[key]
		if !seen {
			n = len(m.Stacks)
			m.stacks[key] = n
			for _, f := range st.Frames {
				s.Frames = append(s.Frames, number(&m.Names, m.names, [2]string{f, module[function{st.TGID, f}]}))
			}
			m.Stacks = append(m.Stacks, s)
			m.joules = append(m.joules, 0)
		}
		m.joules[n] += st.EnergyUJ / 1e6
		iv.Stacks = append(iv.Stacks, [3]uint64{uint64(n), st.Weight, st.Basis.Equal(st.EnergyUJ)})
	}
	if meta.Requests != nil && m.Pages == nil {
		m.Pages = []savedPage{}
	}
	for _, r := range requestsOf(meta.Requests, res.Report) {
		page := savedPage{r.TGID, r.Method, r.Host, r.Path, r.Other}
		if uj := uint64(math.Round(1e6 * r.EnergyJ)); r.Count > 0 || uj > 0 {
			iv.Requests = append(iv.Requests, [4]uint64{uint64(number(&m.Pages, m.pages, page)), r.Count, uj, r.Basis.Equal(r.EnergyJ)})
		}
	}
	m.Intervals = append(m.Intervals, iv)
}

// fewerPages is the minute to save. It keeps the pages of each web server that used the most,
// and makes one of all others. The minute itself stays as it is: Between can be reading it.
func (m *minute) fewerPages() minute {
	out := *m
	if m.Pages == nil {
		return out
	}
	uj := make([]uint64, len(m.Pages)) // of each page
	order := make([]int, len(m.Pages))
	for n := range order {
		order[n] = n
	}
	for _, iv := range m.Intervals {
		for _, r := range iv.Requests {
			uj[r[0]] += r[2]
		}
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(uj[b], uj[a]) })

	out.Pages = []savedPage{}
	numbers, kept := map[savedPage]int{}, map[uint32]int{}
	becomes := make([]int, len(m.Pages)) // the number that a page gets
	for _, n := range order {
		page := m.Pages[n]
		if kept[page.PID]++; kept[page.PID] > historyPages {
			page = savedPage{PID: page.PID, Other: true}
		}
		becomes[n] = number(&out.Pages, numbers, page)
	}
	out.Intervals = slices.Clone(m.Intervals)
	for i := range out.Intervals {
		iv := &out.Intervals[i]
		sums := map[int][4]uint64{}
		for _, r := range iv.Requests {
			n := becomes[r[0]]
			s := sums[n]
			sums[n] = [4]uint64{uint64(n), s[1] + r[1], s[2] + r[2], s[3] + r[3]}
		}
		iv.Requests = nil
		for _, n := range slices.Sorted(maps.Keys(sums)) {
			iv.Requests = append(iv.Requests, sums[n])
		}
	}
	return out
}

// addProgram counts the energy of a process for its program. All of the kernel's own
// threads are one program: there are hundreds, and they change their names all the time.
func (m *minute) addProgram(comm, file, service string, joules float64) {
	if file == "" && comm != "?" { // a process that is gone has neither a file nor a name
		comm = attrib.KernelFrame
	}
	k := [2]string{comm, file}
	p := m.programs[k]
	if p == nil {
		p = &savedProgram{Comm: comm, File: file, Services: []string{}}
		m.programs[k] = p
	}
	p.EnergyJ += joules
	if service != "" && !slices.Contains(p.Services, service) {
		p.Services = append(p.Services, service)
	}
}

// number returns the place of v in the table, and adds it if it is new.
func number[T comparable](table *[]T, numbers map[T]int, v T) int {
	n, seen := numbers[v]
	if !seen {
		n = len(*table)
		numbers[v] = n
		*table = append(*table, v)
	}
	return n
}

// finish adds the programs and the functions that used the most to the summary. A stack
// counts for the program's own function in it, like in `ecobpf compare`:
// "runtime.mallocgc" says little.
func (m *minute) finish() savedSummary {
	stacks := make([]api.Stack, len(m.Stacks))
	for i, s := range m.Stacks {
		stacks[i] = api.Stack{Comm: s.Comm, EnergyJ: m.joules[i]}
		for _, f := range s.Frames {
			stacks[i].Frames = append(stacks[i].Frames, m.Names[f][0])
		}
	}
	programs := owner.LearnAll(stacks)
	functions := map[[2]string]*api.HistoryFunction{}
	callers := map[*api.HistoryFunction]map[string]float64{} // joules by caller
	for _, s := range stacks {
		function, caller, own := programs[s.Comm].Of(s.Frames)
		key := [2]string{s.Comm, function}
		f := functions[key]
		if f == nil {
			f = &api.HistoryFunction{Comm: s.Comm, Function: function}
			if !own {
				f.Kind = owner.Kind(function)
			}
			functions[key], callers[f] = f, map[string]float64{}
		}
		f.EnergyJ += s.EnergyJ
		callers[f][caller] += s.EnergyJ
	}
	m.summary.Functions = []api.HistoryFunction{}
	for _, f := range functions {
		most := 0.0
		for caller, j := range callers[f] {
			if j > most || j == most && caller < f.Caller {
				f.Caller, most = caller, j
			}
		}
		m.summary.Functions = append(m.summary.Functions, *f)
	}
	slices.SortFunc(m.summary.Functions, func(a, b api.HistoryFunction) int {
		return cmp.Or(cmp.Compare(b.EnergyJ, a.EnergyJ), cmp.Compare(a.Comm, b.Comm), cmp.Compare(a.Function, b.Function))
	})

	s := savedSummary{Programs: []savedProgram{}}
	var byName []api.HistoryProgram
	for _, p := range m.programs {
		s.Programs = append(s.Programs, *p)
		byName = append(byName, api.HistoryProgram{Comm: p.Comm, EnergyJ: p.EnergyJ})
	}
	// A big program can have a thousand small functions, so each big program keeps a few.
	left := map[string]int{}
	for _, p := range biggest(byName) {
		left[p.Comm] = historyEach
	}
	var kept []api.HistoryFunction
	for i, f := range m.summary.Functions {
		if i < historyTop || left[f.Comm] > 0 {
			kept = append(kept, f)
		}
		left[f.Comm]--
	}
	m.summary.Functions = slices.Clip(kept)
	s.HistoryMinute = m.summary
	slices.SortFunc(s.Programs, func(a, b savedProgram) int {
		return cmp.Or(cmp.Compare(b.EnergyJ, a.EnergyJ), cmp.Compare(a.Comm, b.Comm), cmp.Compare(a.File, b.File))
	})
	s.Programs = s.Programs[:min(historyMost, len(s.Programs))]
	return s
}

// between works the minute's intervals out again that lie in a time span.
func (m *minute) between(from, to time.Time) []Interval {
	// The symbolizer turns an address into a name. Here, name n has the 16 addresses
	// from 16n on, and a stack uses the one in the middle.
	symbols := make([]symbol.StaticSym, len(m.Names))
	for n, f := range m.Names {
		symbols[n] = symbol.StaticSym{Addr: 16 * uint64(n), Size: 16, Name: f[0], Module: f[1]}
	}
	names := symbol.NewStatic(symbols)
	users := make([][]uint64, len(m.Stacks))
	for i, s := range m.Stacks {
		for _, n := range slices.Backward(s.Frames) { // a sample has the leaf first
			users[i] = append(users[i], 16*uint64(n)+8)
		}
	}

	services := func(n uint64) service.Service { // a sample's cgroup is its number in Services
		if n < uint64(len(m.Services)) {
			return m.Services[n]
		}
		return service.Service{} // saved before S30
	}

	var out []Interval
	for _, iv := range m.Intervals {
		if mid := midpoint(iv.Start, iv.End); !mid.After(from) || mid.After(to) {
			continue
		}
		comm := map[uint32]string{}
		samples := make([]attrib.Sample, len(iv.Stacks))
		for i, s := range iv.Stacks {
			stack := m.Stacks[s[0]]
			comm[stack.PID] = stack.Comm
			samples[i] = attrib.Sample{TGID: stack.PID, CgroupID: uint64(stack.Service), User: users[s[0]], Weight: s[1], Count: s[2]}
		}
		res := energy.Compute(energy.Input{
			Start: iv.Start, End: iv.End, PackageUJ: iv.PackageUJ, IdleWatts: iv.IdleWatts, Samples: samples,
		}, names, func(pid uint32) string { return comm[pid] }, energy.Options{})
		again := NewInterval(Meta{
			Seq: iv.Seq, End: iv.End, Dt: iv.End.Sub(iv.Start), Event: iv.Event, Source: iv.Source, CPUs: iv.CPUs,
			IdleWatts: iv.IdleWatts, Health: iv.Health, Services: services,
		}, res)
		if m.Pages != nil {
			again.Requests = make([]Request, 0, len(iv.Requests))
		}
		for _, r := range iv.Requests {
			p, energyJ := m.Pages[r[0]], float64(r[2])/1e6
			again.Requests = append(again.Requests, Request{EnergyJ: energyJ, Basis: chance.Of(energyJ, r[3]),
				Request: gohttp.Request{TGID: p.PID, Method: p.Method, Host: p.Host, Path: p.Path, Count: r[1], Other: p.Other}})
		}
		out = append(out, again)
	}
	return out
}

// diskSpace says how much of the disk behind dir is free for everybody, and how big it is.
func diskSpace(dir string) (free, all int64, err error) {
	var st syscall.Statfs_t
	err = syscall.Statfs(dir, &st)
	return int64(st.Bavail) * int64(st.Bsize), int64(st.Blocks) * int64(st.Bsize), err
}

// onDisk is the room a file takes: file systems hand it out in blocks of 4 KiB.
func onDisk(size int64) int64 { return (size + 4095) &^ 4095 }

// writeFile writes a file and, with sync, waits until it is on the disk.
func writeFile(path string, data []byte, sync bool) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if sync {
		err = errors.Join(err, f.Sync())
	}
	return errors.Join(err, f.Close())
}

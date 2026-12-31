package export

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"math/rand"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/endpoint"
	"github.com/AkileshD/Eco-BPF-real-/internal/energy"
	"github.com/AkileshD/Eco-BPF-real-/internal/service"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

func openHistory(t *testing.T, dir string, limit int64) *History {
	t.Helper()
	h, err := OpenHistory(dir, limit)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// at is a time in the scripted run, which starts at t0.
func at(seconds float64) time.Time { return t0.Add(time.Duration(seconds * float64(time.Second))) }

// randomInput is an interval with up to 40 random samples (sometimes none).
func randomInput(rng *rand.Rand, seq int) (int, uint64, float64, []attrib.Sample) {
	addrs := []uint64{aHot, aWarm, aRound, aMain, aHash, aHandler, aServe}
	var samples []attrib.Sample
	for i := rng.Intn(40); i > 0; i-- {
		s := attrib.Sample{TGID: uint32(40 + rng.Intn(5)), CgroupID: uint64(6 + rng.Intn(3)), Weight: uint64(rng.Int63n(3_000_000_000 / 99)), Count: uint64(1 + rng.Intn(9))}
		for d := rng.Intn(6); d > 0; d-- {
			s.User = append(s.User, addrs[rng.Intn(len(addrs))]+0x10+uint64(rng.Intn(0x80)))
		}
		if rng.Intn(4) == 0 {
			s.Kernel = []uint64{aKern}
		}
		samples = append(samples, s)
	}
	return seq, uint64(rng.Int63n(60_000_000)), 5, samples
}

// sameJSON compares two answers, floats within 1e-9. The ± only has to be about the same: the
// history keeps one whole number for it.
func sameJSON(t *testing.T, name string, got, want any) {
	t.Helper()
	var g, w any
	for _, x := range []struct {
		from any
		to   *any
	}{{got, &g}, {want, &w}} {
		b, err := json.Marshal(x.from)
		if err == nil {
			err = json.Unmarshal(b, x.to)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	var same func(a, b any) bool
	same = func(a, b any) bool {
		switch a := a.(type) {
		case float64:
			b, ok := b.(float64)
			return ok && near(a, b)
		case []any:
			b, ok := b.([]any)
			for i := 0; ok && len(a) == len(b) && i < len(a); i++ {
				ok = same(a[i], b[i])
			}
			return ok && len(a) == len(b)
		case map[string]any:
			b, ok := b.(map[string]any)
			for k := range a { // the invariant's error is rounding noise, checked by invariant_ok
				if strings.HasSuffix(k, "margin_j") {
					ok = ok && math.Abs(a[k].(float64)-b[k].(float64)) <= 0.25*b[k].(float64)
				} else if !strings.HasSuffix(k, "samples") && k != "variance_j2" && k != "invariant_err_uj" {
					ok = ok && same(a[k], b[k])
				}
			}
			return ok && len(a) == len(b)
		}
		return reflect.DeepEqual(a, b)
	}
	if !same(g, w) {
		t.Fatalf("%s: the replay differs from the live answer\n got %.300v\nwant %.300v", name, g, w)
	}
}

// After a restart, every answer about any past time is the one the live agent gave.
func TestHistoryReplaysTheSame(t *testing.T) {
	rng := rand.New(rand.NewSource(28))
	dir := t.TempDir()
	h := openHistory(t, dir, 1<<20)
	var live []Interval
	for seq := 1; seq <= 200; seq++ {
		if seq == 90 { // a restart in the middle of a minute
			if err := h.Close(); err != nil {
				t.Fatal(err)
			}
			h = openHistory(t, dir, 1<<20)
		}
		meta, res := resultOf(randomInput(rng, seq))
		live = append(live, NewInterval(meta, res))
		if err := h.Export(meta, res); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	again := openHistory(t, dir, 1<<20)
	if got := again.Health(); got.Minutes != 4 || !got.Oldest.Equal(t0) || got.LastError != "" {
		t.Errorf("health after 60 + 29 + 60 + 51 s: %+v", got)
	}
	for trial := 0; trial < 60; trial++ {
		from := at(rng.Float64() * 200)
		span := Span{From: from, To: from.Add(time.Duration(1+rng.Intn(90_000)) * time.Millisecond)}
		past, err := again.Between(span.From, span.To)
		if err != nil {
			t.Fatal(err)
		}
		if want := Select(live, span); len(past) != len(want) {
			t.Fatalf("%v to %v: %d intervals, want %d", span.From, span.To, len(past), len(want))
		}
		f := []api.Filter{{}, {PID: 41}, {Service: "web"}}[rng.Intn(3)]
		sameJSON(t, "functions", Functions(past, span, Pick{Filter: f}, 0), Functions(live, span, Pick{Filter: f}, 0))
		sameJSON(t, "processes", Processes(past, span, f, 0), Processes(live, span, f, 0))
		sameJSON(t, "services", Services(past, span, f, 0), Services(live, span, f, 0))
		sameJSON(t, "flame", Flame(past, span, f), Flame(live, span, f))
		sameJSON(t, "endpoints", Endpoints(past, span, f, 0, endpoint.Default), Endpoints(live, span, f, 0, endpoint.Default))
		for i, iv := range Select(live, span) {
			sameJSON(t, "interval", past[i].Interval, iv.Interval)
		}
	}
}

// olderHistory saves five intervals and then changes both JSON values of the file, into what an
// older agent would have saved. It returns the folder.
func olderHistory(t *testing.T, change func(v map[string]any)) string {
	t.Helper()
	dir := t.TempDir()
	h := openHistory(t, dir, 1<<20)
	for seq := 1; seq <= 5; seq++ {
		if err := h.Export(resultOf(scriptedInput(seq))); err != nil {
			t.Fatal(err)
		}
	}
	h.Close()
	path := filepath.Join(dir, h.files[0].name)
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	z, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	var old bytes.Buffer
	out := gzip.NewWriter(&old)
	for dec := json.NewDecoder(z); dec.More(); {
		var v map[string]any
		if err := dec.Decode(&v); err != nil {
			t.Fatal(err)
		}
		change(v)
		json.NewEncoder(out).Encode(v)
	}
	file.Close()
	out.Close()
	if err := os.WriteFile(path, old.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// What was saved before S30 has no services. It is still read, and its joules are the same.
func TestHistoryFromBeforeServices(t *testing.T) {
	dir := olderHistory(t, func(v map[string]any) {
		if stacks, ok := v["stacks"].([]any); ok {
			delete(v, "services")
			for _, s := range stacks {
				delete(s.(map[string]any), "service")
			}
		}
	})
	span := Span{From: at(0), To: at(5)}
	past, err := openHistory(t, dir, 1<<20).Between(span.From, span.To)
	if err != nil {
		t.Fatal(err)
	}
	got, want := Processes(past, span, api.Filter{}, 0), Processes(scriptedRun(5), span, api.Filter{}, 0)
	for i := range want.Processes {
		if want.Processes[i].Service.Name == "" {
			t.Fatalf("the live answer names no service: %+v", want.Processes[i])
		}
		want.Processes[i].Service = api.Service{}
	}
	sameJSON(t, "processes", got, want)
}

// What was saved before S48 has no number of samples: the joules are the same, and nothing
// has a ±, not even together with newer intervals.
func TestHistoryFromBeforeSampleCount(t *testing.T) {
	dir := olderHistory(t, func(v map[string]any) {
		intervals, _ := v["intervals"].([]any)
		for _, iv := range intervals {
			stacks := iv.(map[string]any)["stacks"].([]any)
			for i, s := range stacks {
				stacks[i] = s.([]any)[:2]
			}
		}
	})
	span := Span{From: at(0), To: at(6)}
	past, err := openHistory(t, dir, 1<<20).Between(at(0), at(5))
	if err != nil {
		t.Fatal(err)
	}
	live := scriptedRun(6)
	got, want := Functions(append(past, live[5]), span, Pick{}, 0), Functions(live, span, Pick{}, 0)
	if len(past) != 5 || got.Window.Samples != 0 || want.Window.Samples == 0 {
		t.Fatalf("%d intervals, %d samples, the live answer has %d", len(past), got.Window.Samples, want.Window.Samples)
	}
	for i, w := range want.Functions {
		if g := got.Functions[i]; g.Function != w.Function || !near(g.TotalJ, w.TotalJ) || g.TotalMarginJ != 0 || w.TotalMarginJ == 0 {
			t.Errorf("row %d: %+v, live %+v", i, g, w)
		}
	}
}

// The summary of a minute names the program's own functions, with what they called.
// A function is listed once, with the caller that made it use the most, and work that is
// not the program's own says what it is.
func TestHistoryCallerAndKind(t *testing.T) {
	m := newMinute()
	for _, s := range []struct {
		joules float64
		frames []string
	}{
		{2, []string{"runtime.goexit", "ex.com/a/web.search", "ex.com/a/search.rank", "ex.com/a/search.Tokenize", "strings.ToLower"}},
		{1, []string{"runtime.goexit", "ex.com/a/web.index", "ex.com/a/search.Tokenize"}},
		{4, []string{"runtime.goexit", "runtime.gcBgMarkWorker", "runtime.gcDrain"}},
	} {
		saved := savedStack{PID: 1, Comm: "app"}
		for _, f := range s.frames {
			saved.Frames = append(saved.Frames, number(&m.Names, m.names, [2]string{f, "app"}))
		}
		m.Stacks = append(m.Stacks, saved)
		m.joules = append(m.joules, s.joules)
	}
	want := []api.HistoryFunction{
		{Comm: "app", Function: "runtime.gcBgMarkWorker", Kind: "Go's garbage collector", EnergyJ: 4},
		{Comm: "app", Function: "ex.com/a/search.Tokenize", Caller: "ex.com/a/search.rank", EnergyJ: 3},
	}
	if got := m.finish().Functions; !slices.Equal(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

// Each of the biggest programs has a few functions in the summary, even if ten functions of
// another one are bigger than all of its own.
func TestHistoryFlatProgram(t *testing.T) {
	m := newMinute()
	add := func(comm string, functions int, joules float64) {
		m.programs[[2]string{comm, "/bin/" + comm}] = &savedProgram{Comm: comm, File: "/bin/" + comm, EnergyJ: float64(functions) * joules}
		for i := range functions {
			name := number(&m.Names, m.names, [2]string{fmt.Sprintf("example.com/%s/x.f%03d", comm, i), comm})
			m.Stacks = append(m.Stacks, savedStack{PID: 1, Comm: comm, Frames: []int{name}})
			m.joules = append(m.joules, joules+0.0001*float64(functions-i))
		}
	}
	add("server", 12, 5)
	add("compile", 400, 0.2)
	for i := range 20 {
		add(fmt.Sprintf("small%02d", i), 1, 0.1+float64(i)/1000)
	}
	listed := map[string]int{}
	for _, f := range m.finish().Functions {
		listed[f.Comm]++
	}
	want := map[string]int{"server": 10, "compile": historyEach}
	for i := 12; i < 20; i++ { // with these two, ten programs
		want[fmt.Sprintf("small%02d", i)] = 1
	}
	if !maps.Equal(listed, want) {
		t.Errorf("functions of each program: %v, want %v", listed, want)
	}
}

func TestHistoryMinutes(t *testing.T) {
	h := openHistory(t, t.TempDir(), 1<<20)
	for seq := 1; seq <= 130; seq++ {
		h.Export(resultOf(scriptedInput(seq)))
	}
	minutes, unreadable := h.Minutes(at(0), at(3600))
	if len(minutes) != 2 || unreadable != 0 { // the last 10 s are not saved yet
		t.Fatalf("%d minutes, %d unreadable", len(minutes), unreadable)
	}
	m := minutes[0]
	want := Functions(scriptedRun(60), Last(time.Hour), Pick{}, 0)
	if !m.From.Equal(at(0)) || !m.To.Equal(at(60)) || m.Seconds != 60 || !near(m.PackageJ, want.Window.PackageJ) || !near(m.ActiveJ, want.Window.ActiveJ) || !near(m.PeakWatts, 70) {
		t.Errorf("summary %+v, want %+v", m, want.Window)
	}
	joules := map[string]float64{}
	for _, f := range want.Functions {
		joules[f.Function] = f.SelfJ
	}
	joules["main.handleLogin"] = joules["[kernel]"] // it asked the kernel for that work
	if len(m.Functions) != 4 || m.Functions[0].Function != "crypto/sha256.block" || m.Functions[0].Comm != "webapp" {
		t.Fatalf("functions: %+v", m.Functions)
	}
	for _, f := range m.Functions {
		if !near(f.EnergyJ, joules[f.Function]) {
			t.Errorf("%+v, /functions says %v J", f, joules[f.Function])
		}
	}
	if len(m.Programs) == 0 || len(m.Programs) > historyTop || m.Programs[0].EnergyJ < m.Programs[len(m.Programs)-1].EnergyJ {
		t.Errorf("programs: %+v", m.Programs)
	}
	all := 0.0
	for _, p := range m.Programs {
		all += p.EnergyJ
	}
	if !near(all, m.ActiveJ-want.Window.UnattributedJ) {
		t.Errorf("the programs used %v J of %v", all, m.ActiveJ)
	}
	if got, _ := h.Minutes(at(70), at(80)); len(got) != 1 || !got[0].From.Equal(at(60)) {
		t.Errorf("minutes around 70 s: %+v", got)
	}
	if got, _ := h.Minutes(at(-90), at(-10)); got == nil || len(got) != 0 {
		t.Errorf("minutes before the start: %+v", got)
	}
}

// setClock is the interval seq of an agent whose clock was wrong by the first value when it
// started, and has been set by the second one since.
func setClock(seq int, wrong, set time.Duration) (Meta, energy.Result) {
	m, res := resultOf(scriptedInput(seq))
	m.End, m.ClockSet = m.End.Add(wrong+set), set
	return m, res
}

// A laptop that starts with a clock that is hours off, and gets the right time from the network
// some minutes later: everything it kept gets the right time, too.
func TestClockSet(t *testing.T) {
	const wrong = 330 * time.Minute // India's time, taken for UTC
	dir := t.TempDir()
	older := openHistory(t, dir, 1<<20) // yesterday, with the right time
	for seq := 1; seq <= 60; seq++ {
		m, res := resultOf(scriptedInput(seq))
		m.End = m.End.Add(-24 * time.Hour)
		older.Export(m, res)
	}
	h, memory := openHistory(t, dir, 1<<20), Memory{NewRing[Interval](200)}
	for seq := 1; seq <= 300; seq++ {
		m, res := setClock(seq, wrong, 0)
		if seq > 150 {
			m, res = setClock(seq, wrong, -wrong)
		}
		h.Export(m, res)
		memory.Export(m, res)
		if last, ok := memory.Last(); !ok || last.Seq != uint64(seq) || !last.Time.Equal(m.End) {
			t.Fatalf("interval %d is kept as %+v", seq, last.Interval)
		}
	}

	check := func(name string, ivs []Interval, first, last int) {
		t.Helper()
		if len(ivs) != last-first+1 {
			t.Errorf("%s: %d intervals, want %d to %d", name, len(ivs), first, last)
			return
		}
		for i, iv := range ivs {
			if want := scripted(first + i); iv.Seq != want.Seq || iv.Time.Sub(want.Time).Abs() > time.Millisecond || iv.Start.Sub(want.Start).Abs() > time.Millisecond || !near(iv.ActiveJ, want.ActiveJ) {
				t.Errorf("%s: interval %d is %d at %v, want %v", name, first+i, iv.Seq, iv.Time, want.Time)
				return
			}
		}
	}
	between := Span{From: at(120), To: at(180)}
	check("memory", Select(memory.Snapshot(), between), 121, 180)
	check("memory, the last 100 s", Select(memory.Snapshot(), Last(100*time.Second)), 201, 300)
	for _, name := range []string{"history", "history after a restart"} {
		ivs, err := h.Between(between.From, between.To)
		if err != nil {
			t.Fatal(err)
		}
		check(name, ivs, 121, 180)
		minutes, unreadable := h.Minutes(at(0), at(3600*24))
		if len(minutes) != 5 || unreadable != 0 || minutes[0].From.Sub(at(0)).Abs() > time.Millisecond || minutes[4].To.Sub(at(300)).Abs() > time.Millisecond {
			t.Errorf("%s: %d minutes, %d unreadable: %+v", name, len(minutes), unreadable, minutes)
		}
		if p := h.Programs(at(0), at(3600*24), 0); p.Seconds != 300 {
			t.Errorf("%s: %g s of programs", name, p.Seconds)
		}
		if old, _ := h.Minutes(at(-24*3600), at(-24*3600+60)); len(old) != 1 || !old[0].From.Equal(at(-24*3600)) {
			t.Errorf("%s: yesterday is %+v", name, old)
		}
		if err := h.Close(); err != nil {
			t.Fatal(err)
		}
		h = openHistory(t, dir, 1<<20)
	}

	// An agent that never learned the right time leaves minutes in the future. The next one
	// goes on before them.
	for seq := 301; seq <= 360; seq++ {
		h.Export(setClock(seq, wrong, 0))
	}
	h = openHistory(t, dir, 1<<20)
	for seq := 361; seq <= 480; seq++ {
		h.Export(resultOf(scriptedInput(seq)))
	}
	ivs, err := h.Between(at(400), at(450))
	if err != nil {
		t.Fatal(err)
	}
	check("minutes in the future", ivs, 401, 450)
}

// The clock can be set by just as much as two minutes are apart. None may take the other's place.
func TestClockSetByAMinute(t *testing.T) {
	for _, by := range []time.Duration{time.Minute, -time.Minute} {
		h := openHistory(t, t.TempDir(), 1<<20)
		for seq := 1; seq <= 181; seq++ {
			m, res := setClock(seq, 0, 0)
			if seq == 181 {
				m, res = setClock(seq, 0, by)
			}
			h.Export(m, res)
		}
		minutes, unreadable := h.Minutes(at(-3600), at(3600))
		for i, m := range minutes {
			if want := at(60 * float64(i)).Add(by); m.From.Sub(want).Abs() > time.Millisecond {
				t.Errorf("set by %v: minute %d starts at %v, want %v", by, i, m.From, want)
			}
		}
		if ivs, err := h.Between(at(-3600), at(3600)); len(minutes) != 3 || unreadable != 0 || len(ivs) != 181 || err != nil {
			t.Errorf("set by %v: %d minutes with %d intervals, want 3 with 181; %v", by, len(minutes), len(ivs), err)
		}
	}
}

// A minute never goes on after a sleep, and watts only count the time that was recorded.
func TestSleep(t *testing.T) {
	const slept = 8 * time.Hour
	h, memory := openHistory(t, t.TempDir(), 1<<20), Memory{NewRing[Interval](200)}
	for seq := 1; seq <= 90; seq++ {
		m, res := resultOf(scriptedInput(seq))
		if seq > 30 {
			m.End = m.End.Add(slept)
		}
		h.Export(m, res)
		memory.Export(m, res)
	}
	minutes, _ := h.Minutes(at(0), at(3600*24))
	if len(minutes) != 2 || minutes[0].Seconds != 30 || !minutes[0].To.Equal(at(30)) || minutes[1].Seconds != 60 || !minutes[1].From.Equal(at(30).Add(slept)) {
		t.Errorf("minutes: %+v", minutes)
	}
	all := Functions(memory.Snapshot(), Last(24*time.Hour), Pick{}, 0).Window
	if all.Intervals != 90 || all.CoveredS != 90 || all.Covered() != 90 || all.To.Sub(all.From) != slept+90*time.Second {
		t.Errorf("window: %+v", all)
	}
	if w := Functions(memory.Snapshot(), Last(70*time.Second), Pick{}, 0).Window; w.Intervals != 60 || w.Covered() != 60 {
		t.Errorf("the last 70 s, 60 of them after the sleep: %+v", w)
	}
	if old := (api.Window{From: at(0), To: at(10)}); old.Covered() != 10 {
		t.Errorf("from an older agent: %g s", old.Covered())
	}
}

// /programs sums up the saved minutes: every program with its file, how long it ran and
// where, all kernel threads as one.
func TestHistoryPrograms(t *testing.T) {
	dir := t.TempDir()
	h := openHistory(t, dir, 1<<20)
	comms := map[uint32]string{1: "app", 2: "app", 3: "kworker/0:1", 4: "kworker/1:2", 5: "?", 6: "app"}
	files := map[uint32]string{1: "/srv/app", 2: "/srv/app", 6: "/tmp/app"}
	services := map[uint32]string{1: "web", 2: "batch", 6: "web"}
	minute := func(n int, file func(uint32) string, joules map[uint32]float64) {
		res := energy.Result{PackageJ: 600}
		for pid, j := range joules {
			res.Processes = append(res.Processes, energy.Process{PID: pid, Comm: comms[pid], CgroupID: uint64(pid), EnergyJ: j})
		}
		meta := Meta{Seq: uint64(n), End: at(60 * float64(n)), Dt: time.Minute, File: file,
			Services: func(id uint64) service.Service { return service.Service{Name: services[uint32(id)]} }}
		if err := h.Export(meta, res); err != nil {
			t.Fatal(err)
		}
	}
	file := func(pid uint32) string { return files[pid] }
	minute(1, file, map[uint32]float64{1: 10, 3: 1})
	minute(2, file, map[uint32]float64{1: 10, 2: 5, 3: 1, 4: 1, 5: 2})
	minute(3, file, map[uint32]float64{6: 40})
	minute(4, nil, map[uint32]float64{1: 3})

	h = openHistory(t, dir, 1<<20) // after a restart
	got := h.Programs(at(0), at(240), 0)
	want := []api.Program{
		{Comm: "app", File: "/tmp/app", Services: []string{"web"}, Seconds: 60, EnergyJ: 40, First: at(120), Last: at(180)},
		{Comm: "app", File: "/srv/app", Services: []string{"batch", "web"}, Seconds: 120, EnergyJ: 25, First: at(0), Last: at(120)},
		{Comm: "[kernel]", File: "", Services: []string{}, Seconds: 120, EnergyJ: 3, First: at(0), Last: at(120)},
		{Comm: "app", File: "?", Services: []string{"web"}, Seconds: 60, EnergyJ: 3, First: at(180), Last: at(240)},
		{Comm: "?", File: "", Services: []string{}, Seconds: 60, EnergyJ: 2, First: at(60), Last: at(120)},
	}
	if !reflect.DeepEqual(got.Programs, want) || got.Seconds != 240 || got.PackageJ != 2400 || got.Unreadable != 0 {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}

	// A minute belongs to the time it starts in, so none counts twice.
	border := at(90)
	if a, b := h.Programs(at(0), border, 0), h.Programs(border, at(240), 0); a.Seconds != 120 || b.Seconds != 120 {
		t.Errorf("%v s before the border and %v s after it", a.Seconds, b.Seconds)
	}

	// What an older agent saved doesn't say which programs ran, so it doesn't count.
	old := gzipped(t, api.HistoryMinute{From: at(300), To: at(360), Seconds: 60, PackageJ: 600}, map[string]any{})
	if err := os.WriteFile(filepath.Join(dir, at(300).UTC().Format(historyName)), old, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, at(360).UTC().Format(historyName)), []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	h = openHistory(t, dir, 1<<20)
	if got := h.Programs(at(0), at(999), 0); got.Seconds != 240 || got.Unreadable != 1 || len(got.Programs) != 5 {
		t.Errorf("with an old and a broken file: %v s, %d unreadable, %d programs", got.Seconds, got.Unreadable, len(got.Programs))
	}
	if got := h.Programs(at(-50), at(-10), 0); got.Programs == nil || len(got.Programs) != 0 {
		t.Errorf("before the start: %+v", got)
	}
}

// A build server can run more programs in a day than there is memory for their curves.
func TestHistoryManyPrograms(t *testing.T) {
	h := openHistory(t, t.TempDir(), 1<<30)
	h.NoSync = true
	const minutes, each = 1000, 3
	for n := range minutes {
		res := energy.Result{PackageJ: 600}
		for i := range each {
			res.Processes = append(res.Processes, energy.Process{PID: uint32(n*each + i + 1), Comm: "main", EnergyJ: 1 + float64(n)/minutes})
		}
		file := func(pid uint32) string { return "/tmp/go-build" + strconv.Itoa(int(pid)) }
		if err := h.Export(Meta{Seq: uint64(n), End: at(60 * float64(n+1)), Dt: time.Minute, File: file}, res); err != nil {
			t.Fatal(err)
		}
	}
	got := h.Programs(at(0), at(60*minutes), 2000)
	curves, joules := 0, 0.0
	for i, p := range got.Programs {
		if joules += p.EnergyJ; p.Curve == nil {
			continue
		}
		if curves++; i >= curves || len(p.Curve) != len(got.Curve.Times) {
			t.Fatalf("program %d has a curve with %d values, the one before has none, or the times are %d", i, len(p.Curve), len(got.Curve.Times))
		}
	}
	if len(got.Programs) != minutes*each || curves != maxValues/minutes || !near(joules, 1.4995*minutes*each) {
		t.Errorf("%d programs with %v J, %d of them with a curve", len(got.Programs), joules, curves)
	}
}

// gzipped is a history file with these JSON values in it.
func gzipped(t *testing.T, values ...any) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	for _, v := range values {
		if err := json.NewEncoder(z).Encode(v); err != nil {
			t.Fatal(err)
		}
	}
	z.Close()
	return b.Bytes()
}

// folderSize is what du would say: whole blocks of 4 KiB.
func folderSize(t *testing.T, dir string) (size int64, files []string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		size += onDisk(info.Size())
		files = append(files, e.Name())
	}
	return size, files
}

func TestHistoryStaysUnderTheLimit(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	dir := t.TempDir()
	other := filepath.Join(dir, "notes.txt") // not ours
	os.WriteFile(filepath.Join(dir, historyDraft), []byte("a crash left this"), 0o600)
	const limit = 100 << 10
	h := openHistory(t, dir, limit)
	most := int64(0)
	for seq := 1; seq <= 60*40; seq++ {
		if err := h.Export(resultOf(randomInput(rng, seq))); err != nil {
			t.Fatal(err)
		}
		if seq%60 == 0 {
			size, _ := folderSize(t, dir)
			if used := h.Health().UsedBytes; size != used || size > limit {
				t.Fatalf("after %d s: %d bytes on disk, %d counted, limit %d", seq, size, used, limit)
			}
			most = max(most, size)
		}
	}
	size, files := folderSize(t, dir)
	if most < limit/2 || len(files) >= 40 || len(files) < 3 {
		t.Errorf("%d files with %d bytes, never more than %d: the limit was not tested", len(files), size, most)
	}
	if past, err := h.Between(at(60*39), at(60*40)); err != nil || len(past) != 60 {
		t.Errorf("the newest minute: %d intervals, %v", len(past), err)
	}
	if past, err := h.Between(at(0), at(60)); err != nil || len(past) != 0 {
		t.Errorf("the oldest minute is still there: %d intervals, %v", len(past), err)
	}

	os.WriteFile(other, []byte("mine"), 0o600)
	h = openHistory(t, dir, limit/3) // a restart with a lower limit
	if used := h.Health().UsedBytes; used > limit/3 || used == 0 {
		t.Errorf("%d bytes after a restart with a limit of %d", used, limit/3)
	}
	if b, _ := os.ReadFile(other); string(b) != "mine" {
		t.Error("a file that is not ours was touched")
	}
}

// On a disk that is nearly full the history doesn't grow, but the newest minutes are still saved.
func TestHistoryOnANearlyFullDisk(t *testing.T) {
	h := openHistory(t, t.TempDir(), 1<<20)
	free, rng, seq := int64(0), rand.New(rand.NewSource(5)), 0
	h.space = func(string) (int64, int64, error) { return free, 100 << 30, nil }
	minutes := func(n int) (err error) {
		for range 60 * n {
			seq++
			err = errors.Join(err, h.Export(resultOf(randomInput(rng, seq))))
		}
		return err
	}
	free = 300 << 20
	if err := minutes(1); err == nil || !strings.Contains(err.Error(), "the disk is nearly full (300 MB free)") || h.Health().Minutes != 0 {
		t.Errorf("no room at all: %v, %+v", err, h.Health())
	}
	free = 20 << 30
	if err := minutes(4); err != nil || h.Health().Minutes != 4 {
		t.Fatalf("enough room: %v, %+v", err, h.Health())
	}
	free = 300 << 20
	used := h.Health().UsedBytes
	if err := minutes(3); err != nil || h.Health().UsedBytes > used || h.Health().Minutes < 3 || h.Health().LastError != "" {
		t.Errorf("nearly full: %v, %d bytes before, %+v", err, used, h.Health())
	}
	if past, err := h.Between(at(float64(60*7)), at(float64(60*8))); err != nil || len(past) != 60 {
		t.Errorf("the newest minute: %d intervals, %v", len(past), err)
	}
}

func TestHistoryErrors(t *testing.T) {
	dir := t.TempDir()
	h := openHistory(t, dir, 4096) // room for one small file
	rng := rand.New(rand.NewSource(1))
	var err error
	for seq := 1; seq <= 60; seq++ {
		err = errors.Join(err, h.Export(resultOf(randomInput(rng, seq))))
	}
	if err == nil || !strings.Contains(err.Error(), "the limit is 4096") || h.Health().LastError == "" {
		t.Errorf("a minute above the limit: %v, health %+v", err, h.Health())
	}
	if past, err := h.Between(at(0), at(60)); err != nil || len(past) != 0 {
		t.Errorf("the lost minute: %d intervals, %v", len(past), err)
	}

	h = openHistory(t, dir, 1<<20)
	for seq := 1; seq <= 120; seq++ {
		h.Export(resultOf(randomInput(rng, seq)))
	}
	_, files := folderSize(t, dir)
	path := filepath.Join(dir, files[0])
	b, _ := os.ReadFile(path)
	b[len(b)/2] ^= 0xff
	os.WriteFile(path, b, 0o600)
	if _, err := h.Between(at(0), at(60)); err == nil || !strings.Contains(err.Error(), files[0]) {
		t.Errorf("a damaged file: %v", err)
	}
	os.WriteFile(path, []byte("no gzip"), 0o600)
	if minutes, unreadable := h.Minutes(at(0), at(120)); len(minutes) != 1 || unreadable != 1 {
		t.Errorf("%d minutes and %d unreadable, want 1 and 1", len(minutes), unreadable)
	}
	os.Remove(path) // as if it had just made room
	if past, err := h.Between(at(0), at(120)); err != nil || len(past) != 60 {
		t.Errorf("a file that is gone: %d intervals, %v", len(past), err)
	}

	if _, err := OpenHistory(filepath.Join(path, "x"), 1<<20); err != nil {
		t.Errorf("a folder that has to be made: %v", err)
	}
	if os.Geteuid() != 0 {
		readOnly := t.TempDir()
		os.Chmod(readOnly, 0o500)
		if _, err := OpenHistory(readOnly, 1<<20); !errors.Is(err, fs.ErrPermission) {
			t.Errorf("a folder it can't write to: %v", err)
		}
	}
}

// Readers and the collector share the history. Run with -race. The minute that is not on
// disk yet can be read too.
func TestHistoryConcurrent(t *testing.T) {
	h := openHistory(t, t.TempDir(), 64<<10) // small, so files go while they are read
	var wg sync.WaitGroup
	done := make(chan struct{})
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-done:
					return
				default:
				}
				if past, err := h.Between(at(0), at(1e6)); err != nil {
					t.Error(err)
				} else {
					for i := 1; i < len(past); i++ {
						if past[i].Seq != past[i-1].Seq+1 {
							t.Errorf("interval %d after %d", past[i].Seq, past[i-1].Seq)
						}
					}
				}
				h.Minutes(at(0), at(1e6))
				h.Health()
			}
		}()
	}
	for seq := 1; seq <= 1000; seq++ {
		if err := h.Export(resultOf(scriptedInput(seq))); err != nil {
			t.Error(err)
		}
	}
	close(done)
	wg.Wait()
	if past, err := h.Between(at(990), at(1000)); err != nil || len(past) != 10 {
		t.Errorf("the unsaved minute: %d intervals, %v", len(past), err)
	}
}

// from and to reach back behind the ring, and an answer never counts an interval twice.
func TestFromTo(t *testing.T) {
	h := openHistory(t, t.TempDir(), 1<<20)
	ring := NewRing[Interval](40)
	for seq := 1; seq <= 200; seq++ {
		meta, res := resultOf(scriptedInput(seq))
		ring.Push(NewInterval(meta, res))
		h.Export(meta, res)
	}
	info := testInfo
	info.Interval = 3 * time.Second // so that 40 of them reach over two minutes
	srv := httptest.NewServer(NewServer(ring, h, info, nil))
	defer srv.Close()
	live := scriptedRun(200)
	query := func(from, to float64) string {
		return "?" + url.Values{"from": {at(from).Format(time.RFC3339Nano)}, "to": {at(to).Format(time.RFC3339Nano)}}.Encode()
	}
	for _, tc := range [][2]float64{{0, 10}, {100, 200}, {155, 165}, {170.5, 199}, {150, 160}, {58.7, 61.2}, {190, 300}, {-50, 5}} {
		span := Span{From: at(tc[0]), To: at(tc[1])}
		var functions api.FunctionsResponse
		get(t, srv, api.PathFunctions+query(tc[0], tc[1])+"&n=0", 200, &functions)
		want := Functions(live, span, Pick{}, 0)
		want.Window.Node = info.Node
		sameJSON(t, "functions", functions, want)
		if functions.Window.Seconds != tc[1]-tc[0] || functions.Window.Intervals == 0 {
			t.Errorf("%v: window %+v", tc, functions.Window)
		}
		var ivs api.IntervalsResponse
		get(t, srv, api.PathIntervals+query(tc[0], tc[1]), 200, &ivs)
		if len(ivs.Intervals) != functions.Window.Intervals || ivs.LatestSeq != 200 {
			t.Errorf("%v: %d intervals, /functions has %d", tc, len(ivs.Intervals), functions.Window.Intervals)
		}
	}
	for path, want := range map[string]string{
		api.PathFlame + query(0, 121):                  "at most 2m0s at a time (-keep 40)",
		api.PathFlame + query(10, 10):                  "from must be before to",
		api.PathFlame + "?from=07:30&to=08:00":         "2027-02-13T09:30:00Z",
		api.PathFlame + "?from=2026-12-04T10:00:00Z":   "want two times",
		api.PathIntervals + "?to=2026-12-04T10:00:00Z": "want two times",
		api.PathFlame + query(0, 10) + "&window=10s":   "not together",
		api.PathHistory + "?window=-1h":                "positive duration",
		api.PathPrograms + "?window=-1h":               "positive duration",
	} {
		var e api.Error
		if get(t, srv, path, 400, &e); !strings.Contains(e.Error, want) {
			t.Errorf("%s: %q, want %q", path, e.Error, want)
		}
	}
	var all api.HistoryResponse
	if get(t, srv, api.PathHistory+"?window=all", 200, &all); len(all.Minutes) != 3 {
		t.Errorf("/history?window=all: %d minutes", len(all.Minutes))
	}
	if get(t, srv, api.PathHistory, 200, &all); len(all.Minutes) != 0 || all.To.Sub(all.From) != 24*time.Hour { // t0 is long ago
		t.Errorf("/history: %+v", all)
	}

	var programs api.ProgramsResponse
	if get(t, srv, api.PathPrograms+query(0, 120), 200, &programs); programs.Seconds != 120 || len(programs.Programs) != 2 || programs.Node != info.Node {
		t.Errorf("/programs: %+v", programs)
	}
	if get(t, srv, api.PathPrograms, 200, &programs); programs.Seconds != 0 || programs.To.Sub(programs.From) != 24*time.Hour {
		t.Errorf("/programs without a time: %+v", programs)
	}

	noHistory, _ := newTestServer(t, 300, 20)
	var e api.Error
	if get(t, noHistory, api.PathPrograms, 404, &e); !strings.Contains(e.Error, "-history FOLDER") {
		t.Errorf("/programs without a history: %q", e.Error)
	}
	if get(t, noHistory, api.PathHistory, 404, &e); !strings.Contains(e.Error, "-history FOLDER") {
		t.Errorf("/history without a history: %q", e.Error)
	}
	var functions api.FunctionsResponse
	get(t, noHistory, api.PathFunctions+query(5, 15), 200, &functions) // from the ring
	if functions.Window.FirstSeq != 6 || functions.Window.LastSeq != 15 {
		t.Errorf("without a history: %+v", functions.Window)
	}
}

// BenchmarkHistoryMinute is what a busy minute costs the agent: 60 intervals of 400
// stacks, out of 2000 different ones, 20 calls deep.
func BenchmarkHistoryMinute(b *testing.B) {
	rng := rand.New(rand.NewSource(5))
	names := make([]symbol.StaticSym, 1500)
	for i := range names {
		names[i] = symbol.StaticSym{Addr: uint64(i) * 64, Size: 64, Name: fmt.Sprintf("example.com/shop/part%d.(*Server).step%dOfMany", i%40, i), Module: "/usr/bin/shop"}
	}
	stacks := make([][]uint64, 2000)
	for i := range stacks {
		for d := 0; d < 20; d++ {
			stacks[i] = append(stacks[i], uint64(rng.Intn(len(names)))*64+8)
		}
	}
	sym, results := symbol.NewStatic(names), make([]energy.Result, 60)
	for i := range results {
		var samples []attrib.Sample
		for range 400 {
			samples = append(samples, attrib.Sample{TGID: 42, User: stacks[rng.Intn(len(stacks))], Weight: uint64(1 + rng.Intn(1e7))})
		}
		results[i] = energy.Compute(energy.Input{Start: at(float64(i)), End: at(float64(i + 1)), PackageUJ: 2e7, Samples: samples}, sym, scriptComm, energy.Options{})
	}
	h, err := OpenHistory(b.TempDir(), 1<<30)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for n := range b.N {
		for i, res := range results {
			if err := h.Export(Meta{Seq: uint64(i + 1), End: at(float64(60*n + i + 1)), Dt: time.Second}, res); err != nil {
				b.Fatal(err)
			}
		}
	}
	b.ReportMetric(float64(h.Health().UsedBytes)/float64(b.N), "disk-bytes/op")
}

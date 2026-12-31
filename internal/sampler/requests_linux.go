//go:build linux && amd64

package sampler

import (
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/link"

	"github.com/AkileshD/Eco-BPF-real-/internal/bpf"
	"github.com/AkileshD/Eco-BPF-real-/internal/gohttp"
)

// requestReader is the part of the sampler behind Config.Requests.
type requestReader struct {
	servers *follower
	began   *ebpf.Map
	names   names
}

func newRequestReader(loaded *ebpf.Collection, warn func(string)) *requestReader {
	sys := linuxPlatform{request: loaded.Programs["on_request"], answer: loaded.Programs["on_answer"], servers: loaded.Maps["servers"]}
	return &requestReader{servers: newFollower(sys, sys.answer != nil, warn), began: loaded.Maps["requests"], names: names{}}
}

func (r *requestReader) close() { r.servers.close() }

// read lists the requests of the interval that records are from, and then puts a probe into
// the servers that are new in it. Looking into a new program takes a moment, so that comes
// last: the interval is complete by then.
func (r *requestReader) read(records []Record) ([]gohttp.Request, error) {
	began, err := r.drain()
	if err != nil {
		return nil, err
	}
	out := r.names.requests(records, began)

	seen := map[uint32]bool{}
	var active []uint32
	for _, rec := range records {
		if pid := rec.Sample.TGID; !seen[pid] {
			seen[pid] = true
			active = append(active, pid)
		}
	}
	r.servers.update(active)
	return out, nil
}

// drain reads and deletes what the probe has noted since the last time.
func (r *requestReader) drain() ([]gohttp.Request, error) {
	var tags []uint32
	var tag uint32
	var v bpf.SamplerWebRequest
	it := r.began.Iterate()
	for it.Next(&tag, &v) {
		tags = append(tags, tag)
	}
	if err := it.Err(); err != nil {
		return nil, fmt.Errorf("sampler: list requests: %w", err)
	}
	out := make([]gohttp.Request, 0, len(tags))
	for _, tag := range tags {
		if err := r.began.LookupAndDelete(tag, &v); errors.Is(err, ebpf.ErrKeyNotExist) {
			continue
		} else if err != nil {
			return nil, fmt.Errorf("sampler: read requests: %w", err)
		}
		out = append(out, gohttp.Request{
			TGID: v.Tgid, Tag: tag, Count: v.Count,
			Method: text(v.Method[:]), Host: text(v.Host[:]), Path: gohttp.Path(text(v.Path[:])),
		})
	}
	return out, nil
}

// linuxPlatform is the platform of a follower on a real system.
type linuxPlatform struct {
	request *ebpf.Program
	answer  *ebpf.Program // nil without Config.Xray
	servers *ebpf.Map
}

// exe is the program file of a process. It works for a deleted file and in containers too.
func exe(pid uint32) string { return fmt.Sprintf("/proc/%d/exe", pid) }

func (linuxPlatform) file(pid uint32) (fileID, error) {
	info, err := os.Stat(exe(pid))
	if err != nil {
		return fileID{}, err
	}
	name, err := os.Readlink(exe(pid))
	return identify(info, name), err
}

func identify(info os.FileInfo, name string) fileID {
	st := info.Sys().(*syscall.Stat_t)
	return fileID{dev: st.Dev, inode: st.Ino, mtime: info.ModTime().UnixNano(), path: name}
}

// probe opens the file once, and both the look and the probes go through that. A process can
// start another program at any moment. If the probes went by its pid, they could land in the
// other program's file, at this one's addresses. A probe changes a byte of the code there, and
// in the middle of an instruction that breaks the program for everybody who runs it.
func (l linuxPlatform) probe(pid uint32, id fileID) (gohttp.Server, io.Closer, error) {
	f, err := os.Open(exe(pid))
	if err != nil { // most likely, it has just ended
		if _, gone := l.file(pid); gone != nil {
			err = errOther
		}
		return gohttp.Server{}, nil, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || identify(info, id.path) != id {
		return gohttp.Server{}, nil, errOther
	}
	s, err := gohttp.Inspect(f)
	if err != nil {
		return s, nil, err
	}
	set, err := l.attach(fmt.Sprintf("/proc/self/fd/%d", f.Fd()), s)
	return s, set, err
}

func (l linuxPlatform) attach(file string, s gohttp.Server) (io.Closer, error) {
	program, err := link.OpenExecutable(file)
	if err != nil {
		return nil, err
	}
	var set probes
	add := func(name string, probe *ebpf.Program, at uint64) error {
		p, err := program.Uprobe(name, probe, &link.UprobeOptions{Address: at})
		if err == nil {
			set = append(set, p)
		}
		return err
	}
	err = add(gohttp.ServeHTTP, l.request, s.Entry)
	if l.answer != nil {
		for _, at := range s.Answers {
			err = errors.Join(err, add("answer", l.answer, at))
		}
	}
	if err != nil {
		set.Close()
		return nil, err
	}
	return set, nil
}

// probes are all that one program file has.
type probes []io.Closer

func (p probes) Close() (err error) {
	for _, c := range p {
		err = errors.Join(err, c.Close())
	}
	return err
}

func (l linuxPlatform) tell(pid, number uint32, s gohttp.Server) error {
	server := bpf.SamplerGoServer{
		Number: number, Tls: s.TLS,
		Thread: s.Layout.M, Curg: s.Layout.Curg, Goid: s.Layout.Goid, Parent: s.Layout.Parent,
	}
	if l.answer != nil && len(s.Answers) > 0 {
		server.Xray = 1
	}
	return l.servers.Put(pid, server)
}

func (l linuxPlatform) forget(pid uint32) error { return l.servers.Delete(pid) }

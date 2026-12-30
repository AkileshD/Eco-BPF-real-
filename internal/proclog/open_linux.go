package proclog

import (
	"fmt"
	"io/fs"
	"os"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ringPages is the room for the reports of one CPU, 128 KB. A program that starts and ends
// takes about 1 KB of it. The kernel writes them, and collect empties it.
const ringPages = 32

// settle is how long a report can take from its time to its place in the ring, and more.
const settle = 100_000 // ns

// ring is the memory that the kernel shares for one CPU: a page that says how far it has
// written, and then the reports.
type ring struct {
	fd  int
	mem []byte
}

// Start starts the reports of these CPUs, for all programs, and adds what runs already. fsys
// is rooted at "/". It needs root, or CAP_PERFMON. Close the Log when done. The reports of a
// CPU end when it is switched off, also for the sleep of the computer: then Start again.
func (l *Log) Start(fsys fs.FS, cpus []int) error {
	l.Close()
	stopped, err := unix.Eventfd(0, unix.EFD_CLOEXEC)
	if err != nil {
		return fmt.Errorf("proclog: eventfd: %w", err)
	}
	var rings []ring
	wait := []unix.PollFd{{Fd: int32(stopped), Events: unix.POLLIN}}
	free := func() {
		for _, r := range rings {
			unix.Munmap(r.mem)
			unix.Close(r.fd)
		}
		unix.Close(stopped)
	}
	for _, cpu := range cpus {
		r, err := openRing(cpu)
		if err != nil {
			free()
			return fmt.Errorf("proclog: cpu %d: %w", cpu, err)
		}
		rings = append(rings, r)
		wait = append(wait, unix.PollFd{Fd: int32(r.fd), Events: unix.POLLIN})
	}
	if err := l.addRunning(fsys); err != nil {
		free()
		return err
	}
	l.mu.Lock()
	l.records = func() (all []Event, until, lost uint64) {
		until = now() - settle
		for _, r := range rings {
			events, n := parse(r.read())
			all, lost = append(all, events...), lost+n
		}
		return all, until, lost
	}
	l.mu.Unlock()

	// Usually Read is often enough. When thousands of programs start in a second, a ring is
	// full before that, so somebody has to empty it when it is half full.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			if _, err := unix.Poll(wait, -1); err != nil && err != unix.EINTR || wait[0].Revents != 0 {
				return
			}
			for i := range wait {
				if wait[i].Revents&^unix.POLLIN != 0 {
					wait[i].Fd = -1 // this CPU is gone, and would say so again and again
				}
			}
			l.collect()
		}
	}()
	l.stop = func() {
		unix.Write(stopped, []byte{1, 0, 0, 0, 0, 0, 0, 0})
		<-done
		l.mu.Lock()
		defer l.mu.Unlock()
		l.records, l.early = nil, nil
		free()
	}
	return nil
}

// now is the time on the clock that the reports have.
func now() uint64 {
	var t unix.Timespec
	unix.ClockGettime(unix.CLOCK_MONOTONIC, &t)
	return uint64(t.Nano())
}

// openRing opens a perf event that counts nothing (a "dummy") and only reports what the
// programs on this CPU do.
func openRing(cpu int) (ring, error) {
	attr := unix.PerfEventAttr{
		Type:        unix.PERF_TYPE_SOFTWARE,
		Config:      unix.PERF_COUNT_SW_DUMMY,
		Size:        uint32(unsafe.Sizeof(unix.PerfEventAttr{})),
		Sample_type: unix.PERF_SAMPLE_TIME,
		Clockid:     unix.CLOCK_MONOTONIC,
		Wakeup:      uint32(ringPages * os.Getpagesize() / 2),
		Bits: unix.PerfBitTask | unix.PerfBitComm | unix.PerfBitCommExec |
			unix.PerfBitMmap | unix.PerfBitMmap2 | unix.PerfBitSampleIDAll |
			unix.PerfBitUseClockID | unix.PerfBitWatermark,
	}
	fd, err := unix.PerfEventOpen(&attr, -1, cpu, -1, unix.PERF_FLAG_FD_CLOEXEC)
	if err != nil {
		return ring{}, fmt.Errorf("perf_event_open: %w", err)
	}
	mem, err := unix.Mmap(fd, 0, (1+ringPages)*os.Getpagesize(), unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		unix.Close(fd)
		return ring{}, fmt.Errorf("mmap: %w", err)
	}
	return ring{fd, mem}, nil
}

// read copies out what the kernel has written since the last call, and gives it the room back.
func (r ring) read() []byte {
	page := (*unix.PerfEventMmapPage)(unsafe.Pointer(&r.mem[0]))
	data := r.mem[page.Data_offset:][:page.Data_size]
	head, tail := atomic.LoadUint64(&page.Data_head), page.Data_tail
	out := make([]byte, 0, head-tail)
	for tail < head {
		from := tail % page.Data_size
		n := min(head-tail, page.Data_size-from)
		out = append(out, data[from:from+n]...)
		tail += n
	}
	atomic.StoreUint64(&page.Data_tail, tail)
	return out
}

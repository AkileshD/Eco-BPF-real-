package main

import (
	"cmp"
	"fmt"

	"github.com/AkileshD/Eco-BPF-real-/internal/proclog"
	"github.com/AkileshD/Eco-BPF-real-/internal/sampler"
	"github.com/AkileshD/Eco-BPF-real-/internal/top"
)

var startLog = (*proclog.Log).Start // replaced by tests

// startPrograms starts to note which programs run, and does it again when the sampler had to
// open its counters again. It works without that, too: then those that end within an interval
// have no names.
func startPrograms(l *proclog.Log, s sampler.Sampler, warn warner) {
	if err := startLog(l, procFS, s.CPUs()); err != nil {
		warn.warnOnce("programs", fmt.Sprintf("programs that end within an interval will have no names: %v", err))
	}
}

// readPrograms notes what the programs did since the last time. It comes after the samples.
func readPrograms(l *proclog.Log, warn warner) {
	l.Read()
	if n := l.Lost(); n > 0 {
		warn.warnOnce("lost", fmt.Sprintf("%d reports about programs that started or ended were lost, so some may have no names (shown once)", n))
	}
}

// commOf is the name of a process, also after it has ended.
func commOf(l *proclog.Log) top.CommFunc {
	running := top.ProcComm(procFS)
	return func(pid uint32) string {
		comm := running(pid)
		if comm == "?" {
			comm = cmp.Or(l.Comm(pid), comm)
		}
		return comm
	}
}

// fileOf is the file that a process runs, also after it has ended.
func fileOf(l *proclog.Log) func(pid uint32) string {
	running := top.ProcFile(procFS)
	return func(pid uint32) string { return cmp.Or(running(pid), l.File(pid)) }
}

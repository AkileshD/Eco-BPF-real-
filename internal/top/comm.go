package top

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

// ProcComm returns a CommFunc that reads proc/<pid>/comm from fsys (rooted at "/").
// The kernel keeps the first 15 bytes of the executable name there. A process that
// already exited gives "?". Aggregate caches the result per call, so one Table reads
// each comm once.
func ProcComm(fsys fs.FS) CommFunc {
	return func(pid uint32) string {
		b, err := fs.ReadFile(fsys, fmt.Sprintf("proc/%d/comm", pid))
		if err != nil {
			return "?"
		}
		return symbol.Printable(strings.TrimRight(string(b), "\n"))
	}
}

// ProcFile returns a function that says which file a process runs, as the process sees
// it: a container has its own paths. It is "" for the kernel's own threads, which have
// none, and "?" if it may not be read. " (deleted)" at the end means what it says.
func ProcFile(fsys fs.FS) func(pid uint32) string {
	return func(pid uint32) string {
		file, err := fs.ReadLink(fsys, fmt.Sprintf("proc/%d/exe", pid))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "?"
		}
		return symbol.Printable(file)
	}
}

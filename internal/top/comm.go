package top

import (
	"fmt"
	"io/fs"
	"strings"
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
		return strings.TrimRight(string(b), "\n")
	}
}

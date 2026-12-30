//go:build !linux

package proclog

import "io/fs"

// Start returns ErrUnsupported: only Linux reports what programs do.
func (l *Log) Start(fs.FS, []int) error { return ErrUnsupported }

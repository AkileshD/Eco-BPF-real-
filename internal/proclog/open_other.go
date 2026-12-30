//go:build !linux

package proclog

import "io/fs"

// Open returns ErrUnsupported: only Linux reports what programs do.
func Open(fs.FS, []int) (*Log, error) { return nil, ErrUnsupported }

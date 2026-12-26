//go:build !linux || !amd64

package sandbox

import (
	"context"
	"os/exec"
)

// Enter does nothing here.
func Enter() {}

// Command always fails here.
func Command(context.Context, Rules, string, ...string) (*exec.Cmd, error) {
	return nil, ErrUnsupported
}

// Why returns err as it is.
func Why(err error) error { return err }

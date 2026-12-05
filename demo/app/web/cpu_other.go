//go:build !unix

package web

import "time"

// processCPU is not available here; the Staff Room hides its CPU gauge.
func processCPU() (time.Duration, bool) { return 0, false }

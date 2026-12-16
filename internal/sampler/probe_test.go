package sampler

import (
	"errors"
	"runtime"
	"testing"
)

// TestProbeCycles only checks that the probe answers: whether cycles opens depends on
// the machine (a VM or a CI runner often has no PMU; the Victus must say nil).
func TestProbeCycles(t *testing.T) {
	err := ProbeCycles()
	if runtime.GOOS != "linux" {
		if !errors.Is(err, ErrUnsupported) {
			t.Fatalf("ProbeCycles() = %v, want ErrUnsupported off Linux", err)
		}
		return
	}
	t.Logf("ProbeCycles() = %v", err)
}

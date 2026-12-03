//go:build linux

package symbol

import (
	"os"
	"reflect"
	"testing"
)

//go:noinline
func selfTestTarget(n int) int { return n*n + 1 }

// On Linux the real /proc works: the test binary resolves one of its own functions from
// its runtime address (whatever the load bias), through /proc/self/maps and the ELF.
func TestHostResolvesSelf(t *testing.T) {
	_ = selfTestTarget(3)
	addr := uint64(reflect.ValueOf(selfTestTarget).Pointer())
	r := NewHost(Config{})
	fn, mod, ok := r.Resolve(uint32(os.Getpid()), addr+1)
	const want = "github.com/AkileshD/Eco-BPF-real-/internal/symbol.selfTestTarget"
	if !ok || fn != want {
		t.Fatalf("Resolve(%#x) = %q, %q, %v; want %q", addr, fn, mod, ok, want)
	}
	exe, _ := os.Executable()
	t.Logf("module %s (os.Executable %s)", mod, exe)

	// Kernel symbols need root; report, don't fail.
	if k, err := r.Kernel(); err != nil {
		t.Logf("kallsyms: %v", err)
	} else {
		t.Logf("kallsyms: %d text symbols", k.Len())
	}
}

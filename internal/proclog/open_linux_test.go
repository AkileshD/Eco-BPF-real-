package proclog

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/sampler"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

// TestPrivilegedOpen runs a short program and asks for it after its end. It needs root; CI
// runs it with sudo.
func TestPrivilegedOpen(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	online, err := os.ReadFile("/sys/devices/system/cpu/online")
	if err != nil {
		t.Fatal(err)
	}
	cpus, err := sampler.ParseCPUList(string(online))
	if err != nil {
		t.Fatal(err)
	}
	var l Log
	if err := l.Start(os.DirFS("/"), cpus); err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	self := uint32(os.Getpid())
	if l.Comm(self) == "" || l.File(self) == "" || len(l.Code(self)) == 0 {
		t.Errorf("a program that ran before: %q %q %v", l.Comm(self), l.File(self), l.Code(self))
	}
	file, err := filepath.EvalSymlinks("/bin/true") // it has another name on some systems
	if err != nil {
		t.Fatal(err)
	}
	pids := []uint32{}
	for range 200 {
		cmd := exec.Command("/bin/true")
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
		pids = append(pids, uint32(cmd.Process.Pid))
	}
	l.Read()
	for _, pid := range pids {
		code := l.Code(pid)
		hasFile := slices.ContainsFunc(code, func(m symbol.Mapping) bool { return m.Path == l.File(pid) && m.Inode != 0 })
		if l.Comm(pid) != "true" || l.File(pid) != file || !hasFile {
			t.Fatalf("pid %d: %q %q %v", pid, l.Comm(pid), l.File(pid), code)
		}
	}
	t.Logf("%v; the last one: %v", &l, l.Code(pids[len(pids)-1]))
	if l.Lost() != 0 {
		t.Errorf("%d reports lost", l.Lost())
	}
	l.Read()
	l.Read()
	if got := l.Comm(pids[0]); got != "" {
		t.Errorf("still knows %q", got)
	}

	// A shell that becomes another program. Its samples from before can still come.
	shell, err := filepath.EvalSymlinks("/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", "exec sleep 60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := uint32(cmd.Process.Pid)
	defer cmd.Wait()
	defer cmd.Process.Kill()
	for range 100 { // until it has done that
		if l.Read(); l.Comm(pid) == "sleep" && len(l.Code(pid)) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	has := func(file string) bool {
		return slices.ContainsFunc(l.Code(pid), func(m symbol.Mapping) bool { return m.Path == file })
	}
	if !has(shell) || !has(l.File(pid)) || shell == l.File(pid) {
		t.Errorf("a shell that has become %q: %v", l.File(pid), l.Code(pid))
	}
	l.Read()
	l.Read()
	if has(shell) || !has(l.File(pid)) {
		t.Errorf("two readings later: %v", l.Code(pid))
	}

	// Far more programs than a ring has room for, with nobody reading. And from a new start.
	if err := l.Start(os.DirFS("/"), cpus); err != nil {
		t.Fatal(err)
	}
	const many = 8000
	if err := exec.Command("/bin/sh", "-c", fmt.Sprintf("for p in 1 2 3 4; do (i=0; while [ $i -lt %d ]; do /bin/true; i=$((i+1)); done) & done; wait", many/4)).Run(); err != nil {
		t.Fatal(err)
	}
	l.Read()
	l.Close()
	n := 0
	for _, p := range l.programs {
		if p.comm == "true" && p.file == file && len(p.code) > 1 {
			n++
		}
	}
	if n != many || l.Lost() != 0 {
		t.Errorf("%d of %d short programs, %d reports lost", n, many, l.Lost())
	}
}

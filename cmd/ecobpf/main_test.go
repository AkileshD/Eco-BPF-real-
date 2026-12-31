package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/AkileshD/Eco-BPF-real-/internal/rapl"
	"github.com/AkileshD/Eco-BPF-real-/internal/sampler"
)

func TestRun(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantCode int
		wantOut  string // substring expected in stdout
		wantErr  string // substring expected in stderr
	}{
		{"no args", nil, 2, "", "usage:"},
		{"help", []string{"help"}, 0, "usage:", ""},
		{"unknown", []string{"bogus"}, 2, "", `unknown command "bogus"`},
		{"doctor", []string{"doctor"}, 0, "rapl", ""},
		{"doctor bad flag", []string{"doctor", "-nope"}, 2, "", "flag provided but not defined"},
		{"version", []string{"version"}, 0, "ecobpf ", ""},
		{"--version", []string{"--version"}, 0, "ecobpf ", ""},
		{"version with args", []string{"version", "x"}, 2, "", "usage: ecobpf version"},
		{"command help", []string{"doctor", "-h"}, 2, "", "usage: ecobpf doctor [flags]\ncheck this machine"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if got := run(tc.args, &out, &errOut); got != tc.wantCode {
				t.Errorf("exit code = %d, want %d", got, tc.wantCode)
			}
			if !strings.Contains(out.String(), tc.wantOut) {
				t.Errorf("stdout %q does not contain %q", out.String(), tc.wantOut)
			}
			if !strings.Contains(errOut.String(), tc.wantErr) {
				t.Errorf("stderr %q does not contain %q", errOut.String(), tc.wantErr)
			}
		})
	}
}

// Every subcommand must appear in the usage order exactly once.
func TestOrderMatchesCommands(t *testing.T) {
	if len(order) != len(commands) {
		t.Fatalf("order has %d entries, commands has %d", len(order), len(commands))
	}
	for _, name := range order {
		if _, ok := commands[name]; !ok {
			t.Errorf("order lists %q, which is not in commands", name)
		}
	}
}

// A command without a run function says which session plans it.
func TestPlaceholderCommand(t *testing.T) {
	commands["later"] = command{session: "S99"}
	order = append(order, "later")
	defer func() { delete(commands, "later"); order = order[:len(order)-1] }()
	var out, errOut bytes.Buffer
	if code := run([]string{"later"}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "planned in S99") {
		t.Errorf("exit %d: %s", code, errOut.String())
	}
	usage(&out)
	if !strings.Contains(out.String(), "later      (not implemented yet, S99)") {
		t.Errorf("usage:\n%s", out.String())
	}
}

// Every command in the usage text has a one-line description.
func TestSummaries(t *testing.T) {
	var out bytes.Buffer
	usage(&out)
	for _, name := range order {
		if summaries[name] == "" {
			t.Errorf("%s has no summary", name)
		}
		if !strings.Contains(out.String(), fmt.Sprintf("  %-10s %s\n", name, summaries[name])) {
			t.Errorf("usage lacks the %s line:\n%s", name, out.String())
		}
	}
}

func TestHint(t *testing.T) {
	tests := []struct {
		cmd  string
		err  error
		want string // substring of the hint; "" = no hint
	}{
		{"power", rapl.ErrUnsupported, "-mock-watts 15"},
		{"energy", fmt.Errorf("open: %w", rapl.ErrNoPackage), "-mock-watts 15"}, // a Linux VM
		{"energy", fmt.Errorf("open: %w", sampler.ErrUnsupported), "-mock-watts 15"},
		{"top", sampler.ErrUnsupported, "ecobpf energy -mock-watts 15"},
		{"top", fmt.Errorf("load: %w", syscall.EPERM), "sudo"},
		{"power", &os.PathError{Op: "open", Path: "energy_uj", Err: syscall.EACCES}, "sudo"},
		{"serve", &os.SyscallError{Syscall: "bind", Err: syscall.EADDRINUSE}, "-addr"},
		{"energy", errors.New("something else"), ""},
	}
	defer func(was func() int) { geteuid = was }(geteuid)
	geteuid = func() int { return 1000 }
	for _, tc := range tests {
		got := hint(tc.cmd, tc.err)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("hint(%s, %v) = %q, want it to contain %q", tc.cmd, tc.err, got, tc.want)
		}
	}
	// Root is told no by the kernel itself: "run it as root" would send them in circles.
	geteuid = func() int { return 0 }
	if got := hint("serve", fmt.Errorf("load: %w", syscall.EACCES)); strings.Contains(got, "sudo") || !strings.Contains(got, "ecobpf doctor") {
		t.Errorf("hint for root = %q", got)
	}
	var errOut bytes.Buffer
	if code := fail(&errOut, "power", rapl.ErrUnsupported); code != 1 ||
		!strings.Contains(errOut.String(), "ecobpf power: rapl:") || !strings.Contains(errOut.String(), "\n  hint: ") {
		t.Errorf("fail: exit %d, %q", code, errOut.String())
	}
}

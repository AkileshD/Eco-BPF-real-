package main

import (
	"bytes"
	"strings"
	"testing"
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

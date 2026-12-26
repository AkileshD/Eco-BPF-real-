package main

import (
	"bytes"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/export"
)

// What `ecobpf tui` says when it can't start. internal/tui has the tests of the view.
func TestTUIWithout(t *testing.T) {
	agent := httptest.NewServer(export.NewServer(export.NewRing[export.Interval](5), nil, export.Info{Source: "mock", Interval: time.Second}, nil))
	defer agent.Close()
	for _, c := range []struct {
		term, args, want string
		exit             int
	}{
		{"xterm", "-agent " + agent.URL, "needs a terminal", 1},
		{"xterm", "-agent http://127.0.0.1:1", "no agent answers there", 1},
		{"dumb", "", "plain lines", 1},
		{"xterm", "-window 0s", "above 0", 2},
	} {
		t.Setenv("TERM", c.term)
		var out, errs bytes.Buffer
		if exit := run(append([]string{"tui"}, strings.Fields(c.args)...), &out, &errs); exit != c.exit || !strings.Contains(errs.String(), c.want) || out.Len() > 0 {
			t.Errorf("tui %s: exit %d, %q, output %q", c.args, exit, errs.String(), out.String())
		}
	}
}

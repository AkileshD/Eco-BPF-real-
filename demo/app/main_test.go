package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunFlagsAndDB(t *testing.T) {
	var errOut bytes.Buffer
	if code := run([]string{"-nope"}, &errOut); code != 2 {
		t.Errorf("bad flag: exit %d", code)
	}
	if code := run([]string{"-students", "0"}, &errOut); code != 2 {
		t.Errorf("-students 0: exit %d", code)
	}
	// A -db file that is not ours is refused, and left as it was.
	foreign := filepath.Join(t.TempDir(), "thesis.txt")
	os.WriteFile(foreign, []byte("keep me"), 0o644)
	errOut.Reset()
	if code := run([]string{"-db", foreign}, &errOut); code != 1 || !strings.Contains(errOut.String(), "not an On Campus database") {
		t.Errorf("foreign db: exit %d, %s", code, errOut.String())
	}
	if b, _ := os.ReadFile(foreign); string(b) != "keep me" {
		t.Error("foreign file changed")
	}
	// A bad listen address fails after seeding.
	errOut.Reset()
	if code := run([]string{"-addr", "256.0.0.1:bad"}, &errOut); code != 1 || !strings.Contains(errOut.String(), "seeded 500 students") {
		t.Errorf("bad addr: exit %d, %s", code, errOut.String())
	}
}

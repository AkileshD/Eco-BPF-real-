//go:build linux

package tui

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// pair opens a new terminal: what we write to the first file is typed on the second.
func pair(t *testing.T) (person, terminal *os.File) {
	t.Helper()
	person, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { person.Close() })
	if err := unix.IoctlSetPointerInt(int(person.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(int(person.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	terminal, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { terminal.Close() })
	return person, terminal
}

func TestScreen(t *testing.T) {
	person, terminal := pair(t)
	settings := func() unix.Termios {
		s, err := unix.IoctlGetTermios(int(terminal.Fd()), unix.TCGETS)
		if err != nil {
			t.Fatal(err)
		}
		return *s
	}
	before := settings()
	unix.IoctlSetWinsize(int(terminal.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Col: 100, Row: 30})

	s, err := Open(terminal, terminal)
	if err != nil {
		t.Fatal(err)
	}
	if w, h := s.Size(); w != 100 || h != 30 {
		t.Errorf("%d x %d", w, h)
	}
	if during := settings(); during.Lflag&(unix.ECHO|unix.ICANON) != 0 {
		t.Error("the terminal still shows what is typed, or waits for Enter")
	}
	for _, typed := range []string{" ", "\x03", "\x1b[A", "xq"} {
		person.WriteString(typed)
		got := ""
		for len(got) < len(typed) {
			select {
			case key := <-s.Keys():
				if typed == "xq" && len(key) != 1 {
					t.Errorf("%q came as one key", key)
				}
				got += key
			case <-time.After(5 * time.Second):
				t.Fatalf("typed %q, got %q", typed, got)
			}
		}
		if got != typed {
			t.Errorf("typed %q, got %q", typed, got)
		}
	}
	s.Draw("picture")
	s.Close()
	if after := settings(); after != before {
		t.Errorf("the settings were %+v and are %+v", before, after)
	}
	pieces := make(chan string, 100) // the terminal can pass it on in several
	go func() {
		for out := make([]byte, 1000); ; {
			n, err := person.Read(out)
			if err != nil {
				return
			}
			pieces <- string(out[:n])
		}
	}()
	got := ""
	for !strings.HasSuffix(got, "picture\x1b[?25h\x1b[?1049l") {
		select {
		case piece := <-pieces:
			got += piece
		case <-time.After(5 * time.Second):
			t.Fatalf("%q", got)
		}
	}
	if !strings.HasPrefix(got, "\x1b[?1049h\x1b[?25l") {
		t.Errorf("%q", got)
	}
}

func TestNoTerminal(t *testing.T) {
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	_, terminal := pair(t)
	for _, files := range [][2]*os.File{{null, terminal}, {terminal, null}} {
		if _, err := Open(files[0], files[1]); err != ErrNoTerminal {
			t.Error(err)
		}
	}
}

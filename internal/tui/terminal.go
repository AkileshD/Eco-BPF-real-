package tui

import (
	"errors"
	"os"
	"os/signal"
	"strings"

	"golang.org/x/sys/unix"
)

// ErrNoTerminal means that the program's input or output is no terminal.
var ErrNoTerminal = errors.New("this needs a terminal; over SSH, use ssh -t. For a script, there is ecobpf energy -json")

// Screen is a real terminal. It shows the view on a page of its own, so what was there
// before comes back at the end.
type Screen struct {
	in, out *os.File
	before  *unix.Termios // how the terminal was
	keys    chan string
	resized chan os.Signal
	done    chan struct{}
}

// Open takes over the terminal until Close.
func Open(in, out *os.File) (*Screen, error) {
	before, err := unix.IoctlGetTermios(int(in.Fd()), getTermios)
	if err != nil {
		return nil, ErrNoTerminal
	}
	if _, err := unix.IoctlGetWinsize(int(out.Fd()), unix.TIOCGWINSZ); err != nil {
		return nil, ErrNoTerminal
	}
	s := &Screen{in: in, out: out, before: before, keys: make(chan string), resized: make(chan os.Signal, 1), done: make(chan struct{})}
	keys := *before
	keys.Lflag &^= unix.ICANON | unix.ECHO | unix.ISIG | unix.IEXTEN // every key at once, and none is shown
	keys.Iflag &^= unix.IXON
	keys.Cc[unix.VMIN], keys.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(int(in.Fd()), setTermios, &keys); err != nil {
		return nil, err
	}
	s.out.WriteString("\x1b[?1049h\x1b[?25l") // the other page, no cursor
	signal.Notify(s.resized, unix.SIGWINCH)
	go s.read()
	return s, nil
}

// Close brings the terminal back as it was.
func (s *Screen) Close() {
	close(s.done)
	signal.Stop(s.resized)
	s.out.WriteString("\x1b[?25h\x1b[?1049l")
	unix.IoctlSetTermios(int(s.in.Fd()), setTermios, s.before)
}

// read passes the keys on. Keys like the arrows send several bytes, and the first is Esc.
func (s *Screen) read() {
	defer close(s.keys)
	b := make([]byte, 64)
	for {
		n, err := s.in.Read(b)
		if err != nil || n == 0 {
			return
		}
		keys := []string{string(b[:n])}
		if b[0] != 0x1b {
			keys = strings.Split(keys[0], "")
		}
		for _, key := range keys {
			select {
			case s.keys <- key:
			case <-s.done:
				return
			}
		}
	}
}

// Size is the size of the window. Some terminals don't know theirs.
func (s *Screen) Size() (width, height int) {
	w, err := unix.IoctlGetWinsize(int(s.out.Fd()), unix.TIOCGWINSZ)
	if err != nil || w.Col == 0 || w.Row == 0 {
		return 80, 24
	}
	return int(w.Col), int(w.Row)
}

func (s *Screen) Draw(frame string)         { s.out.WriteString(frame) }
func (s *Screen) Keys() <-chan string       { return s.keys }
func (s *Screen) Resized() <-chan os.Signal { return s.resized }

// Looks reads from the environment what the terminal can show.
func Looks(getenv func(string) string) (ascii, plain bool, err error) {
	term := getenv("TERM")
	if term == "" || term == "dumb" {
		return true, true, errors.New("this terminal can only show plain lines (TERM=" + term + ")")
	}
	language := getenv("LC_ALL")
	for _, name := range []string{"LC_CTYPE", "LANG"} {
		if language == "" {
			language = getenv(name)
		}
	}
	language = strings.ReplaceAll(strings.ToUpper(language), "-", "")
	return !strings.Contains(language, "UTF8") || term == "linux", getenv("NO_COLOR") != "", nil
}

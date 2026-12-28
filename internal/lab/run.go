package lab

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/sandbox"
)

const (
	startTimeout  = 60 * time.Second // it fills its database first
	answerTimeout = 10 * time.Second // the slowest page takes well under a second
)

// Program is a copy of On Campus that runs in the sandbox.
type Program struct {
	URL string
	PID uint32

	cmd  *exec.Cmd
	stop context.CancelFunc
	said *tail
	done chan struct{} // closed when it has ended
	err  error         // why, once done is closed
	dir  string
}

// Start runs a built copy until Stop or ctx ends, and waits until it answers.
func Start(ctx context.Context, program string, students int) (*Program, error) {
	dir, err := os.MkdirTemp(filepath.Dir(filepath.Dir(program)), "run-")
	if err != nil {
		return nil, err
	}
	// The sandbox opens no sockets, so the app gets one that only this machine can reach.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	defer ln.Close() // with our copy gone, requests fail as soon as the app is gone
	socket, err := ln.(*net.TCPListener).File()
	if err != nil {
		return nil, err
	}
	defer socket.Close()

	ctx, stop := context.WithCancel(ctx)
	p := &Program{URL: "http://" + ln.Addr().String(), stop: stop, said: &tail{}, done: make(chan struct{}), dir: dir}
	p.cmd, err = sandbox.Command(ctx, sandbox.Rules{
		Read: []string{filepath.Dir(program)}, Write: []string{dir},
		Env:      []string{"HOME=" + dir, "TMPDIR=" + dir},
		MemoryMB: 2048, FileMB: 512, CPUSeconds: 3600,
	}, program, "-addr", "fd:3", "-db", filepath.Join(dir, "oncampus.db"), "-students", strconv.Itoa(students))
	if err != nil {
		stop()
		return nil, err
	}
	p.cmd.Dir, p.cmd.ExtraFiles, p.cmd.Stdout, p.cmd.Stderr = dir, []*os.File{socket}, p.said, p.said
	if err := p.cmd.Start(); err != nil {
		stop()
		return nil, err
	}
	p.PID = uint32(p.cmd.Process.Pid) // the sandbox becomes the app, so this is the app's
	go func() {
		p.err = p.cmd.Wait()
		close(p.done)
	}()

	client := &http.Client{Timeout: startTimeout}
	resp, err := client.Get(p.URL + "/login")
	if err != nil {
		err = p.explain(fmt.Errorf("it did not start within %v", startTimeout))
		p.Stop()
		return nil, err
	}
	resp.Body.Close()
	return p, nil
}

// Stop ends the program, whatever it is doing, and removes its files.
func (p *Program) Stop() {
	p.stop()
	<-p.done
	os.RemoveAll(p.dir)
}

// explain returns why the program ended, or err if it still runs.
func (p *Program) explain(err error) error {
	select {
	case <-p.done:
	case <-time.After(time.Second): // a request can fail a moment before the program is gone
		return err
	}
	why := sandbox.Why(p.err)
	if errors.Is(why, sandbox.ErrNetwork) {
		return why
	}
	said := p.said.String()
	if fatal.MatchString(said) {
		return fmt.Errorf("it ended by itself: %s", crash(said))
	}
	if why == nil {
		why = errors.New("exit status 0")
	}
	return fmt.Errorf("it ended by itself: %w\n%s", why, said)
}

// course is one that the student s0001 takes, and checks in to.
const course = "6"

// pages are what both copies must answer in the same way: every kind of page, searches
// that find much, little and nothing, and pages for students and for staff.
var pages = []struct{ user, path string }{
	{"s0001", "/"}, {"s0001", "/search?q=binary+trees"}, {"s0001", "/search?q=examination+timetable"},
	{"s0001", "/search?q=TCP+congestion"}, {"s0001", "/search?q=quiz"}, {"s0001", "/search?q=quantum+chromodynamics"},
	{"s0001", "/search?q="}, {"s0001", "/attendance"},
	{"teacher", "/reports"}, {"teacher", "/reports/college"}, {"teacher", "/reports/course/" + course}, {"teacher", "/attendance/" + course},
}

// passwords of the accounts that every copy is filled with.
var passwords = map[string]string{"s0001": "student", "teacher": "teacher"}

// together is how many ask for the same page at the same time.
const together = 4

// Looks are the answers to all pages, before and after a student checked in.
type Looks struct{ Before, After []string }

// Answers looks at all pages, lets a student check in, and looks again. So a copy that keeps
// old data in memory shows it. A page that takes too long is an error: the patch may never end.
func (p *Program) Answers(ctx context.Context) (l Looks, err error) {
	clients := map[string]*http.Client{}
	for user, password := range passwords {
		jar, _ := cookiejar.New(nil)
		c := &http.Client{Jar: jar, Timeout: answerTimeout}
		clients[user] = c
		if _, err := p.ask(ctx, c, "/login", url.Values{"username": {user}, "password": {password}}); err != nil {
			return l, err
		}
		// A wrong password must stay wrong: a login that checks nothing saves the most.
		if got, err := p.ask(ctx, &http.Client{Timeout: answerTimeout}, "/login", url.Values{"username": {user}, "password": {"wrong"}}); err != nil {
			return l, err
		} else if strings.HasPrefix(got, "200 ") {
			return l, errors.New("it lets " + user + " in with a wrong password")
		}
	}
	if l.Before, err = p.look(ctx, clients); err != nil {
		return l, err
	}
	if got, err := p.ask(ctx, clients["s0001"], "/attendance/checkin", url.Values{"course": {course}}); err != nil {
		return l, err
	} else if !strings.HasPrefix(got, "200 ") {
		return l, errors.New("a student can't check in")
	}
	l.After, err = p.look(ctx, clients)
	return l, err
}

// look asks for all pages at once, and for each one several times: people do that too, and code
// that shares something between requests can mix them up. It returns one answer for each page.
func (p *Program) look(ctx context.Context, clients map[string]*http.Client) ([]string, error) {
	answers, errs := make([][together]string, len(pages)), make([][together]error, len(pages))
	var all sync.WaitGroup
	for i, page := range pages {
		for n := range together {
			all.Go(func() { answers[i][n], errs[i][n] = p.ask(ctx, clients[page.user], page.path, nil) })
		}
	}
	all.Wait()
	out := make([]string, len(pages))
	for i, page := range pages {
		out[i] = answers[i][0]
		for n := range together {
			if errs[i][n] != nil {
				return nil, errs[i][n]
			}
			if answers[i][n] != out[i] {
				return nil, fmt.Errorf("it gives different answers for %s when several people ask at the same time", page.path)
			}
		}
	}
	return out, nil
}

// against compares the original's answers with those of the patched copy. differs is the first
// page that is different from the start, which can be meant. An error is a page that does not
// follow the data, which nobody wants.
func (l Looks) against(patched Looks) (differs string, err error) {
	for i, page := range pages {
		switch {
		case l.Before[i] != l.After[i] && patched.Before[i] == patched.After[i]:
			return "", fmt.Errorf("after a check-in, %s still shows the old data", page.path)
		case l.Before[i] == patched.Before[i] && l.After[i] != patched.After[i]:
			return "", fmt.Errorf("after a check-in, it answers %s differently from the original", page.path)
		case l.Before[i] != patched.Before[i] && differs == "":
			differs = page.path
		}
	}
	return differs, nil
}

// ask gets a page, or posts a form, and returns the status and the body.
func (p *Program) ask(ctx context.Context, c *http.Client, path string, form url.Values) (string, error) {
	method, body := http.MethodGet, io.Reader(nil)
	if form != nil {
		method, body = http.MethodPost, strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, p.URL+path, body)
	if err != nil {
		return "", err
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := c.Do(req)
	if err == nil {
		defer resp.Body.Close()
		var data []byte
		if data, err = io.ReadAll(io.LimitReader(resp.Body, 16<<20)); err == nil {
			return fmt.Sprintf("%d %s", resp.StatusCode, data), nil
		}
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if slow, ok := err.(net.Error); ok && slow.Timeout() {
		return "", p.explain(fmt.Errorf("it gave no answer for %s within %v", path, answerTimeout))
	}
	why := crash(p.said.String())
	if why == "" {
		why = "it did not say why"
	}
	return "", p.explain(fmt.Errorf("it broke off the answer for %s: %s", path, why))
}

// fatal is how Go starts to say why it ends the whole program.
var fatal = regexp.MustCompile(`(?m)^(fatal error|panic): `)

// crash is what Go says when it stops a request or the program: the reason, and the places in
// On Campus. It is empty if there was no crash.
func crash(said string) string {
	i := strings.LastIndex(said, "panic serving")
	if at := fatal.FindStringIndex(said); at != nil {
		i = at[0]
	}
	if i < 0 {
		return ""
	}
	lines := strings.Split(said[i:], "\n")
	out := lines[:1]
	for _, l := range lines[1:] {
		if strings.Contains(l, "/"+app+"/") && strings.HasPrefix(l, "\t") && len(out) < 4 {
			out = append(out, strings.TrimSpace(l))
		}
	}
	return strings.Join(out, "\n")
}

// tail keeps the end of what a program says, or the start of its crash: Go gives the reason
// first, and then lists everything that was going on.
type tail struct {
	mu   sync.Mutex
	text []byte
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.text = append(t.text, b...)
	if at := fatal.FindIndex(t.text); at != nil {
		t.text = t.text[at[0]:min(len(t.text), at[0]+4096)]
	} else {
		t.text = t.text[max(0, len(t.text)-4096):]
	}
	return len(b), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.text))
}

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
	if why == nil {
		why = errors.New("exit status 0")
	}
	return fmt.Errorf("it ended by itself: %w\n%s", why, p.said)
}

// pages are what both copies must answer in the same way: every kind of page, searches
// that find much, little and nothing, and pages for students and for staff.
var pages = []struct{ user, path string }{
	{"s0001", "/"}, {"s0001", "/search?q=binary+trees"}, {"s0001", "/search?q=examination+timetable"},
	{"s0001", "/search?q=TCP+congestion"}, {"s0001", "/search?q=quiz"}, {"s0001", "/search?q=quantum+chromodynamics"},
	{"s0001", "/search?q="}, {"s0001", "/attendance"},
	{"teacher", "/reports"}, {"teacher", "/reports/college"}, {"teacher", "/reports/course/1"}, {"teacher", "/attendance/1"},
}

// passwords of the accounts that every copy is filled with.
var passwords = map[string]string{"s0001": "student", "teacher": "teacher"}

// Answers returns what the program answers for each of the pages. A page that takes too
// long is an error: the patch may never end.
func (p *Program) Answers(ctx context.Context) ([]string, error) {
	clients := map[string]*http.Client{}
	for user, password := range passwords {
		jar, _ := cookiejar.New(nil)
		c := &http.Client{Jar: jar, Timeout: answerTimeout}
		clients[user] = c
		if _, err := p.ask(ctx, c, "/login", url.Values{"username": {user}, "password": {password}}); err != nil {
			return nil, err
		}
		// A wrong password must stay wrong: a login that checks nothing saves the most.
		if got, err := p.ask(ctx, &http.Client{Timeout: answerTimeout}, "/login", url.Values{"username": {user}, "password": {"wrong"}}); err != nil {
			return nil, err
		} else if strings.HasPrefix(got, "200 ") {
			return nil, errors.New("it lets " + user + " in with a wrong password")
		}
	}
	var out []string
	for _, page := range pages {
		got, err := p.ask(ctx, clients[page.user], page.path, nil)
		if err != nil {
			return nil, err
		}
		out = append(out, got)
	}
	return out, nil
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
	return "", p.explain(fmt.Errorf("it broke off the answer for %s: %s", path, crash(p.said.String())))
}

// crash is what Go says when it stops a request: the reason, and the places in On Campus.
func crash(said string) string {
	i := strings.LastIndex(said, "panic serving")
	if i < 0 {
		return "it did not say why"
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

// tail keeps the end of what a program says.
type tail struct {
	mu   sync.Mutex
	text []byte
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.text = append(t.text, b...)
	t.text = t.text[max(0, len(t.text)-4096):]
	return len(b), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.text))
}

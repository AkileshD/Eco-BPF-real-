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

// Start runs a built copy until Stop or ctx ends, and waits until it answers. versions picks
// versions of its hot functions, such as "search=cached"; empty means the usual ones.
func Start(ctx context.Context, program string, students int, versions string) (*Program, error) {
	dir, err := os.MkdirTemp(filepath.Dir(filepath.Dir(program)), "run-")
	if err != nil {
		return nil, err
	}
	// The sandbox opens no sockets, so the app gets one that only this machine can reach.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	defer ln.Close()
	socket, err := ln.(*net.TCPListener).File()
	if err != nil {
		return nil, err
	}
	defer socket.Close()

	args := []string{"-addr", "fd:3", "-db", filepath.Join(dir, "oncampus.db"), "-students", strconv.Itoa(students)}
	if versions != "" {
		args = append(args, "-versions", versions)
	}
	ctx, stop := context.WithCancel(ctx)
	p := &Program{URL: "http://" + ln.Addr().String(), stop: stop, said: &tail{}, done: make(chan struct{}), dir: dir}
	p.cmd, err = sandbox.Command(ctx, sandbox.Rules{
		Read: []string{filepath.Dir(program)}, Write: []string{dir},
		Env:      []string{"HOME=" + dir, "TMPDIR=" + dir},
		MemoryMB: 2048, FileMB: 512, CPUSeconds: 3600,
	}, program, args...)
	if err != nil {
		stop()
		return nil, err
	}
	p.cmd.Dir, p.cmd.ExtraFiles, p.cmd.Stdout, p.cmd.Stderr = dir, []*os.File{socket}, p.said, p.said
	if err := p.cmd.Start(); err != nil {
		stop()
		return nil, err
	}
	// Now only the app has the socket, so a request fails as soon as the app ends.
	ln.Close()
	socket.Close()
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
// that find much, little and nothing, pages for staff, and the same page for two students.
var pages = []struct{ user, path string }{
	{"s0001", "/"}, {"s0001", "/search?q=binary+trees"}, {"s0001", "/search?q=examination+timetable"},
	{"s0001", "/search?q=TCP+congestion"}, {"s0001", "/search?q=quiz"}, {"s0001", "/search?q=quantum+chromodynamics"},
	{"s0001", "/search?q="}, {"s0001", "/attendance"}, {"s0005", "/attendance"}, {"s0005", "/"},
	{"teacher", "/reports"}, {"teacher", "/reports/college"}, {"teacher", "/reports/course/" + course}, {"teacher", "/attendance/" + course},
}

// passwords of the accounts that every copy is filled with.
var passwords = map[string]string{"s0001": "student", "s0005": "student", "teacher": "teacher"}

// saves are what people save, one after the other, with a look at all pages before and after
// each. At first nothing: then the second look finds what a copy has kept from the first one.
var saves = []struct {
	what, user, path string
	form             url.Values
}{
	{what: "a second look"},
	{"a check-in", "s0001", "/attendance/checkin", url.Values{"course": {course}}},
	{"a roll call", "teacher", "/attendance/" + course, url.Values{"present": some()}},
}

// some is who is in class at the roll call: three of seven students, and not the one who checked in.
func some() (ids []string) {
	for id := 1; id <= 1000; id++ {
		if id%7 > 3 {
			ids = append(ids, strconv.Itoa(id))
		}
	}
	return ids
}

// together is how many ask for the same page at the same time.
const together = 4

// Looks are the answers to all pages: at first, and after each of the saves. What a save
// answered itself comes after the pages.
type Looks [][]string

// Answers looks at all pages, and again after each save. So a copy that keeps old data in
// memory, or somebody else's, shows it. A page that takes too long is an error: the patch may
// never end.
func (p *Program) Answers(ctx context.Context) (Looks, error) {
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
	first, err := p.look(ctx, clients)
	if err != nil {
		return nil, err
	}
	l := Looks{first}
	for _, s := range saves {
		said := ""
		if s.path != "" {
			if said, err = p.ask(ctx, clients[s.user], s.path, s.form); err != nil {
				return nil, err
			}
			if !strings.HasPrefix(said, "200 ") {
				return nil, fmt.Errorf("%s does not work: status %.3s", s.what, said)
			}
		}
		next, err := p.look(ctx, clients)
		if err != nil {
			return nil, err
		}
		l = append(l, append(next, said))
	}
	return l, nil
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
// follow the data, or one of somebody else, which nobody wants.
func (l Looks) against(patched Looks) (differs string, err error) {
	for i, page := range pages {
		for j, other := range pages[:i] {
			for n := range l {
				if page.path == other.path && l[n][i] != l[n][j] && patched[n][i] == patched[n][j] {
					return "", fmt.Errorf("it shows %s and %s the same %s", other.user, page.user, page.path)
				}
			}
		}
		if l[0][i] != patched[0][i] && differs == "" {
			differs = page.path
		}
	}
	for n, save := range saves {
		for i, page := range pages {
			switch {
			case l[n][i] != l[n+1][i] && patched[n][i] == patched[n+1][i]:
				return "", fmt.Errorf("after %s, %s still shows the old data", save.what, page.path)
			case l[n][i] == patched[n][i] && l[n+1][i] != patched[n+1][i]:
				return "", fmt.Errorf("after %s, it answers %s differently from the original", save.what, page.path)
			}
		}
		if said := len(pages); l[n+1][said] != patched[n+1][said] && differs == "" {
			differs = save.path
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

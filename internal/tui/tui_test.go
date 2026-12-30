package tui

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
)

// agent is a made-up agent. Its watts are the number of its newest interval.
type agent struct {
	sync.Mutex
	seq   uint64
	err   error
	old   error    // of /services
	asked []uint64 // the since of every question
}

func (a *agent) set(f func()) { a.Lock(); defer a.Unlock(); f() }

func (a *agent) Health(context.Context) (api.HealthResponse, error) {
	a.Lock()
	defer a.Unlock()
	return api.HealthResponse{Node: "demo", Source: "mock", IntervalMS: 1000, LastSeq: a.seq}, a.err
}

func (a *agent) Intervals(_ context.Context, since uint64) (api.IntervalsResponse, error) {
	a.Lock()
	defer a.Unlock()
	a.asked = append(a.asked, since)
	r := api.IntervalsResponse{LatestSeq: a.seq}
	for s := since + 1; s <= a.seq; s++ {
		r.Intervals = append(r.Intervals, api.Interval{Seq: s, Time: start.Add(time.Duration(s) * time.Second), IntervalMS: 1000, IdleWatts: 1, ActiveJ: float64(s)})
	}
	return r, a.err
}

func (a *agent) Functions(_ context.Context, q api.Query) (api.FunctionsResponse, error) {
	a.Lock()
	defer a.Unlock()
	if !q.ByProgram {
		return api.FunctionsResponse{}, errors.New("a program with two processes would be there twice")
	}
	return api.FunctionsResponse{Window: api.Window{From: start, To: start.Add(q.Window)}}, a.err
}

func (a *agent) Services(_ context.Context, q api.Query) (api.ServicesResponse, error) {
	a.Lock()
	defer a.Unlock()
	return api.ServicesResponse{Window: api.Window{From: start, To: start.Add(q.Window), ShownJ: float64(a.seq)}, Count: 1,
		Services: []api.ServiceEnergy{{Service: api.Service{Name: "shop.service"}, EnergyJ: float64(a.seq)}}}, a.old
}

func (a *agent) Requests(context.Context, api.Query) (api.RequestsResponse, error) {
	return api.RequestsResponse{}, errors.New("nobody asked for this") // Health says that it has none
}

// screen is a made-up terminal that keeps what was drawn last.
type screen struct {
	sync.Mutex
	frame  string
	drawn  int
	closed bool
	keys   chan string
	size   chan os.Signal
	width  int
}

func (s *screen) Size() (int, int)          { s.Lock(); defer s.Unlock(); return s.width, 24 }
func (s *screen) Keys() <-chan string       { return s.keys }
func (s *screen) Resized() <-chan os.Signal { return s.size }
func (s *screen) Close()                    { s.Lock(); defer s.Unlock(); s.closed = true }
func (s *screen) Draw(f string) {
	s.Lock()
	defer s.Unlock()
	s.frame, s.drawn = strings.Join(lines(f), "\n"), s.drawn+1
}

func (s *screen) wait(t *testing.T, want string) string {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		s.Lock()
		frame := s.frame
		s.Unlock()
		if strings.Contains(frame, want) {
			return frame
		}
		if time.Now().After(end) {
			t.Fatalf("no %q in\n%s", want, frame)
		}
	}
}

func begin(t *testing.T, ctx context.Context, a *agent) (*screen, chan error) {
	s := &screen{keys: make(chan string), size: make(chan os.Signal), width: 80}
	end := make(chan error, 1)
	go func() {
		end <- Run(ctx, a, Options{Window: 10 * time.Second, Every: time.Millisecond}, func() (Terminal, error) { return s, nil })
	}()
	t.Cleanup(func() {
		select {
		case err := <-end:
			if err != nil || !s.closed {
				t.Errorf("Run ends with %v, terminal closed: %v", err, s.closed)
			}
		case <-time.After(10 * time.Second):
			t.Error("Run does not end")
		}
	})
	return s, end
}

func TestRun(t *testing.T) {
	a := &agent{seq: 500}
	s, _ := begin(t, context.Background(), a)
	s.wait(t, " 500.0 W above idle now")

	a.set(func() { a.seq = 501 })
	s.wait(t, " 501.0 W above idle now")

	// While it is paused, nothing moves. After that, nothing is missing.
	s.keys <- " "
	s.wait(t, "paused")
	a.set(func() { a.seq = 502; a.asked = nil })
	for asked := 0; asked < 3; time.Sleep(time.Millisecond) {
		a.set(func() { asked = len(a.asked) })
	}
	s.size <- nil // draws it again
	s.wait(t, " 501.0 W above idle at ")
	s.keys <- "s" // another list, from the same moment
	if frame := s.wait(t, " 50.10 "); !strings.Contains(frame, "shop.service") || !strings.Contains(frame, "paused") {
		t.Errorf("services while it is paused:\n%s", frame)
	}
	s.keys <- " "
	s.wait(t, " 502.0 W above idle now")
	s.wait(t, " 50.20 ")
	s.keys <- "p"
	s.wait(t, "ecobpf serve -requests")
	a.set(func() { a.old = errors.New("404: no such page") })
	s.keys <- "S"
	s.wait(t, "404: no such page")
	s.keys <- "f"
	s.wait(t, "watts per function")

	a.set(func() { a.err = errors.New("gone") })
	s.wait(t, "THE AGENT DOES NOT ANSWER")
	a.set(func() { a.err, a.seq = nil, 3 }) // started again
	if frame := s.wait(t, " 3.0 W above idle now"); strings.Contains(frame, "DOES NOT ANSWER") || !strings.Contains(frame, "    3 W ") {
		t.Errorf("after a new start:\n%s", frame)
	}

	s.Lock()
	s.width = 20
	s.Unlock()
	s.size <- nil
	s.wait(t, "bigger")
	s.keys <- "\x1b[A" // an arrow does nothing
	s.keys <- "x"
	s.keys <- "q"

	a.Lock()
	defer a.Unlock()
	if a.asked[0] == 0 {
		t.Error("it asks for everything again and again")
	}
}

func TestRunEnds(t *testing.T) {
	for _, key := range []string{"Q", "\x03", "\x1b"} {
		s, _ := begin(t, context.Background(), &agent{seq: 1})
		s.keys <- key
	}
	s, _ := begin(t, context.Background(), &agent{seq: 1})
	close(s.keys) // the terminal is gone

	ctx, cancel := context.WithCancel(context.Background())
	s, _ = begin(t, ctx, &agent{seq: 1})
	s.wait(t, "now")
	cancel() // a signal
}

func TestRunWithoutAgent(t *testing.T) {
	gone := errors.New("gone")
	err := Run(context.Background(), &agent{err: gone}, Options{}, func() (Terminal, error) {
		t.Error("it takes the terminal")
		return nil, nil
	})
	if err != gone {
		t.Error(err)
	}
	if err := Run(context.Background(), &agent{}, Options{}, func() (Terminal, error) { return nil, ErrNoTerminal }); err != ErrNoTerminal {
		t.Error(err)
	}
}

func TestLooks(t *testing.T) {
	for _, c := range []struct {
		env          string
		ascii, plain bool
		fails        bool
	}{
		{"TERM=xterm LANG=en_US.UTF-8", false, false, false},
		{"TERM=xterm LANG=C.utf8 NO_COLOR=1", false, true, false},
		{"TERM=xterm LANG=en_US.UTF-8 LC_ALL=C", true, false, false},
		{"TERM=xterm LC_CTYPE=UTF-8", false, false, false},
		{"TERM=xterm", true, false, false},
		{"TERM=linux LANG=en_US.UTF-8", true, false, false},
		{"TERM=dumb LANG=en_US.UTF-8", true, true, true},
		{"", true, true, true},
	} {
		ascii, plain, err := Looks(func(name string) string {
			for _, v := range strings.Fields(c.env) {
				if value, ok := strings.CutPrefix(v, name+"="); ok {
					return value
				}
			}
			return ""
		})
		if ascii != c.ascii || plain != c.plain || (err != nil) != c.fails {
			t.Errorf("%s: %v %v %v", c.env, ascii, plain, err)
		}
	}
}

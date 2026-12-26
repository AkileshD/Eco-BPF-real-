package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/demo/loadgen/load"
	"github.com/AkileshD/Eco-BPF-real-/internal/advisor"
	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/lab"
	"github.com/AkileshD/Eco-BPF-real-/internal/sandbox"
)

func TestMain(m *testing.M) {
	sandbox.Enter()
	os.Exit(m.Run())
}

// model gives one answer after the other, and keeps what it was asked.
type model struct {
	answers []string
	asked   []string
}

func (m *model) String() string { return "a made-up model" }

func (m *model) Ask(_ context.Context, chat []advisor.Message, words io.Writer) (string, error) {
	m.asked = append(m.asked, chat[len(chat)-1].Content)
	if len(chat) != 2*len(m.asked)-1 {
		return "", errors.New("the chat is not complete")
	}
	answer := m.answers[len(m.asked)-1]
	io.WriteString(words, answer)
	return answer, nil
}

func TestAsk(t *testing.T) {
	for typed, sent := range map[string]bool{"y\n": true, "YES\n": true, "n\n": false, "\n": false, "": false} {
		var talk strings.Builder
		m := &model{answers: []string{"use an index"}}
		s := suggestion{model: m, in: bufio.NewReader(strings.NewReader(typed)), talk: &talk, say: func(string) {}}
		answer, err := s.ask(context.Background(), []advisor.Message{{Role: "user", Content: "make it faster"}})
		if sent != (err == nil && answer == "use an index" && len(m.asked) == 1) || !sent && (err != errNotSent || len(m.asked) != 0) {
			t.Errorf("%q: %q, %v, asked %d times", typed, answer, err, len(m.asked))
		}
		if !strings.Contains(talk.String(), "--- to a made-up model ---\nmake it faster\n--- end ---") {
			t.Errorf("it did not show what it sends:\n%s", talk.String())
		}
	}
}

// Ctrl-C ends the wait for an answer that never comes.
func TestAskStops(t *testing.T) {
	nobody, typing := io.Pipe()
	defer typing.Close()
	ctx, stop := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, stop)
	s := suggestion{model: &model{}, in: bufio.NewReader(nobody), talk: io.Discard, say: func(string) {}}
	if _, err := s.ask(ctx, []advisor.Message{{Role: "user", Content: "hello"}}); err != errNotSent {
		t.Error(err)
	}
}

func TestDescribe(t *testing.T) {
	got := describe("search.rankNaive", lab.Lap{JPerRequest: 0.09}, []api.Function{
		{Function: "x/search.Tokenize", SelfPct: 40, TotalPct: 41}, {Function: "x/search.rankNaive", SelfPct: 3, TotalPct: 88}})
	want := "A request needs an estimated 90.0 mJ. 88% of it goes to search.rankNaive and everything that it calls. These functions use the most themselves:\n- 40% search.Tokenize\n- 3% search.rankNaive"
	if got != want {
		t.Errorf("got\n%s", got)
	}
}

// agent is a made-up one: every program always uses 10 W.
func agent(t *testing.T) *api.Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == api.PathHealth {
			now := time.Now()
			json.NewEncoder(w).Encode(api.HealthResponse{Source: "mock", LastInterval: &now})
			return
		}
		from, _ := time.Parse(time.RFC3339Nano, r.URL.Query().Get("from"))
		to, _ := time.Parse(time.RFC3339Nano, r.URL.Query().Get("to"))
		json.NewEncoder(w).Encode(api.FunctionsResponse{Window: api.Window{From: from, To: to, ShownJ: 10 * to.Sub(from).Seconds()},
			Functions: []api.Function{{Function: "x/search.rankNaive", TotalPct: 88}}})
	}))
	t.Cleanup(srv.Close)
	return api.NewClient(srv.URL)
}

// The plan's check: a suggestion is built and raced, and what does not work goes back to the model.
func TestSuggest(t *testing.T) {
	out, err := exec.Command("go", "env", "GOCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	fix := func(body string) string {
		return "I change it.\n```go\n//go:noinline\nfunc rankNaive(c *Corpus, query string, limit int) []Result {\n" + body + "\n}\n```"
	}
	broken, wrong, good := fix("return faster(c, query, limit)"), fix("return nil"), fix("return rankOptimized(c, query, limit)")
	race := lab.Race{Agent: agent(t), Settle: 200 * time.Millisecond, Run: 2 * time.Second, Runs: 1, Progress: func(s string) { t.Log(s) },
		Load: load.Config{Users: 2, Rate: 20, Students: 100, Mix: load.Mix{Search: 1}, Seed: 1}}
	try := func(answers ...string) (*model, lab.Result, bool, error, string) {
		m := &model{answers: answers}
		dir := t.TempDir()
		s := suggestion{function: "search.rankNaive", model: m, tries: 4, save: filepath.Join(dir, "x.patch"), yes: true, talk: io.Discard, say: func(s string) { t.Log(s) }}
		res, tried, err := s.run(context.Background(), workshop{dir: dir, cache: strings.TrimSpace(string(out)), say: s.say}, race, "../..")
		patch, _ := os.ReadFile(s.save)
		return m, res, tried, err, string(patch)
	}

	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" { // no sandbox: it builds the patch but does not run it
		m, _, tried, err, patch := try("I don't know.", broken, good)
		if err != nil || tried || len(m.asked) != 3 || !strings.Contains(m.asked[2], "undefined: faster") || !strings.Contains(patch, "+\treturn rankOptimized(") {
			t.Errorf("tried %v, %v, asked %d times, the patch is\n%s", tried, err, len(m.asked), patch)
		}
		return
	}
	m, res, tried, err, patch := try("I don't know.", broken, wrong, good)
	if err != nil || !tried || !res.Same || len(res.Changed) != 1 || res.Original.JPerRequest <= 0 || res.Patched.JPerRequest <= 0 {
		t.Fatalf("tried %v, %+v, %v", tried, res, err)
	}
	for i, want := range []string{"88% of it goes to search.rankNaive", "no block that starts with", "undefined: faster", "it answers /search?q=binary+trees differently"} {
		if !strings.Contains(m.asked[i], want) {
			t.Errorf("message %d: want %q in\n%s", i+1, want, m.asked[i])
		}
	}
	if !strings.Contains(patch, "+\treturn rankOptimized(") {
		t.Errorf("the patch is\n%s", patch)
	}
	if _, _, _, err, _ := try("no", "no", "no", "no"); err == nil || !strings.Contains(err.Error(), "found nothing that works") {
		t.Errorf("four bad answers: %v", err)
	}
}

package advisor

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func find(t *testing.T, function string) Target {
	t.Helper()
	target, err := Find("../..", function)
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func TestFind(t *testing.T) {
	naive := find(t, "github.com/AkileshD/Eco-BPF-real-/demo/app/search.rankNaive")
	if naive.Function != "search.rankNaive" || naive.File != "demo/app/search/rank_naive.go" {
		t.Errorf("%s in %s", naive.Function, naive.File)
	}
	for _, want := range []string{"func Tokenize(", "// Corpus is", "type index struct", "titleWeight = 2"} {
		if !strings.Contains(naive.Uses, want) {
			t.Errorf("the model does not see %q", want)
		}
	}
	for _, not := range []string{"func rankNaive(", "func rankOptimized(", "func Load("} { // what the file does not use
		if strings.Contains(naive.Uses, not) {
			t.Errorf("the model sees %q", not)
		}
	}
	if f := find(t, "web.(*Server).search").File; f != "demo/app/web/server.go" {
		t.Errorf("the method is in %s", f)
	}
	for function, want := range map[string]string{"rankNaive": "no package", "swim.Fast": "no package swim", "search.rankFast": "no function rankFast"} {
		if _, err := Find("../..", function); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", function, err, want)
		}
	}
	if _, err := Find(t.TempDir(), "search.rankNaive"); err == nil || !strings.Contains(err.Error(), "-src must be the EcoBPF repository") {
		t.Errorf("another folder: %v", err)
	}
}

func TestQuestion(t *testing.T) {
	q := find(t, "search.rankNaive").Question("A request needs an estimated 90.0 mJ.")
	for _, want := range []string{"search.rankNaive is a function", "estimated 90.0 mJ", "The file demo/app/search/rank_naive.go:\n\n```go\npackage search", "func Tokenize(", "Keep nothing from the database in memory after a request"} {
		if !strings.Contains(q, want) {
			t.Errorf("want %q in\n%s", want, q)
		}
	}
	if strings.Contains(q, "can keep it") {
		t.Error("it invites the model to keep data that changes")
	}
}

// fix is an answer as a small model gives it: it repeats what it was shown, forgets the
// package line, and leaves an import behind that nothing uses.
const fix = "I use the index.\n\n```go\nimport (\n    \"math\"\n    \"sort\"\n    \"sync\"\n)\n\n" +
	"type Doc struct {\n    ID     int\n    Kind   string // a kind\n    Title  string\n    Body   string\n    Posted string\n}\n\n" +
	"var calls sync.Map\n\n" +
	"//go:noinline\nfunc rankNaive(c *Corpus, query string, limit int) []Result {\n    calls.Store(query, limit)\n    return rankOptimized(c, query, limit)\n}\n```\nDone."

func TestPatch(t *testing.T) {
	target := find(t, "search.rankNaive")
	patch, err := target.Patch(context.Background(), fix)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"\npackage search\n\n//go:noinline", "\n// Package search ranks.\npackage search // here\n\n//go:noinline"} {
		late, err := target.Patch(context.Background(), strings.Replace(fix, "//go:noinline", line, 1))
		if err != nil || string(late) != string(patch) {
			t.Errorf("with the package line below the imports: %v\n%s", err, late)
		}
	}
	dir := t.TempDir()
	file := filepath.Join(dir, target.File)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(target.Source), 0o600); err != nil {
		t.Fatal(err)
	}
	git := exec.Command("git", "apply", "-")
	git.Dir, git.Stdin, git.Env = dir, strings.NewReader(string(patch)), append(os.Environ(), "GIT_CEILING_DIRECTORIES="+filepath.Dir(dir))
	if out, err := git.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s\n%s", err, out, patch)
	}
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	want := `package search

import "sync"

//go:noinline
func rankNaive(c *Corpus, query string, limit int) []Result {
	calls.Store(query, limit)
	return rankOptimized(c, query, limit)
}

var calls sync.Map
`
	if string(got) != want {
		t.Errorf("the file is now\n%s", got)
	}
}

// The slow part can be in a helper of the same file: a new helper alone is a patch too.
func TestPatchOfAHelper(t *testing.T) {
	target := find(t, "report.buildRowByRow")
	patch, err := target.Patch(context.Background(), "```go\n// dayRows asks once.\nfunc dayRows(db *sql.DB, courseID int) ([]Day, error) {\n\treturn nil, nil\n}\n```")
	if err != nil {
		t.Fatal(err)
	}
	if s := string(patch); !strings.Contains(s, "+// dayRows asks once.") || strings.Contains(s, "-func buildRowByRow(") {
		t.Errorf("the patch is\n%s", s)
	}
}

func TestPatchSaysWhatIsWrong(t *testing.T) {
	block := func(code string) string { return "```go\n" + code + "\n```" }
	const keep = "\nfunc rankNaive(c *Corpus, query string, limit int) []Result { return nil }"
	target := find(t, "search.rankNaive")
	for want, answer := range map[string]string{
		"no block":                              "use an index",
		"this is not Go":                        block("func rankNaive( {"),
		"in package search, not main":           block("package main" + keep),
		"the new function rankNaive is missing": block("func faster() {}"),
		"uniq is in another file, search.go":    block("func uniq(xs []string) []string { return xs }" + keep),
		"the same as before":                    block(target.Source),
	} {
		if _, err := target.Patch(context.Background(), answer); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %q", err, want)
		}
	}
}

// The comment above the old function stays if the new one has none.
func TestMergeKeepsComment(t *testing.T) {
	got, err := find(t, "search.rankNaive").merge("func rankNaive(c *Corpus, query string, limit int) []Result { return nil }")
	if err != nil || !strings.Contains(got, "//go:noinline\nfunc rankNaive(") || strings.Contains(got, "import") {
		t.Errorf("%v\n%s", err, got)
	}
}

func TestAgain(t *testing.T) {
	folder := t.TempDir()
	if err := os.MkdirAll(filepath.Join(folder, "demo/app/search"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "demo/app/search/x.go"), []byte("package search\n\tavg := 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := Again("it does not build\ndemo/app/search/x.go:2:2: declared and not used: avg\ndemo/app/search/gone.go:1:1: what", folder)
	if !strings.Contains(got, "declared and not used: avg\n    in the line: avg := 1\ndemo/app/search/gone.go:1:1: what\n") {
		t.Errorf("got\n%s", got)
	}
	if got := Again(strings.Repeat("x", 9000), folder); len(got) > 2500 {
		t.Errorf("a message of %d characters", len(got))
	}
}

func TestOllama(t *testing.T) {
	var asked struct {
		Model     string
		Messages  []Message
		KeepAlive *int `json:"keep_alive"`
	}
	answer := `{"message":{"role":"assistant","content":"Use \u001b[2Jan "}}` + "\n" + `{"message":{"content":"index.\nOK"},"done":true,"done_reason":"stop"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			w.Write([]byte(`{"models":[{"name":"small:1b","size":1300000000}]}`))
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&asked); err != nil {
			t.Error(err)
		}
		if asked.Model == "big" {
			http.Error(w, `{"error":"model not found"}`, http.StatusNotFound)
			return
		}
		w.Write([]byte(answer))
	}))
	defer srv.Close()
	ask := func(name string) (string, string, error) {
		var words strings.Builder
		got, err := Ollama{URL: srv.URL + "/", Name: name}.Ask(context.Background(), []Message{{"user", "hello"}}, &words)
		return got, words.String(), err
	}
	got, words, err := ask("small:1b")
	if err != nil || got != "Use \x1b[2Jan index.\nOK" || strings.Contains(words, "\x1b") || !strings.HasSuffix(words, "an index.\nOK") {
		t.Errorf("%q, shown as %q, %v", got, words, err)
	}
	if asked.KeepAlive == nil || *asked.KeepAlive != 0 || len(asked.Messages) != 1 || asked.Messages[0].Content != "hello" {
		t.Errorf("asked %+v: the model must leave the memory right after", asked)
	}
	if _, _, err := ask("big"); err == nil || !strings.Contains(err.Error(), "downloads none. It has: small:1b (1.3 GB)") {
		t.Errorf("a model that is not there: %v", err)
	}
	answer = `{"message":{"content":"x"},"done":true,"done_reason":"length"}`
	if _, _, err := ask("small:1b"); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Errorf("a cut answer: %v", err)
	}
	answer = `{"error":"out of memory"}`
	if _, _, err := ask("small:1b"); err == nil || !strings.Contains(err.Error(), "ollama: out of memory") {
		t.Errorf("an error in the middle: %v", err)
	}
	srv.Close()
	if _, _, err := ask("small:1b"); err == nil || !strings.Contains(err.Error(), "ollama serve") {
		t.Errorf("no Ollama: %v", err)
	}
}

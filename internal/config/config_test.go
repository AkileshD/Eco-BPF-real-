package config

import (
	"errors"
	"flag"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var commands = []string{"power", "serve", "energy"}

func serveFlags() (*flag.FlagSet, *time.Duration, *float64, *int, *string, *bool) {
	fl := flag.NewFlagSet("serve", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	iv := fl.Duration("interval", time.Second, "")
	mw := fl.Float64("max-watts", 250, "")
	keep := fl.Int("keep", 300, "")
	addr := fl.String("addr", "127.0.0.1:7070", "")
	js := fl.Bool("json", false, "")
	fl.String(FlagName, "", "")
	return fl, iv, mw, keep, addr, js
}

func TestApplyThenFlagsWin(t *testing.T) {
	f, err := Parse("c.json", []byte(`{
		"serve": {"interval": "500ms", "max-watts": 120.5, "keep": 600, "addr": "0.0.0.0:9", "json": true},
		"energy": {"n": 3}
	}`), commands)
	if err != nil {
		t.Fatal(err)
	}
	fl, iv, mw, keep, addr, js := serveFlags()
	if err := fl.Parse([]string{"-keep", "50"}); err != nil {
		t.Fatal(err)
	}
	if err := f.Apply(fl); err != nil {
		t.Fatal(err)
	}
	if *iv != 500*time.Millisecond || *mw != 120.5 || *keep != 50 || *addr != "0.0.0.0:9" || !*js {
		t.Errorf("got interval %v max-watts %v keep %v addr %q json %v", *iv, *mw, *keep, *addr, *js)
	}
}

func TestNoSectionChangesNothing(t *testing.T) {
	f, err := Parse("c.json", []byte(`{"energy": {"n": 3}}`), commands)
	if err != nil {
		t.Fatal(err)
	}
	fl, iv, _, keep, _, _ := serveFlags()
	if err := f.Apply(fl); err != nil {
		t.Fatal(err)
	}
	if *iv != time.Second || *keep != 300 {
		t.Error("defaults changed")
	}
}

func TestErrors(t *testing.T) {
	parse := []struct{ name, text, want string }{
		{"not json", `{`, "want {"},
		{"not an object", `[1]`, "want {"},
		{"section not an object", `{"serve": 3}`, "want {"},
		{"unknown command", `{"sevre": {}}`, `unknown command "sevre"`},
		{"trailing text", `{} {}`, "text after"},
	}
	for _, tc := range parse {
		if _, err := Parse("c.json", []byte(tc.text), commands); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
	apply := []struct{ name, text, want string }{
		{"unknown flag", `{"serve": {"kep": 3}}`, `serve.kep: "ecobpf serve" has no -kep flag`},
		{"bad value", `{"serve": {"interval": "soon"}}`, "serve.interval"},
		{"wrong type", `{"serve": {"keep": 2.5}}`, "serve.keep"},
		{"object value", `{"serve": {"keep": {"a": 1}}}`, "want a string, number or boolean"},
		{"null value", `{"serve": {"keep": null}}`, "want a string, number or boolean"},
		{"config in config", `{"serve": {"config": "/x"}}`, "cannot name another config file"},
	}
	for _, tc := range apply {
		f, err := Parse("c.json", []byte(tc.text), commands)
		if err != nil {
			t.Fatalf("%s: parse: %v", tc.name, err)
		}
		fl, _, _, _, _, _ := serveFlags()
		if err := f.Apply(fl); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}

// Merge changes only the named settings, and what it writes is what Apply reads.
func TestMerge(t *testing.T) {
	out, err := Merge([]byte(`{"energy": {"n": 5}, "serve": {"keep": 600, "addr": "127.0.0.1:1"}}`), "serve",
		map[string]string{"addr": "127.0.0.1:7071", "max-watts": "20.5", "interval": "500ms", "json": "true"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"n": 5`, `"max-watts": 20.5`, `"interval": "500ms"`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("no %s in\n%s", want, out)
		}
	}
	f, err := Parse("c.json", out, commands)
	if err != nil {
		t.Fatal(err)
	}
	fl, iv, mw, keep, addr, js := serveFlags()
	if err := f.Apply(fl); err != nil {
		t.Fatal(err)
	}
	if *iv != 500*time.Millisecond || *mw != 20.5 || *keep != 600 || *addr != "127.0.0.1:7071" || !*js {
		t.Errorf("read back: %v %v %v %v %v", *iv, *mw, *keep, *addr, *js)
	}
	if out, err := Merge(nil, "serve", map[string]string{"keep": "1"}); err != nil || string(out) != "{\n  \"serve\": {\n    \"keep\": 1\n  }\n}\n" {
		t.Errorf("new file: %q, %v", out, err)
	}
	if _, err := Merge([]byte("{"), "serve", nil); err == nil {
		t.Error("broken file accepted")
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	if _, err := Load(filepath.Join(dir, "none.json"), commands); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing file: %v", err)
	}
	p := filepath.Join(dir, "config.json")
	os.WriteFile(p, []byte(`{"power": {"interval": "2s"}}`), 0o644)
	f, err := Load(p, commands)
	if err != nil || f.Path != p {
		t.Fatalf("load: %v", err)
	}
}

func TestDefaultPath(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if p, _ := DefaultPath(env(map[string]string{"XDG_CONFIG_HOME": "/x", "HOME": "/h"})); p != "/x/ecobpf/config.json" {
		t.Errorf("xdg: %s", p)
	}
	if p, _ := DefaultPath(env(map[string]string{"HOME": "/h"})); p != filepath.Join("/h", ".config", "ecobpf", "config.json") {
		t.Errorf("home: %s", p)
	}
	if _, err := DefaultPath(env(nil)); err == nil {
		t.Error("no env: want error")
	}
}

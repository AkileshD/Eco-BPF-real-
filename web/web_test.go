package web

import (
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

func get(t *testing.T, h http.Handler, method, path string) (*http.Response, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	res := rec.Result()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

func TestHandler(t *testing.T) {
	h := Handler()
	res, body := get(t, h, "GET", "/")
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") || !strings.Contains(body, "<title>EcoBPF</title>") {
		t.Fatalf("/: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	if res.Header.Get("Cache-Control") != "no-cache" || res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers: %v", res.Header)
	}
	for path, ctype := range map[string]string{"/app.js": "text/javascript", "/theme.js": "text/javascript", "/page-now.js": "text/javascript", "/app.css": "text/css"} {
		res, _ := get(t, h, "GET", path)
		if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), ctype) {
			t.Errorf("%s: %d %q", path, res.StatusCode, res.Header.Get("Content-Type"))
		}
	}
	if res, _ := get(t, h, "GET", "/nope.js"); res.StatusCode != 404 {
		t.Errorf("missing file: %d", res.StatusCode)
	}
	if res, _ := get(t, h, "HEAD", "/"); res.StatusCode != 200 {
		t.Errorf("HEAD: %d", res.StatusCode)
	}
	if res, _ := get(t, h, "POST", "/"); res.StatusCode != 405 || res.Header.Get("Allow") != "GET, HEAD" {
		t.Errorf("POST: %d", res.StatusCode)
	}
}

// The page loads only its own files, says nowhere that a function's energy is known exactly,
// and asks only the agent's /api/v1 (plus On Campus's status, whose address the user sets).
func TestPageContract(t *testing.T) {
	read := func(name string) string {
		b, err := fs.ReadFile(Static(), name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	html := read("index.html")
	// The theme is chosen before the first paint, by a script in <head> before the stylesheet.
	head, body, _ := strings.Cut(html, "</head>")
	if i, j := strings.Index(head, `<script src="theme.js"></script>`), strings.Index(head, `<link rel="stylesheet"`); i < 0 || j < 0 || i > j {
		t.Error("theme.js must load in <head>, before the stylesheet")
	}
	app := read("app.js")
	if !strings.Contains(read("theme.js"), `localStorage.getItem("ecobpf.theme")`) || !strings.Contains(app, `save("ecobpf.theme"`) {
		t.Error("theme.js and app.js don't use the same name for the theme")
	}

	all := html
	err := fs.WalkDir(Static(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || name == "index.html" {
			return err
		}
		text := read(name)
		all += text
		if strings.HasSuffix(name, ".js") && name != "theme.js" && strings.Count(body, `<script src="`+name+`"></script>`) != 1 {
			t.Errorf("index.html doesn't load %s once", name)
		}
		if n := strings.Count(text, "fetch("); name != "app.js" && n != 0 {
			t.Errorf("%s asks for something itself; only app.js does", name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if m := regexp.MustCompile(`(?i)((src|href)="|url\(["']?)(https?:)?//`).FindString(all); m != "" {
		t.Errorf("a file from somewhere else: %s", m)
	}
	if strings.Contains(strings.ToLower(all), "measured") {
		t.Error(`the dashboard says "measured"; every number of a function is an estimate`)
	}
	if strings.Count(app, "fetch(") != 2 || !strings.Contains(app, `const API = "/api/v1"`) || !strings.Contains(app, "fetch(API + path,") || !strings.Contains(app, `.ocURL + "/staff-room/status.json",`) {
		t.Error("app.js asks for something else than /api/v1 and On Campus's status")
	}
}

// TestLogicJS runs web/logic_test.js under node. Without node it is skipped, unless
// ECOBPF_REQUIRE_NODE=1 (set in CI), where a missing node fails the test: a silent skip
// would make a green CI run say nothing about the dashboard logic.
func TestLogicJS(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("ECOBPF_REQUIRE_NODE") == "1" {
			t.Fatal("node not found and ECOBPF_REQUIRE_NODE=1")
		}
		t.Skip("node not installed")
	}
	// go test repeats a passed test only when a file that the test itself opened has changed. It
	// can't see what node reads.
	if _, err := os.ReadFile("logic_test.js"); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, "logic_test.js").CombinedOutput()
	if err != nil {
		t.Fatalf("logic_test.js: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

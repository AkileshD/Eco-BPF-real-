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
	for path, ctype := range map[string]string{"/app.js": "text/javascript", "/theme.js": "text/javascript", "/logic.js": "text/javascript", "/app.css": "text/css"} {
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

// The page has the six tabs, loads only local files, and fetches only the agent's
// /api/v1 (plus On Campus's status endpoint, which the user points it at).
func TestPageContract(t *testing.T) {
	read := func(name string) string {
		b, err := fs.ReadFile(Static(), name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	html := read("index.html")
	for _, tab := range []string{"live", "flame", "functions", "processes", "variants", "advisor"} {
		if !strings.Contains(html, `data-tab="`+tab+`"`) || !strings.Contains(html, `id="view-`+tab+`"`) {
			t.Errorf("tab %s missing", tab)
		}
	}
	// M1: the saved theme is applied before the first paint, by a script in <head>
	// ahead of the stylesheet (app.js runs after the page has rendered).
	head := html[:strings.Index(html, "</head>")]
	if i, j := strings.Index(head, `<script src="theme.js"></script>`), strings.Index(head, `<link rel="stylesheet"`); i < 0 || j < 0 || i > j {
		t.Error("theme.js must load in <head>, before the stylesheet")
	}
	if th := read("theme.js"); !strings.Contains(th, `localStorage.getItem("ecobpf.theme")`) || !strings.Contains(read("app.js"), `localStorage.setItem("ecobpf.theme"`) {
		t.Error("theme.js and app.js disagree on the storage key")
	}
	all := html + read("app.js") + read("theme.js") + read("logic.js") + read("app.css")
	if m := regexp.MustCompile(`(?i)(src|href)="(https?:)?//`).FindString(all); m != "" {
		t.Errorf("external resource: %s", m)
	}
	if strings.Contains(strings.ToLower(all), "measured") {
		t.Error(`the dashboard says "measured"; every per-function number is an estimate`)
	}
	app := read("app.js")
	for _, m := range regexp.MustCompile(`(?:^|[^.\w])get\(([^)]*)\)`).FindAllStringSubmatch(app, -1) {
		if arg := m[1]; arg != "path" && !strings.HasPrefix(arg, "API") && !strings.HasPrefix(arg, "fnQuery") {
			t.Errorf("fetch outside /api/v1: get(%s)", arg)
		}
	}
	if !strings.Contains(app, `const API = "/api/v1"`) || !strings.Contains(app, "/staff-room/status.json") {
		t.Error("API base or On Campus status path changed")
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
	out, err := exec.Command(node, "logic_test.js").CombinedOutput()
	if err != nil {
		t.Fatalf("logic_test.js: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

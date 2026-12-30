package endpoint

import "testing"

const web = "github.com/AkileshD/Eco-BPF-real-/demo/app/web"

// serve is the net/http part every request stack starts with.
var serve = []string{"runtime.goexit", "net/http.(*conn).serve", "net/http.serverHandler.ServeHTTP"}

func stack(frames ...string) []string { return append(append([]string(nil), serve...), frames...) }

func TestGoHTTP(t *testing.T) {
	tests := []struct {
		name   string
		frames []string
		want   string
		ok     bool
	}{
		{"On Campus search: gate, mux, middleware closure, -fm wrapper", stack(
			"net/http.HandlerFunc.ServeHTTP", web+".(*Server).gated.func1", "net/http.(*ServeMux).ServeHTTP",
			"net/http.HandlerFunc.ServeHTTP", web+".(*Server).requireLogin.func1", web+".(*Server).search-fm",
			web+".(*Server).search", "github.com/AkileshD/Eco-BPF-real-/demo/app/search.rankNaive",
		), web + ".(*Server).search", true},
		{"handler without middleware", stack(
			"net/http.(*ServeMux).ServeHTTP", "net/http.HandlerFunc.ServeHTTP", web+".(*Server).noticeBoard-fm",
			web+".(*Server).noticeBoard", "html/template.(*Template).Execute",
		), web + ".(*Server).noticeBoard", true},
		{"mock workload: plain function handler", []string{
			"net/http.HandlerFunc.ServeHTTP", "main.handleLogin", "crypto/sha256.block",
		}, "main.handleLogin", true},
		{"handler is the leaf", stack("net/http.HandlerFunc.ServeHTTP", "main.handleLogin"), "main.handleLogin", true},
		{"inline func handler", stack("net/http.HandlerFunc.ServeHTTP", "main.main.func1", "strings.Repeat"), "main.main.func1", true},
		{"a handler that called a small function is missing", stack("net/http.HandlerFunc.ServeHTTP", "time.Since"), "net/http.HandlerFunc.ServeHTTP", true},
		{"assembly of the runtime", stack("net/http.HandlerFunc.ServeHTTP", "memeqbody"), "net/http.HandlerFunc.ServeHTTP", true},
		{"the mux at work", stack("net/http.(*ServeMux).ServeHTTP", "net/http.(*ServeMux).findHandler", "net/url.(*URL).EscapedPath"), "net/http.(*ServeMux).ServeHTTP", true},
		{"a handler of the standard library", stack("net/http.(*ServeMux).ServeHTTP", "net/http.HandlerFunc.ServeHTTP", "net/http/pprof.Index", "text/template.x"), "net/http/pprof.Index", true},
		{"its proxy", stack("net/http/httputil.(*ReverseProxy).ServeHTTP", "io.Copy"), "net/http/httputil.(*ReverseProxy).ServeHTTP", true},
		{"only closures below", stack("net/http.HandlerFunc.ServeHTTP", "main.main.func1", "main.main.func1.1"), "main.main.func1", true},
		{"file server: only net/http below", stack(
			"net/http.HandlerFunc.ServeHTTP", "net/http.StripPrefix.func1", "net/http.(*fileHandler).ServeHTTP",
			"net/http.serveFile", "net/http.serveContent",
		), "net/http.(*fileHandler).ServeHTTP", true},
		{"file server over HTTP/2, Go 1.27", []string{
			"runtime.goexit", "net/http/internal/http2.(*serverConn).processHeaders.gowrap1", "net/http/internal/http2.(*serverConn).runHandler",
			"net/http.serverHandler.ServeHTTP", "net/http.(*fileHandler).ServeHTTP", "net/http.serveContent", "net/http/internal/http2.(*responseWriter).Write",
		}, "net/http.(*fileHandler).ServeHTTP", true},
		{"the HTTP/2 connection itself", []string{
			"runtime.goexit", "net/http/internal/http2.(*serverConn).serve", "net/http/internal/http2.(*serverConn).processFrame",
		}, "", false},
		{"kernel leaf right after dispatch", stack("net/http.HandlerFunc.ServeHTTP", "[kernel]"), "net/http.HandlerFunc.ServeHTTP", true},
		{"handler above a kernel leaf", stack("net/http.HandlerFunc.ServeHTTP", "main.upload", "syscall.Syscall", "[kernel]"), "main.upload", true},
		{"go-statement wrapper skipped", stack("net/http.HandlerFunc.ServeHTTP", "main.serve.gowrap1", "main.work"), "main.work", true},
		{"client call inside a handler is not a dispatch", stack(
			"net/http.HandlerFunc.ServeHTTP", "main.proxy", "net/http.(*Client).Do", "net/http.(*Transport).roundTrip",
		), "main.proxy", true},
		{"background goroutine", []string{"runtime.goexit", "main.(*pool).worker", "main.waste"}, "", false},
		{"GC", []string{"runtime.gcBgMarkWorker", "runtime.gcDrain"}, "", false},
		{"no frames", nil, "", false},
		{"kernel only", []string{"[kernel]"}, "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Default must give the same answer: adding Caddy changes no other Go server's rows.
			for name, find := range map[string]Finder{"GoHTTP": GoHTTP{}, "Default": Default} {
				if got, ok := find.Handler(tc.frames); got != tc.want || ok != tc.ok {
					t.Errorf("%s = %q, %v; want %q, %v", name, got, ok, tc.want, tc.ok)
				}
			}
		})
	}
}

func TestMethod(t *testing.T) {
	if a, b := Method("a/b.(*T).M"), Method("a/b.T.M"); a != b || a != "a/b.T.M" {
		t.Errorf("a method and its wrapper differ: %q, %q", a, b)
	}
	if a, b := Method("a/b.(*T).M"), Method("a/b.(*U).M"); a == b {
		t.Errorf("two types share %q", a)
	}
}

func TestLabel(t *testing.T) {
	for in, want := range map[string]string{
		web + ".(*Server).search":           "web.(*Server).search",
		"main.handleLogin":                  "main.handleLogin",
		"net/http.(*fileHandler).ServeHTTP": "http.(*fileHandler).ServeHTTP",
		"":                                  "",
	} {
		if got := Label(in); got != want {
			t.Errorf("Label(%q) = %q, want %q", in, got, want)
		}
	}
}

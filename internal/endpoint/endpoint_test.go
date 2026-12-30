package endpoint

import (
	"slices"
	"testing"
)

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

// Stacks of real servers (Gin 1.13, Echo 4.16, chi 5.5, gorilla/mux 1.8, httprouter 1.3,
// Fiber 2.52), from the first frame below the server on.
func TestFrameworks(t *testing.T) {
	const (
		std   = "net/http.HandlerFunc.ServeHTTP"
		gin   = "github.com/gin-gonic/gin."
		echo  = "github.com/labstack/echo/v4."
		chi   = "github.com/go-chi/chi/v5."
		fiber = "github.com/gofiber/fiber/v2."
	)
	ginChain := []string{gin + "(*Engine).ServeHTTP", gin + "(*Engine).handleHTTPRequest", gin + "(*Context).Next", gin + "LoggerWithConfig.func1", gin + "(*Context).Next", "main.ginAuth", gin + "(*Context).Next"}
	echoChain := []string{echo + "(*Echo).ServeHTTP", "github.com/labstack/echo/v4/middleware.LoggerWithConfig.func3.1", "main.main.Recover.RecoverWithConfig.func5.1", "main.echoAuth.func1", echo + "(*Echo).add.func1"}
	chiChain := []string{chi + "(*Mux).ServeHTTP", std, "github.com/go-chi/chi/v5/middleware.RequestID.func1", std, chi + "(*Mux).routeHTTP-fm", chi + "(*Mux).routeHTTP"}
	fiberChain := []string{fiber + "(*App).handler-fm", fiber + "(*App).handler", fiber + "(*App).next"}
	for _, tc := range []struct {
		name   string
		chain  []string
		more   []string
		want   string
		noHTTP bool
	}{
		{"Gin", ginChain, []string{"main.ginSearch", gin + "(*Context).Render", "github.com/gin-gonic/gin/render.(*JSON).Render"}, "main.ginSearch", false},
		{"Gin, its middleware", ginChain[:6], []string{"net/textproto.MIMEHeader.Get"}, "main.ginAuth", false},
		{"Gin's logger", ginChain[:4], []string{"fmt.Fprint"}, gin + "LoggerWithConfig.func1", false},
		{"Gin itself", ginChain[:2], []string{gin + "(*node).getValue"}, gin + "(*Engine).ServeHTTP", false},
		{"Gin between two handlers", ginChain, []string{"runtime.convT"}, gin + "(*Engine).ServeHTTP", false},
		{"Gin's files", ginChain, []string{gin + "(*RouterGroup).createStaticHandler.func1", "net/http.(*fileHandler).ServeHTTP"}, "net/http.(*fileHandler).ServeHTTP", false},
		{"Echo", echoChain, []string{"main.api.echoSearch-fm", "main.api.echoSearch", echo + "(*context).JSON"}, "main.api.echoSearch", false},
		{"Echo itself", echoChain[:1], []string{echo + "(*Router).Find"}, echo + "(*Echo).ServeHTTP", false},
		{"chi", chiChain, []string{std, "main.(*api).chiList-fm", "main.(*api).chiList"}, "main.(*api).chiList", false},
		{"chi, a handler with its own type", chiChain, []string{"main.(*page).ServeHTTP"}, "main.(*page).ServeHTTP", false},
		{"chi itself", chiChain, []string{chi + "(*node).FindRoute"}, chi + "(*Mux).ServeHTTP", false},
		{"gorilla/mux", []string{"github.com/gorilla/mux.(*Router).ServeHTTP"}, []string{std, "main.muxSearch"}, "main.muxSearch", false},
		{"httprouter", []string{"github.com/julienschmidt/httprouter.(*Router).ServeHTTP"}, []string{"main.hrSearch"}, "main.hrSearch", false},
		{"Fiber", fiberChain, []string{"main.fiberList", fiber + "(*Ctx).JSON", "encoding/json.Marshal"}, "main.fiberList", true},
		{"Fiber itself", fiberChain, []string{fiber + "(*Route).match"}, fiber + "(*App).next", true},
		{"fasthttp reads a request", nil, []string{fasthttp + "(*RequestHeader).tryRead", "bufio.(*Reader).Peek"}, "", true},
	} {
		frames := append(append([]string(nil), serve...), "net/http.(*ServeMux).ServeHTTP")
		if tc.noHTTP {
			frames = []string{"runtime.goexit", fasthttp + "(*workerPool).workerFunc", fasthttp + "(*Server).serveConn-fm", fasthttp + "(*Server).serveConn"}
		}
		frames = append(append(frames, tc.chain...), tc.more...)
		if got, ok := Default.Handler(frames); got != tc.want || ok != (tc.want != "") {
			t.Errorf("%s: %q, %v; want %q", tc.name, got, ok, tc.want)
		}
		if !slices.ContainsFunc(frames, Serving) {
			t.Errorf("%s: not part of serving", tc.name)
		}
	}
}

func BenchmarkHandler(b *testing.B) {
	frames := stack("net/http.(*ServeMux).ServeHTTP", "net/http.HandlerFunc.ServeHTTP", web+".(*Server).requireLogin.func1", web+".(*Server).search-fm",
		web+".(*Server).search", "github.com/AkileshD/Eco-BPF-real-/demo/app/search.rankNaive", "github.com/AkileshD/Eco-BPF-real-/demo/app/search.Tokenize", "strings.FieldsFunc", "runtime.growslice", "runtime.memmove")
	for b.Loop() {
		Default.Handler(frames)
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
		web + ".(*Server).search":                       "web.(*Server).search",
		"main.handleLogin":                              "main.handleLogin",
		"net/http.(*fileHandler).ServeHTTP":             "http.(*fileHandler).ServeHTTP",
		"github.com/labstack/echo/v4.(*Echo).ServeHTTP": "echo.(*Echo).ServeHTTP",
		"": "",
	} {
		if got := Label(in); got != want {
			t.Errorf("Label(%q) = %q, want %q", in, got, want)
		}
	}
}

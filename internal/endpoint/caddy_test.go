package endpoint

import (
	"slices"
	"testing"
)

// The frames below are real: sampled from Caddy v2.11.9 under load on a cloud machine
// (S16), with "…" for the path of Caddy's modules.
const mods = "github.com/caddyserver/caddy/v2/modules/"

var (
	conn = []string{"runtime.goexit", "net/http.(*Server).Serve.gowrap3", "net/http.(*conn).serve", "net/http.serverHandler.ServeHTTP"}
	// server is Caddy's way in; next is one hop to the next module, subroute one into a
	// `handle` block.
	server = []string{
		"…caddyhttp.(*Server).ServeHTTP", "…caddyhttp.(*Server).serveHTTP", "…caddyhttp.HandlerFunc.ServeHTTP",
		"…caddyhttp.(*App).Provision.(*Server).wrapPrimaryRoute.func2", "…caddyhttp.(*Server).enforcementHandler",
		"…caddyhttp.HandlerFunc.ServeHTTP", "…caddyhttp.RouteList.Compile.wrapRoute.func1.1",
	}
	next     = []string{"…caddyhttp.HandlerFunc.ServeHTTP", "…caddyhttp.(*Route).ProvisionHandlers.wrapMiddleware.func1.1"}
	subroute = []string{"…caddyhttp.(*Subroute).ServeHTTP", "…caddyhttp.HandlerFunc.ServeHTTP", "…caddyhttp.RouteList.Compile.wrapRoute.func1.1"}
	vars     = []string{"…caddyhttp.(*VarsMiddleware).ServeHTTP", "…caddyhttp.VarsMiddleware.ServeHTTP"}
	encode   = []string{"…caddyhttp/encode.(*Encode).ServeHTTP"}
	files    = []string{"…caddyhttp/fileserver.(*FileServer).ServeHTTP", "net/http.ServeContent", "net/http.serveContent"}
)

func caddyStack(parts ...[]string) []string {
	all := slices.Concat(append([][]string{conn, server}, parts...)...)
	for i, f := range all {
		if rest, ok := cutEllipsis(f); ok {
			all[i] = mods + rest
		}
	}
	return all
}

func cutEllipsis(f string) (string, bool) {
	const e = "…"
	if len(f) > len(e) && f[:len(e)] == e {
		return f[len(e):], true
	}
	return f, false
}

func TestCaddy(t *testing.T) {
	const caddyhttp = mods + "caddyhttp"
	tests := []struct {
		name          string
		frames        []string
		handler, show string
	}{
		{"static file, behind encode", caddyStack(next, subroute, next, vars, next, encode, next, subroute, next, files),
			caddyhttp + "/fileserver.(*FileServer).ServeHTTP", "file_server"},
		{"reverse proxy", caddyStack(next, subroute, next, vars, next, encode, next, subroute, next,
			[]string{"…caddyhttp/reverseproxy.(*Handler).ServeHTTP", "…caddyhttp/reverseproxy.(*Handler).proxyLoopIteration", "net/http.(*Transport).RoundTrip"}),
			caddyhttp + "/reverseproxy.(*Handler).ServeHTTP", "reverse_proxy"},
		{"respond, behind header: a value method has two frames", caddyStack(next, encode, next,
			[]string{"…caddyhttp/headers.(*Handler).ServeHTTP", "…caddyhttp/headers.Handler.ServeHTTP"}, next,
			[]string{"…caddyhttp.(*StaticResponse).ServeHTTP", "…caddyhttp.StaticResponse.ServeHTTP", "fmt.(*pp).doPrint"}),
			caddyhttp + ".StaticResponse.ServeHTTP", "static_response"},
		{"respond, when the sample missed the wrapper frame", caddyStack(next, []string{"…caddyhttp.StaticResponse.ServeHTTP"}),
			caddyhttp + ".StaticResponse.ServeHTTP", "static_response"},
		{"templates runs its template after the file server returned", caddyStack(next, encode, next,
			[]string{"…caddyhttp/templates.(*Templates).ServeHTTP", "text/template.(*Template).Execute"}),
			caddyhttp + "/templates.(*Templates).ServeHTTP", "templates"},
		{"the file server below templates", caddyStack(next, []string{"…caddyhttp/templates.(*Templates).ServeHTTP"}, next, files),
			caddyhttp + "/fileserver.(*FileServer).ServeHTTP", "file_server"},
		{"encode flushes what is left itself", caddyStack(next, encode, []string{"…caddyhttp/encode.(*responseWriter).Close", "compress/flate.(*compressor).close"}),
			caddyhttp + "/encode.(*Encode).ServeHTTP", "encode"},
		{"matching the next route is not encode's work", caddyStack(next, encode,
			[]string{"…caddyhttp.HandlerFunc.ServeHTTP", "…caddyhttp.RouteList.Compile.wrapRoute.func1.1", "…caddyhttp.MatcherSets.AnyMatchWithError", "…caddyhttp.MatchPath.MatchWithError"}),
			caddyhttp + ".(*Server).ServeHTTP", "caddy (routing, access log)"},
		{"access log", slices.Concat(conn, []string{caddyhttp + ".(*Server).ServeHTTP", caddyhttp + ".(*Server).logRequest", "go.uber.org/zap.(*Logger).Check"}),
			caddyhttp + ".(*Server).ServeHTTP", "caddy (routing, access log)"},
		{"HTTP/3 comes in without net/http", append([]string{"runtime.goexit", "github.com/quic-go/quic-go/http3.(*Server).handleRequest"}, caddyStack(next, files)[len(conn):]...),
			caddyhttp + "/fileserver.(*FileServer).ServeHTTP", "file_server"},
		{"a page that includes another request counts for the inner one", caddyStack(next, []string{"…caddyhttp/templates.(*Templates).ServeHTTP"}, server, next, files),
			caddyhttp + "/fileserver.(*FileServer).ServeHTTP", "file_server"},
		{"a plugin with its own router is still one module", caddyStack(next,
			[]string{"example.com/hub/caddy.(*Hub).ServeHTTP", "github.com/gorilla/mux.(*Router).ServeHTTP", "net/http.HandlerFunc.ServeHTTP", "example.com/hub.subscribe"}),
			"example.com/hub/caddy.(*Hub).ServeHTTP", "caddy.(*Hub).ServeHTTP"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := Default.Handler(tc.frames)
			if !ok || got != tc.handler {
				t.Errorf("Handler = %q, %v; want %q", got, ok, tc.handler)
			}
			if l := Label(got); l != tc.show {
				t.Errorf("Label = %q, want %q", l, tc.show)
			}
		})
	}
}

func TestCaddyLeavesOthersAlone(t *testing.T) {
	for name, frames := range map[string][]string{
		"no frames":              nil,
		"another Go server":      stack("net/http.HandlerFunc.ServeHTTP", "main.handleLogin"),
		"Caddy's background":     {"runtime.goexit", mods + "caddyhttp/reverseproxy.(*Handler).activeHealthChecker"},
		"Caddy's admin API":      stack("github.com/caddyserver/caddy/v2.adminHandler.ServeHTTP"),
		"garbage collection":     {"runtime.gcBgMarkWorker", "runtime.gcDrain"},
		"a type called ServeMux": {"main.ServeHTTP", ".ServeHTTP"},
	} {
		if h, ok := (Caddy{}).Handler(frames); ok || h != "" {
			t.Errorf("%s: %q, %v", name, h, ok)
		}
	}
}

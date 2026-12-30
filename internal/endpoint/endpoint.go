// Package endpoint finds the request handler in a sampled stack, so energy can be
// summed per endpoint without tagging threads, changing the app or relaunching it
// (S12). It works on folded stacks (frame names, root first), the form attrib and
// the API keep, so it never needs the sampler.
//
// A Finder is the extension point: GoHTTP knows Go's net/http servers, Caddy knows
// Caddy's modules. Another framework (gRPC, a C server) is another Finder, added to
// Default.
package endpoint

import (
	"regexp"
	"strings"

	"github.com/AkileshD/Eco-BPF-real-/internal/owner"
)

// Finder picks the handler of one stack. frames run root first, leaf last (as in
// attrib.Report.Stacks and /api/v1/flame). ok is false when the stack is not inside
// a request handler (background work, GC, other programs).
type Finder interface {
	Handler(frames []string) (handler string, ok bool)
}

// Finders asks each Finder in turn; the first one that knows the stack answers.
type Finders []Finder

// Handler implements Finder.
func (fs Finders) Handler(frames []string) (string, bool) {
	for _, f := range fs {
		if h, ok := f.Handler(frames); ok {
			return h, true
		}
	}
	return "", false
}

// Default is what the agent uses. Caddy comes before GoHTTP because Caddy is itself a
// Go net/http server: GoHTTP would answer for it too, with one row for all requests.
var Default Finder = Finders{Caddy{}, GoHTTP{}}

// GoHTTP finds handlers of Go net/http servers.
//
// The dispatch point is the deepest net/http frame named "...ServeHTTP" (the mux or
// HandlerFunc that called the handler). Below it, the handler is the first frame that
// is neither in the standard library nor a closure: middleware wrappers such as
// requireLogin.func1 are skipped, and method-value wrappers ("search-fm") are folded
// into their method. If only closures follow, the first closure is the handler (an
// inline func handler). If only the standard library follows (http.FileServer), the
// dispatch frame itself is. Pseudo-frames ("[kernel]", "[unknown] ...") end the search.
type GoHTTP struct{}

// closure matches Go's names for closures and go-statement wrappers:
// pkg.fn.func1, pkg.(*T).m.func2.1, pkg.fn.gowrap1.
var closure = regexp.MustCompile(`\.(func|gowrap)\d+(\.\d+)*$`)

// standardHandler matches the packages of the standard library with handlers of their own, such
// as net/http/pprof and the proxy in net/http/httputil. Since Go 1.27 the HTTP/2 part of
// net/http is in net/http/internal/http2.
var standardHandler = regexp.MustCompile(`^(expvar\.|net/http/[^i])`)

// Handler implements Finder.
func (GoHTTP) Handler(frames []string) (string, bool) {
	anchor := -1
	for i, f := range frames {
		if strings.HasPrefix(f, "net/http.") && strings.HasSuffix(f, ".ServeHTTP") {
			anchor = i
		}
	}
	if anchor < 0 {
		return "", false
	}
	firstClosure := ""
	for _, f := range frames[anchor+1:] {
		if strings.HasPrefix(f, "[") {
			break
		}
		f = strings.TrimSuffix(f, "-fm")
		if owner.Standard(f) && !standardHandler.MatchString(f) {
			continue
		}
		if closure.MatchString(f) {
			if firstClosure == "" {
				firstClosure = f
			}
			continue
		}
		return f, true
	}
	if firstClosure != "" {
		return firstClosure, true
	}
	return frames[anchor], true
}

// Serving reports whether a function is net/http's loop over new connections or over the
// requests of one. What runs in there outside a handler, such as picking a certificate,
// is still part of answering somebody.
func Serving(function string) bool {
	return function == "net/http.(*Server).Serve" || function == "net/http.(*conn).serve"
}

// Method is the key two names of one method share. Go makes a wrapper p.(*T).M for every
// method p.T.M, and a sample can end in the wrapper, so both names turn up.
func Method(handler string) string {
	return pointerReceiver.Replace(handler)
}

var pointerReceiver = strings.NewReplacer("(*", "", ")", "")

// Label is the short endpoint name shown in tables: the handler function without its
// package path ("web.(*Server).search" for ".../demo/app/web.(*Server).search"), or
// Caddy's own name for one of its modules ("file_server").
func Label(handler string) string {
	if name := caddyName(handler); name != "" {
		return name
	}
	if i := strings.LastIndexByte(handler, '/'); i >= 0 {
		return handler[i+1:]
	}
	return handler
}

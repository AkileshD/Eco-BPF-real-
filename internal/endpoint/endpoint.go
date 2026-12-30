// Package endpoint finds the request handler in a sampled stack, so energy can be
// summed per endpoint without tagging threads, changing the app or relaunching it
// (S12). It works on folded stacks (frame names, root first), the form attrib and
// the API keep, so it never needs the sampler.
//
// A Finder is the extension point: GoHTTP knows Go's net/http servers, GRPC those of gRPC,
// and Caddy knows Caddy's modules. Another framework (a C server) is another Finder, added
// to Default.
package endpoint

import (
	"cmp"
	"regexp"
	"slices"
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
// Go net/http server: GoHTTP would answer for it too, with one row for all requests. gRPC
// can run behind one as well.
var Default Finder = Finders{Caddy{}, GRPC{}, GoHTTP{}}

// GoHTTP finds handlers of Go net/http servers, and of the well-known web frameworks.
//
// The dispatch point is the deepest frame that calls handlers: net/http's "...ServeHTTP"
// (the mux or HandlerFunc), or a framework's own way (gin.(*Context).Next). Below it, the
// handler is the first frame that is neither in the standard library or a framework nor a
// closure: middleware wrappers such as requireLogin.func1 are skipped, and method-value
// wrappers ("search-fm") are folded into their method. If only closures follow, the first
// closure is the handler (an inline func handler). If only the standard library follows
// (http.FileServer), the dispatch frame itself is. A framework at work for itself is one
// row. Pseudo-frames ("[kernel]", "[unknown] ...") end the search.
type GoHTTP struct{}

// closure matches Go's names for closures and go-statement wrappers:
// pkg.fn.func1, pkg.(*T).m.func2.1, pkg.fn.gowrap1.
var closure = regexp.MustCompile(`\.(func|gowrap)\d+(\.\d+)*$`)

// standardHandler matches the packages of the standard library with handlers of their own, such
// as net/http/pprof and the proxy in net/http/httputil. Since Go 1.27 the HTTP/2 part of
// net/http is in net/http/internal/http2.
var standardHandler = regexp.MustCompile(`^(expvar\.|net/http/[^i])`)

// callsHandlers knows the functions of net/http and of the web frameworks that call handlers.
func callsHandlers(function string) bool {
	switch function[strings.LastIndexByte(function, '.')+1:] {
	case "ServeHTTP":
		return strings.HasPrefix(function, "net/http.") || owner.Framework(function)
	case "handleHTTPRequest", "Next", "next", "routeHTTP", "serveConn": // Gin, Fiber, chi, fasthttp
		return owner.Framework(function)
	case "func1":
		return strings.HasSuffix(function, ".(*Echo).add.func1")
	}
	return false
}

// Handler implements Finder.
func (GoHTTP) Handler(frames []string) (string, bool) {
	anchor := -1
	for i, f := range frames {
		if callsHandlers(f) {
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
		if owner.Framework(f) {
			continue
		}
		return f, true
	}
	switch at := frames[anchor]; {
	case firstClosure != "":
		return firstClosure, true
	case strings.HasPrefix(at, fasthttp): // it reads the next request, or sends an answer
		return "", false
	case owner.Framework(at):
		pkg, _, _ := strings.Cut(at, "(")
		return frames[slices.IndexFunc(frames, func(f string) bool { return strings.HasPrefix(f, pkg) && callsHandlers(f) })], true
	default:
		return at, true
	}
}

const fasthttp = "github.com/valyala/fasthttp."

// Serving reports whether a function is a server's loop over new connections or over the
// requests of one. What runs in there outside a handler, such as picking a certificate,
// is still part of answering somebody.
func Serving(function string) bool {
	switch function {
	case "net/http.(*Server).Serve", "net/http.(*conn).serve", fasthttp + "(*Server).Serve", fasthttp + "(*Server).serveConn", fasthttp + "(*workerPool).workerFunc":
		return true
	}
	return grpcServing.MatchString(function)
}

// Method is the key two names of one method share. Go makes a wrapper p.(*T).M for every
// method p.T.M, and a sample can end in the wrapper, so both names turn up.
func Method(handler string) string {
	return pointerReceiver.Replace(handler)
}

var pointerReceiver = strings.NewReplacer("(*", "", ")", "")

// Label is the short endpoint name shown in tables: the handler function without its
// import path ("web.(*Server).search" for ".../demo/app/web.(*Server).search"), Caddy's
// own name for one of its modules ("file_server"), or a gRPC method ("Catalog/Search").
func Label(handler string) string {
	if name := cmp.Or(caddyName(handler), grpcName(handler)); name != "" {
		return name
	}
	return owner.Short(handler)
}

// Package endpoint finds the request handler in a sampled stack, so energy can be
// summed per endpoint without tagging threads, changing the app or relaunching it
// (S12). It works on folded stacks (frame names, root first), the form attrib and
// the API keep, so it never needs the sampler.
//
// A Finder is the extension point: GoHTTP knows Go's net/http servers. Another
// framework (gRPC, a C server) is another Finder, not a change here.
package endpoint

import (
	"regexp"
	"strings"
)

// Finder picks the handler of one stack. frames run root first, leaf last (as in
// attrib.Report.Stacks and /api/v1/flame). ok is false when the stack is not inside
// a request handler (background work, GC, other programs).
type Finder interface {
	Handler(frames []string) (handler string, ok bool)
}

// GoHTTP finds handlers of Go net/http servers.
//
// The dispatch point is the deepest net/http frame named "...ServeHTTP" (the mux or
// HandlerFunc that called the handler). Below it, the handler is the first frame that
// is neither in net/http nor a closure: middleware wrappers such as
// requireLogin.func1 are skipped, and method-value wrappers ("search-fm") are folded
// into their method. If only closures follow, the first closure is the handler (an
// inline func handler). If only net/http follows (http.FileServer), the dispatch
// frame itself is. Pseudo-frames ("[kernel]", "[unknown] ...") end the search.
type GoHTTP struct{}

// closure matches Go's names for closures and go-statement wrappers:
// pkg.fn.func1, pkg.(*T).m.func2.1, pkg.fn.gowrap1.
var closure = regexp.MustCompile(`\.(func|gowrap)\d+(\.\d+)*$`)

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
		if strings.HasPrefix(f, "net/http.") {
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

// Label is the short endpoint name shown in tables: the handler function without its
// package path ("web.(*Server).search" for ".../demo/app/web.(*Server).search").
func Label(handler string) string {
	if i := strings.LastIndexByte(handler, '/'); i >= 0 {
		return handler[i+1:]
	}
	return handler
}

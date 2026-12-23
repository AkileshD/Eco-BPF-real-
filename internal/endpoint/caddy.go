package endpoint

import (
	"path"
	"strings"
)

// Caddy finds the Caddy module that serves a request (S16), such as file_server or
// reverse_proxy.
//
// Caddy runs a request through a chain of modules (encode, templates, file_server, ...).
// Each module is a ServeHTTP method, and each one hands the request on through Caddy's
// own router frames (caddyhttp.HandlerFunc, Subroute). So the module at work is the
// first ServeHTTP below the last router frame. If there is none, Caddy itself is at work
// (matching routes, writing the access log), and its server frame is the answer.
//
// GoHTTP would stop at that server frame for every request. Caddy's sites and routes are
// data, not functions, so a stack can't tell two sites with the same module apart.
type Caddy struct{}

const (
	caddyModules = "github.com/caddyserver/caddy/v2/modules/"
	caddyHTTP    = caddyModules + "caddyhttp"
	caddyServer  = caddyHTTP + ".(*Server).ServeHTTP" // every request comes in here
)

// caddyRouter holds the caddyhttp types whose ServeHTTP only passes a request on.
var caddyRouter = map[string]bool{
	"HandlerFunc": true, "Subroute": true,
	"metricsInstrumentedRoute": true, "metricsInstrumentedHandler": true, // Handler: older versions
}

// Handler implements Finder.
func (Caddy) Handler(frames []string) (string, bool) {
	inCaddy, module, modType := false, "", ""
	for _, f := range frames {
		if strings.HasPrefix(f, caddyHTTP+".(*Server).") {
			inCaddy, module, modType = true, "", ""
			continue
		}
		pkg, typ, ok := servedBy(f)
		switch {
		case !inCaddy || !ok || pkg == "net/http":
		case pkg == caddyHTTP && caddyRouter[typ]:
			module, modType = "", "" // the module above handed the request on
		case module == "" || modType == pkg+"."+typ:
			// The same type twice is a method and the wrapper Go made for it; the
			// deeper frame is the method.
			module, modType = f, pkg+"."+typ
		}
	}
	switch {
	case !inCaddy:
		return "", false
	case module == "":
		return caddyServer, true
	}
	return module, true
}

// servedBy splits the name of a ServeHTTP method into its package and type:
// "a/b.(*T).ServeHTTP" gives "a/b" and "T". ok is false for every other function.
func servedBy(f string) (pkg, typ string, ok bool) {
	f, ok = strings.CutSuffix(f, ".ServeHTTP")
	if !ok {
		return "", "", false
	}
	dir := strings.LastIndexByte(f, '/') + 1
	name, typ, ok := strings.Cut(f[dir:], ".")
	return f[:dir] + name, strings.Trim(typ, "(*)"), ok
}

// caddyName returns the name Caddy itself uses for one of its standard modules
// (`caddy list-modules` prints it after "http.handlers."), a plain name for Caddy's own
// server frame, or "" for any other function.
func caddyName(handler string) string {
	pkg, typ, ok := servedBy(handler)
	if !ok || !strings.HasPrefix(pkg, caddyModules) {
		return ""
	}
	return caddyNames[path.Base(pkg)+"."+typ]
}

// caddyNames maps Caddy's handler types to its module names (Caddy v2.11.9).
var caddyNames = map[string]string{
	"acmeserver.Handler":                      "acme_server",
	"caddyauth.Authentication":                "authentication",
	"caddyhttp.Invoke":                        "invoke",
	"caddyhttp.Server":                        "caddy (routing, access log)",
	"caddyhttp.StaticError":                   "error",
	"caddyhttp.StaticResponse":                "static_response",
	"caddyhttp.VarsMiddleware":                "vars",
	"encode.Encode":                           "encode",
	"fileserver.FileServer":                   "file_server",
	"headers.Handler":                         "headers",
	"intercept.Intercept":                     "intercept",
	"logging.LogAppend":                       "log_append",
	"map.Handler":                             "map",
	"metrics.Metrics":                         "metrics",
	"push.Handler":                            "push",
	"requestbody.RequestBody":                 "request_body",
	"reverseproxy.CopyResponseHandler":        "copy_response",
	"reverseproxy.CopyResponseHeadersHandler": "copy_response_headers",
	"reverseproxy.Handler":                    "reverse_proxy",
	"rewrite.Rewrite":                         "rewrite",
	"templates.Templates":                     "templates",
	"timeouts.Timeouts":                       "timeouts",
	"tracing.Tracing":                         "tracing",
}

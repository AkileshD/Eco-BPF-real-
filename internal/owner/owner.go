// Package owner finds the program's own function a stack belongs to: the one that did
// the work, or asked a library to do it. "runtime.mallocgc" at the end of a stack says
// little; "search.rankNaive", which asked for the memory, says where to look (S20).
//
// It goes by function names only, so it works on every answer of /api/v1.
package owner

import (
	"regexp"
	"strings"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
)

// Program knows which functions of one program are its own code.
type Program struct {
	golang bool
	home   string // where a Go program's own packages live, e.g. github.com/caddyserver/caddy
}

// Learn works that out from the program's stacks. A Go program's own packages share the
// path of its repository. That is the first path on most stacks, because modules it only
// uses (a database driver) are called from its own code, further down. The Go standard
// library and frameworks do not count. Outside Go, names carry no path, so every function
// is its own, except for the standard libraries of Rust and C++.
func Learn(stacks []api.Stack) Program {
	var p Program
	energy := map[string]float64{}
	for _, s := range stacks {
		for _, f := range s.Frames {
			if strings.HasPrefix(f, "runtime.") {
				p.golang = true
			}
			if repo := repository(goPackage(f)); repo != "" && !frameworks[repo] {
				energy[repo] += s.EnergyJ
				break
			}
		}
	}
	for repo, j := range energy {
		if j > energy[p.home] || j == energy[p.home] && repo < p.home {
			p.home = repo
		}
	}
	return p
}

// LearnAll learns every program in the stacks, by its command name: process ids change
// from run to run.
func LearnAll(stacks []api.Stack) map[string]Program {
	byComm := map[string][]api.Stack{}
	for _, s := range stacks {
		byComm[s.Comm] = append(byComm[s.Comm], s)
	}
	out := map[string]Program{}
	for comm, s := range byComm {
		out[comm] = Learn(s)
	}
	return out
}

// Standard reports whether a Go function is in the standard library. Some of the runtime's
// functions in assembly have no package in their names.
func Standard(function string) bool {
	first, _, _ := strings.Cut(goPackage(function), "/")
	return first == "" || standard[first]
}

// frameworks are the modules that call a program's code. Other modules are called by it. So
// the frameworks come first on the stacks of a program that uses one, and still are not its
// own code.
var frameworks = map[string]bool{
	"google.golang.org/grpc": true, "connectrpc.com/connect": true, // remote calls
	"github.com/gin-gonic/gin": true, "github.com/labstack/echo": true, "github.com/go-chi/chi": true, // web
	"github.com/gorilla/mux": true, "github.com/julienschmidt/httprouter": true, "github.com/gofiber/fiber": true, "github.com/valyala/fasthttp": true,
	"github.com/spf13/cobra": true, "github.com/urfave/cli": true, // the command line
}

// Framework reports whether a function is in one of them.
func Framework(function string) bool { return frameworks[repository(goPackage(function))] }

// Own reports whether a function is the program's own code, not a library's.
func (p Program) Own(function string) bool {
	if strings.HasPrefix(function, "[") { // [kernel], [unknown]
		return false
	}
	if !p.golang {
		return !nativeLibrary(function)
	}
	pkg := goPackage(function)
	return pkg == "main" || p.home != "" && repository(pkg) == p.home
}

// nativeLibrary reports whether a function is in the standard library of C++ or Rust, which is
// often built into the program. A method of a Rust trait names a type and the trait, and it is the
// library's if both are: "<&_ as core::fmt::Debug>::fmt", but not "<u64 as shop::Taxed>::tax".
// "memcmp@plt" is only the way into another library.
func nativeLibrary(function string) bool {
	if strings.HasSuffix(function, "@plt") {
		return true
	}
	if !strings.HasPrefix(function, "<") {
		return standardNative.MatchString(function)
	}
	for _, crate := range rustCrate.FindAllString(function, -1) {
		if !rustLibrary[strings.Trim(crate, "<&*[( :")] {
			return false
		}
	}
	return true
}

// Of returns the function a stack (root first) belongs to, and the program's own
// function that called it ("" if there is none). A stack without own code belongs to the
// function its goroutine or thread started with, such as Go's garbage collector.
func (p Program) Of(frames []string) (function, caller string, own bool) {
	for i := len(frames) - 1; i >= 0; i-- {
		f := WrittenIn(frames[i])
		switch {
		case !p.Own(f) || f == function:
		case function == "":
			function = f
		default:
			return function, f, true
		}
	}
	if function != "" {
		return function, "", true
	}
	for _, f := range frames {
		if f != "runtime.goexit" && !strings.Contains(f, ".gowrap") { // Go's own start of a goroutine
			return WrittenIn(f), "", false
		}
	}
	return "[unknown]", "", false
}

// Background returns the program's own function that a goroutine runs, and the one that
// handed it the work ("" if the names don't show it). A stack does not say who started a
// goroutine, but Go does name code by where it is written: "auth.checkEveryCore.func1",
// running while auth.checkEveryCore is not, was handed over by auth.checkEveryCore.
func (p Program) Background(frames []string) (function, startedBy string, own bool) {
	function, startedBy = p.handed(frames)
	if function == "" { // the nameless function does the work itself
		function, startedBy = startedBy, ""
	}
	return function, startedBy, function != ""
}

// Starter returns the program's own function that handed a goroutine its work, "" if the names
// don't show it. It can be the one that does the work, in a part without a name.
func (p Program) Starter(frames []string) string {
	_, startedBy := p.handed(frames)
	return startedBy
}

func (p Program) handed(frames []string) (function, startedBy string) {
	seen := map[string]bool{}
	for _, f := range frames {
		if !p.Own(f) {
			continue
		}
		in := WrittenIn(f)
		switch {
		case seen[in]: // the same function again, or a nameless part of it
		case in != f: // a pool of workers hands work over too, so the last one counts
			function, startedBy = "", in
		case function == "":
			function = f
		}
		seen[in] = true
	}
	return function, startedBy
}

// Kinds of work that is not the program's own.
const (
	Collector = "Go's garbage collector"
	Runtime   = "Go's scheduler and the rest of its runtime"
	HTTP      = "HTTP handling"
	Kernel    = "the kernel"
	Library   = "other libraries"
	Unnamed   = "code without names"
)

// Kind says what work that is not the program's own is for, by the function it started
// with (the one Of returns).
func Kind(function string) string {
	switch {
	case function == "[kernel]", function == "[vdso]": // the kernel's clock code in every program
		return Kernel
	case strings.HasPrefix(function, "["):
		return Unnamed
	case collector.MatchString(function):
		return Collector
	case strings.HasPrefix(function, "runtime."):
		return Runtime
	case httpServer.MatchString(function):
		return HTTP
	}
	return Library
}

// WrittenIn is the function that a function without a name is written in: Go's
// "search.Tokenize.func1" is part of search.Tokenize, C++'s "main::{lambda#1}::operator()" of main,
// and Rust's "shop::sum::{closure#0}" of shop::sum. One that belongs to a variable of a Go package
// ("web.init.func2") keeps its name.
func WrittenIn(function string) string {
	if in, _, cut := strings.Cut(function, "::{"); cut {
		for strings.HasPrefix(in, "<") && strings.Count(in, "<") > strings.Count(in, ">") { // "<shop::sum::{closure#0} as core::ops::FnOnce>::call_once" runs it
			in = strings.TrimPrefix(strings.TrimLeft(in[1:], "&"), "mut ")
		}
		if in != "" {
			return in
		}
	}
	for endsLikeNameless(function) {
		cut := nameless.FindStringIndex(function)
		if cut == nil || cut[0] == 0 || strings.HasSuffix(function[:cut[0]], ".init") {
			break
		}
		function = notInlined(function[:cut[0]])
	}
	return function
}

// endsLikeNameless is a quick look before the slow one, which every frame of every stack would
// need: Go's names for functions without a name end in a digit or in "-fm".
func endsLikeNameless(function string) bool {
	return function != "" && '0' <= function[len(function)-1] && function[len(function)-1] <= '9' || strings.HasSuffix(function, "-fm")
}

// notInlined leaves out the function that Go has built another one into: the nameless parts of
// that other one are called "web.(*Server).Handler.(*Server).requireLogin.func3". If the two
// belong to different types, the name does not say in which package the second one is.
func notInlined(function string) string {
	last := strings.LastIndex(function, ".(")
	receiver, _, closed := strings.Cut(function[last+1:], ")")
	if last < 0 || !closed {
		return function
	}
	return function[:strings.Index(function, "."+receiver+")")] + function[last:]
}

// Short is a function's name without its import path: "web.(*Server).search". A version at
// the end of the path is not the package's name: "github.com/jackc/pgx/v5.Connect" is
// "pgx.Connect", as it is written in code. Names from C++ and Rust have no path, but a division
// is called "shop::Price::operator/" there.
func Short(function string) string {
	if strings.Contains(function, "::") || strings.HasSuffix(function, "operator/") {
		return function
	}
	path := function[:pathEnd(function)]
	if v := pathVersion.FindStringIndex(path); v != nil {
		path, function = path[:v[0]], path[:v[0]]+function[v[1]-1:]
	}
	return function[strings.LastIndexByte(path, '/')+1:]
}

// pathEnd is where a type starts in a Go name. Type names can hold paths of their own:
// "slices.SortFunc[go.shape.[]github.com/a/b.T]".
func pathEnd(function string) int {
	if i := strings.IndexAny(function, "(["); i >= 0 {
		return i
	}
	return len(function)
}

// goPackage is the import path in a Go function's name, or "" if there is none: some of
// the runtime's assembly functions have bare names, like C functions.
func goPackage(function string) string {
	name := function[:pathEnd(function)]
	slash := strings.LastIndexByte(name, '/') + 1
	if dot := strings.IndexByte(name[slash:], '.'); dot >= 0 {
		return name[:slash+dot]
	}
	return ""
}

// repository is the part of an import path that names the project: github.com/user/repo,
// gopkg.in/yaml, or the first word of a module without a host. It is "" for package main
// and for Go's own packages.
func repository(pkg string) string {
	parts := strings.Split(pkg, "/")
	if pkg == "" || pkg == "main" || standard[parts[0]] || strings.HasPrefix(pkg, "golang.org/x/") {
		return ""
	}
	n := 1
	if strings.Contains(parts[0], ".") {
		n = 2
	}
	if codeHost.MatchString(parts[0]) {
		n = 3
	}
	return strings.Join(parts[:min(n, len(parts))], "/")
}

var (
	nameless    = regexp.MustCompile(`(\.(func|gowrap|deferwrap)\d+(\.\d+)*|-range\d+|-fm)$`) // how Go calls them
	collector   = regexp.MustCompile(`^runtime\.(gc|bgsweep|bgscavenge|forcegc|runfin|runFin|runCleanups)`)
	httpServer  = regexp.MustCompile(`^(net/http\.|net/http/internal/|golang\.org/x/net/http2\.)`) // HTTP/2 has moved around
	codeHost    = regexp.MustCompile(`^(github|gitlab|bitbucket)\.`)
	pathVersion = regexp.MustCompile(`(/|%2e)v\d+\.`) // Go writes a dot in a path as %2e: gopkg.in/yaml%2ev3

	// The standard libraries of Rust and C++. Rust's HashMap is made of hashbrown.
	standardNative = regexp.MustCompile(`^(std|core|alloc|hashbrown|compiler_builtins|__gnu_cxx|__cxxabiv1)::|^__rust_|^operator (new|delete)`)
	rustCrate      = regexp.MustCompile(`(^|[<&*\[( ])\w+::`) // where a path begins
	rustLibrary    = map[string]bool{"std": true, "core": true, "alloc": true, "hashbrown": true}
)

// standard holds the first word of every package in Go's standard library (Go 1.27).
var standard = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`archive arena bufio builtin bytes cmp compress container
		context crypto database debug embed encoding errors expvar flag fmt go hash html image
		index internal io iter log maps math mime net os path plugin reflect regexp runtime simd
		slices sort strconv strings structs sync syscall testing text time type unicode unique
		unsafe uuid vendor weak`) {
		standard[w] = true
	}
}

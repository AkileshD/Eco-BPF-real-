package owner

import (
	"testing"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
)

func stack(j float64, frames ...string) api.Stack { return api.Stack{EnergyJ: j, Frames: frames} }

const (
	app    = "github.com/AkileshD/Eco-BPF-real-/demo/app/"
	sqlite = "modernc.org/sqlite/lib."
)

// Frames as sampled on On Campus in the cloud (S16).
var campus = []api.Stack{
	stack(5, "runtime.goexit", "net/http.(*conn).serve", "net/http.HandlerFunc.ServeHTTP", app+"web.(*Server).requireLogin.func1", app+"web.(*Server).search", app+"search.rankNaive", "internal/runtime/maps.(*Iter).Next"),
	stack(3, "runtime.goexit", "net/http.(*conn).serve", app+"web.(*Server).collegeReport", app+"report.buildRowByRow", "database/sql.(*Rows).Next", sqlite+"Xsqlite3_step", sqlite+"_sqlite3VdbeExec"),
	stack(2, "runtime.goexit", "net/http.(*conn).serve", app+"auth.checkPassword", "golang.org/x/crypto/bcrypt.CompareHashAndPassword", "golang.org/x/crypto/blowfish.encryptBlock"),
	stack(4, "runtime.goexit", "runtime.gcBgMarkStartWorkers.gowrap1", "runtime.gcBgMarkWorker", "runtime.gcDrain"),
	stack(6, "runtime.goexit", "database/sql.(*DB).connectionOpener", sqlite+"_sqlite3VdbeExec"),
}

func TestOfGo(t *testing.T) {
	p := Learn(campus)
	for _, tc := range []struct {
		name             string
		frames           []string
		function, caller string
		own              bool
	}{
		{"library work goes to who asked for it", campus[0].Frames, app + "search.rankNaive", app + "web.(*Server).search", true},
		{"so does a database driver's", campus[1].Frames, app + "report.buildRowByRow", app + "web.(*Server).collegeReport", true},
		{"and golang.org/x", campus[2].Frames, app + "auth.checkPassword", "", true},
		{"no own code: the goroutine's first function", campus[3].Frames, "runtime.gcBgMarkWorker", "", false},
		{"recursion is not its own caller", []string{"main.main", "main.walk", "main.walk"}, "main.walk", "main.main", true},
		{"assembly without a package is Go's", []string{"runtime.goexit", app + "web.x", "indexbytebody"}, app + "web.x", "", true},
		{"unnamed code goes to its caller", []string{"main.main", "[unknown] libc.so.6+0x12"}, "main.main", "", true},
		{"scheduler", []string{"runtime.mcall", "runtime.park_m"}, "runtime.mcall", "", false},
		{"a function without a name is part of the one it is written in",
			[]string{app + "web.(*Server).search", app + "search.rankNaive", app + "search.Tokenize", "strings.FieldsFunc", app + "search.Tokenize.func1"},
			app + "search.Tokenize", app + "search.rankNaive", true},
		{"work handed to a background worker", []string{"runtime.goexit", app + "spare.start.func1", app + "auth.checkEveryCore.func1", app + "auth.checkOnCore", "golang.org/x/crypto/blowfish.encryptBlock"},
			app + "auth.checkOnCore", app + "auth.checkEveryCore", true},
		{"nothing", nil, "[unknown]", "", false},
		{"only the wrapper", []string{"runtime.goexit"}, "[unknown]", "", false},
	} {
		if f, c, own := p.Of(tc.frames); f != tc.function || c != tc.caller || own != tc.own {
			t.Errorf("%s: %q called by %q, own %v; want %q, %q, %v", tc.name, f, c, own, tc.function, tc.caller, tc.own)
		}
	}
}

func TestBackground(t *testing.T) {
	p := Learn(campus)
	for _, tc := range []struct {
		name                string
		frames              []string
		function, startedBy string
	}{
		{"a pool of workers", []string{"runtime.goexit", app + "spare.start.func1", app + "auth.checkEveryCore.func1", app + "auth.checkOnCore", "golang.org/x/crypto/bcrypt.x"},
			app + "auth.checkOnCore", app + "auth.checkEveryCore"},
		{"go func() { work() }", []string{"runtime.goexit", app + "search.rankAllCores.func1", app + "search.tokenizePart", app + "search.Tokenize"},
			app + "search.tokenizePart", app + "search.rankAllCores"},
		{"go s.loop()", []string{"runtime.goexit", app + "web.New.gowrap1", app + "web.(*Server).loop", app + "web.(*Server).refresh"},
			app + "web.(*Server).loop", app + "web.New"},
		{"go s.loop(), without Go's wrapper", []string{"runtime.goexit", app + "web.(*Server).loop", app + "web.(*Server).refresh"},
			app + "web.(*Server).loop", ""},
		{"go func() with the work in it", []string{"runtime.goexit", app + "web.New.func1", "time.Sleep"}, app + "web.New", ""},
		{"a sort's own function is not started by anyone", []string{"runtime.goexit", app + "web.New.func1", app + "search.rank", "sort.Slice", app + "search.rank.func2"},
			app + "search.rank", app + "web.New"},
		{"nothing of its own", []string{"runtime.goexit", "runtime.gcBgMarkWorker"}, "", ""},
	} {
		f, by, own := p.Background(tc.frames)
		if f != tc.function || by != tc.startedBy || own != (tc.function != "") {
			t.Errorf("%s: %q started by %q, own %v; want %q, %q", tc.name, f, by, own, tc.function, tc.startedBy)
		}
		// Who does the work in a nameless part of itself started it, too.
		if s := p.Starter(tc.frames); s != tc.startedBy && (tc.startedBy != "" || s != tc.function) {
			t.Errorf("%s: %q is the starter, want %q", tc.name, s, tc.startedBy)
		}
	}
	if s := p.Starter([]string{"runtime.goexit", app + "web.New.func1", "time.Sleep"}); s != app+"web.New" {
		t.Errorf("go func() with the work in it: %q is the starter", s)
	}
	if s := p.Starter([]string{"runtime.goexit", app + "web.(*Server).loop"}); s != "" {
		t.Errorf("go s.loop(): %q is the starter, but the names don't show it", s)
	}
}

func TestKind(t *testing.T) {
	for in, want := range map[string]string{
		"runtime.gcBgMarkWorker": Collector, "runtime.bgsweep": Collector, "runtime.mcall": Runtime, "runtime.mstart": Runtime,
		"net/http.(*conn).serve": HTTP, "golang.org/x/net/http2.(*serverConn).serve": HTTP, "net/http/internal/http2.(*serverConn).serve": HTTP,
		"net/http/httputil.(*ReverseProxy).copyBuffer": Library, "database/sql.(*DB).connectionOpener": Library,
		"[kernel]": Kernel, "[unknown] libc.so.6+0x1": Unnamed, "[unknown]": Unnamed,
	} {
		if got := Kind(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

// Outside Go, a stack belongs to the function that ran, as names don't show libraries.
func TestOfNative(t *testing.T) {
	c := Learn([]api.Stack{stack(1, "main", "aeMain", "processCommand", "dictFind.isra.0")})
	if f, caller, own := c.Of([]string{"main", "aeMain", "dictFind.isra.0"}); f != "dictFind.isra.0" || caller != "aeMain" || !own {
		t.Errorf("C: %q, %q, %v", f, caller, own)
	}
	if f, _, own := c.Of([]string{"[unknown] libc.so.6", "[kernel]"}); f != "[unknown] libc.so.6" || own {
		t.Errorf("C without names: %q, %v", f, own)
	}
	if f, _, _ := c.Of([]string{"app::handle", "<core::iter::Map as Iterator>::next", "alloc::vec::Vec::push"}); f != "app::handle" {
		t.Errorf("Rust: %q", f)
	}
	if f, caller, _ := c.Of([]string{"main", "shop::Basket::sort", "std::__introsort_loop", "operator new"}); f != "shop::Basket::sort" || caller != "main" {
		t.Errorf("C++: %q, %q", f, caller)
	}
	if f, caller, _ := c.Of([]string{"main", "shop::sum", "shop::sum::{closure#0}", "<[_]>::sort_by", "<shop::Price as shop::Taxed>::tax::{closure#1}"}); f != "<shop::Price as shop::Taxed>::tax" || caller != "shop::sum" {
		t.Errorf("Rust's closures: %q, %q", f, caller)
	}
	if f, by, own := c.Background([]string{"std::thread::_State_impl::_M_run", "main::{lambda#1}::operator()", "std::_Rb_tree::find"}); f != "main" || by != "" || !own {
		t.Errorf("a thread that runs a lambda: %q, %q", f, by)
	}
	for f, own := range map[string]bool{
		"<alloc::vec::Vec<T> as core::ops::drop::Drop>::drop": false, "<&_ as core::fmt::Debug>::fmt": false, "<&mut alloc::string::String as core::fmt::Write>::write_str": false,
		"<str>::parse": false, "<[_]>::sort_by": false, "<u64 as core::fmt::Display>::fmt": false, "core::slice::<impl [T]>::iter": false, "__rust_alloc": false, "hashbrown::raw::RawTable::find": false, "<hashbrown::map::HashMap as core::clone::Clone>::clone": false, "std::rt::lang_start::{closure#0}": false,
		"<u64 as shop::Taxed>::tax": true, "<[shop::Price] as shop::Taxed>::tax": true, "<alloc::vec::Vec as shop::Taxed>::tax": true, "<dyn core::fmt::Debug + shop::Any as core::fmt::Debug>::fmt": true,
		"memcmp@plt": false, "shop::Basket::sum@plt": false, "<shop::Price as shop::Taxed>::tax@plt": false,
		"shop::Basket::sum": true, "standard::run": true, "(anonymous namespace)::check": true, "std": true,
	} {
		if c.Own(f) != own {
			t.Errorf("%s: own %v", f, !own)
		}
	}
}

// A framework's functions come first on the stacks of a server that uses it.
func TestLearnBelowFramework(t *testing.T) {
	const shop, gin, grpc = "github.com/acme/shop/", "github.com/gin-gonic/gin.", "google.golang.org/grpc."
	for name, stacks := range map[string][]api.Stack{
		"Gin": {
			stack(5, "runtime.goexit", "net/http.(*conn).serve", gin+"(*Engine).ServeHTTP", gin+"(*Context).Next", shop+"cart.Show", "github.com/jackc/pgx/v5.(*Conn).Query"),
			stack(9, "runtime.goexit", "net/http.(*conn).serve", gin+"(*Engine).ServeHTTP", gin+"(*node).getValue"),
		},
		"gRPC": {
			stack(5, "runtime.goexit", grpc+"(*Server).handleStream", shop+"pb._Cart_Show_Handler", shop+"cart.Show"),
			stack(9, "runtime.goexit", "google.golang.org/grpc/internal/transport.(*loopyWriter).run"),
		},
		"a command": {stack(1, "runtime.main", "main.main", "github.com/spf13/cobra.(*Command).Execute", shop+"cmd.init.func1", shop+"cart.Show")},
	} {
		p := Learn(stacks)
		if !p.Own(shop + "cart.Show") {
			t.Errorf("%s: the program's own code is in %q", name, p.home)
		}
		for _, s := range stacks {
			for _, f := range s.Frames {
				if Framework(f) && p.Own(f) {
					t.Errorf("%s: %s is not the program's own", name, f)
				}
			}
		}
	}
}

// A module without a host in its name ("module shop") is told from the standard library.
func TestLearnPlainModule(t *testing.T) {
	p := Learn([]api.Stack{stack(1, "runtime.goexit", "net/http.(*conn).serve", "shop/cart.Total", "github.com/shopspring/decimal.Add")})
	if !p.Own("shop/cart.Total") || !p.Own("shop.Run") || p.Own("github.com/shopspring/decimal.Add") || p.Own("strings.Map") {
		t.Errorf("%+v", p)
	}
	if none := Learn(nil); none.Own("[kernel]") || !none.Own("anything") {
		t.Errorf("no stacks: %+v", none)
	}
}

func TestStandard(t *testing.T) {
	for in, want := range map[string]bool{
		"time.Since": true, "net/url.(*URL).EscapedPath": true, "vendor/golang.org/x/net/http/httpguts.x": true, "memeqbody": true, "runtime.mallocgc": true,
		"slices.SortFunc[go.shape.[]github.com/a/b.T]": true, "main.main": false, "shop/cart.Total": false, app + "web.x": false, "golang.org/x/net/webdav.(*Handler).ServeHTTP": false,
	} {
		if got := Standard(in); got != want {
			t.Errorf("%s: %v", in, got)
		}
	}
}

func TestWrittenIn(t *testing.T) {
	for in, want := range map[string]string{
		"search.Tokenize.func1": "search.Tokenize", "a.F.func2.3": "a.F", "a.F.func2.gowrap1": "a.F", "a.(*T).M-fm": "a.(*T).M",
		"a.F.deferwrap1": "a.F", "a.F-range1": "a.F", "web.init.func2": "web.init.func2", "main.func1x": "main.func1x", "[kernel]": "[kernel]",
		// Go has built one function into another.
		"a/web.(*Server).Handler.(*Server).requireLogin.func3":          "a/web.(*Server).requireLogin",
		"a/web.(*Server).Handler.(*Server).gated.(*Server).check.func1": "a/web.(*Server).check",
		"a.(*T).M.func1":                         "a.(*T).M",
		"a.(*T).M.(*U).N.func1":                  "a.(*T).M.(*U).N", // U can be in another package
		"a.F.(*T).M.func1":                       "a.F.(*T).M",
		"a.(*L[go.shape.int]).Do.func1":          "a.(*L[go.shape.int]).Do",
		"a.(*L[go.shape.int]).Do.(*L[...]).x.f1": "a.(*L[go.shape.int]).Do.(*L[...]).x.f1",
		// C++ and Rust
		"main::{lambda#1}::operator().isra.0": "main", "std::rt::lang_start::{{closure}}": "std::rt::lang_start", "shop::a::{closure#1}::{closure#0}": "shop::a",
		"<shop::P as shop::T>::tax::{closure#0}":                                   "<shop::P as shop::T>::tax",
		"<shop::a::{closure#0} as core::ops::FnOnce>::call_once":                   "shop::a",
		"<<shop::P as shop::T>::tax::{closure#0} as core::ops::FnOnce>::call_once": "<shop::P as shop::T>::tax", "<{x": "<{x", "<::{x": "<::{x", "<&mut ::{x": "<&mut ::{x",
		"<&mut shop::a::{closure#0} as core::ops::FnMut>::call_mut": "shop::a",
		"<shop::P as shop::T>::tax":                                 "<shop::P as shop::T>::tax", "::{x": "::{x", "shop::Basket::sum": "shop::Basket::sum", "(anonymous namespace)::check": "(anonymous namespace)::check",
	} {
		if got := WrittenIn(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

func TestShort(t *testing.T) {
	for in, want := range map[string]string{
		app + "web.(*Server).search":                        "web.(*Server).search",
		"slices.SortFunc[go.shape.[]github.com/a/b.T]":      "slices.SortFunc[go.shape.[]github.com/a/b.T]",
		"gopkg.in/natefinch/lumberjack%2ev2.(*Logger).mill": "lumberjack.(*Logger).mill",
		"github.com/jackc/pgx/v5.(*Conn).Query":             "pgx.(*Conn).Query",
		"github.com/caddyserver/caddy/v2.Run":               "caddy.Run",
		"github.com/go-chi/chi/v5/middleware.RequestID":     "middleware.RequestID",
		"shop/v1/v2api.Get":                                 "v2api.Get",
		"main.hot":                                          "main.hot", "dictFind": "dictFind", "[kernel]": "[kernel]",
		"[unknown] libc.so.6+0x12": "[unknown] libc.so.6+0x12",
		"shop::Price::operator/":   "shop::Price::operator/", "operator/": "operator/", "acme/operator/api.Get": "api.Get",
	} {
		if got := Short(in); got != want {
			t.Errorf("Short(%q) = %q, want %q", in, got, want)
		}
	}
}

// The names come from files that anybody can write. No name may stop the agent.
func FuzzNames(f *testing.F) {
	for _, s := range []string{"a/b.(*T).M.func1.2-fm", "a.(*L[go.shape.[]a/b.T]).Do-range1", "<<a::P as a::T>::t::{closure#0} as core::ops::FnOnce>::call_once", "gopkg.in/x%2ev2.F", "main.init.func1", "<::{x", "a.(b-fm", "-fm", "[unknown] a+0x1"} {
		f.Add(s, "main.main")
	}
	f.Fuzz(func(t *testing.T, a, b string) {
		p := Learn([]api.Stack{stack(1, "runtime.goexit", a, b), stack(1, b, a)})
		for _, name := range []string{a, b, a + "::{" + b, "<" + a + " as " + b, a + "." + b} {
			if in := WrittenIn(name); in == "" && name != "" || Short(name) == "" && name != "" && name[len(name)-1] != '/' {
				t.Errorf("%q is written in %q, in short %q", name, in, Short(name))
			}
			Kind(name)
			p.Own(name)
			p.Of([]string{a, name, b})
			p.Background([]string{name, a, b})
		}
	})
}

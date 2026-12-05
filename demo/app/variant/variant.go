// Package variant is On Campus's variant registry: a hot function ships as two or three
// compiled-in versions, and a Slot holds which one runs. Handlers call Slot.Get on
// every request, so a swap (Slot.Set) applies to the next request, with no restart.
//
// Nothing is loaded at run time: every variant is an ordinary Go function compiled
// into the binary. Each one is its own named function (with //go:noinline), so EcoBPF
// shows it by name, e.g. search.rankNaive or search.rankOptimized.
package variant

import (
	"fmt"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
)

// Kinds of variant, as the Staff Room groups them.
const (
	KindBaseline  = "baseline"  // the plain, first-draft way
	KindEfficient = "efficient" // less work for the same answer
	KindRedundant = "redundant" // "Energy-redundant": the same answer, often as fast, with work nobody needs
)

// Variant is one version of a hot function.
type Variant[F any] struct {
	Name   string // key used in forms and flags, e.g. "naive"
	Label  string // shown in the Staff Room, e.g. "Naive"
	Kind   string // KindBaseline, KindEfficient or KindRedundant
	About  string // one line on what it does differently
	Fn     F
	File   string // source file name, shown read-only in the Staff Room
	Source string // that file's text (go:embed)
	// Helpers are named functions the variant runs on goroutines it starts. A
	// goroutine's stack does not hold the variant's frame, so EcoBPF reports their
	// energy under the helper's name, and Compare adds it to the variant's. Each
	// helper must run only on those goroutines (never inside Fn's own frame), or
	// its energy would count twice.
	Helpers []any
}

// Info is a variant without its function: what pages and Compare need.
type Info struct {
	Name, Label, Kind, About string
	Func                     string   // full symbol name, as EcoBPF reports it
	Helpers                  []string // full symbol names of the goroutine helpers
	File, Source             string
}

// Short is Func without the import path: "search.rankNaive".
func (i Info) Short() string { return Short(i.Func) }

// Owns reports whether fn (a full symbol name, as EcoBPF reports it) is the
// variant's function or one of its goroutine helpers.
func (i Info) Owns(fn string) bool {
	if fn == "" {
		return false
	}
	if fn == i.Func {
		return true
	}
	for _, h := range i.Helpers {
		if fn == h {
			return true
		}
	}
	return false
}

// Switch is a slot seen without its function type, so the Staff Room and Compare can
// handle every slot the same way.
type Switch interface {
	Name() string     // e.g. "search"
	Label() string    // e.g. "Search ranking"
	Endpoint() string // the request kind that calls it, e.g. "search"
	Variants() []Info
	Active() Info
	Set(name string) error
}

// Slot holds the variants of one hot function and the active one. Safe for
// concurrent use: Get and Set are a single atomic load and store.
type Slot[F any] struct {
	name, label, endpoint string
	vs                    []Variant[F]
	infos                 []Info
	cur                   atomic.Pointer[Variant[F]]
}

// NewSlot returns a slot whose first variant is active. It panics on no variants or
// a repeated name: the variant lists are fixed in the code, so that is a programming
// error.
func NewSlot[F any](name, label, endpoint string, vs ...Variant[F]) *Slot[F] {
	if len(vs) == 0 {
		panic("variant: slot " + name + " has no variants")
	}
	s := &Slot[F]{name: name, label: label, endpoint: endpoint, vs: vs}
	seen := map[string]bool{}
	for _, v := range vs {
		if seen[v.Name] {
			panic("variant: slot " + name + " repeats " + v.Name)
		}
		seen[v.Name] = true
		switch v.Kind {
		case KindBaseline, KindEfficient, KindRedundant:
		default:
			panic("variant: " + name + "/" + v.Name + " has kind " + strconv.Quote(v.Kind))
		}
		in := Info{Name: v.Name, Label: v.Label, Kind: v.Kind, About: v.About, Func: FuncName(v.Fn), File: v.File, Source: v.Source}
		for _, h := range v.Helpers {
			in.Helpers = append(in.Helpers, FuncName(h))
		}
		s.infos = append(s.infos, in)
	}
	s.cur.Store(&s.vs[0])
	return s
}

// Get returns the active function. Call it once per request.
func (s *Slot[F]) Get() F { return s.cur.Load().Fn }

// Set makes the named variant active for every request that starts after it.
func (s *Slot[F]) Set(name string) error {
	for i := range s.vs {
		if s.vs[i].Name == name {
			s.cur.Store(&s.vs[i])
			return nil
		}
	}
	return fmt.Errorf("variant: %s has no variant %q", s.name, name)
}

// Name, Label and Endpoint describe the slot.
func (s *Slot[F]) Name() string     { return s.name }
func (s *Slot[F]) Label() string    { return s.label }
func (s *Slot[F]) Endpoint() string { return s.endpoint }

// Variants lists every variant, in registration order.
func (s *Slot[F]) Variants() []Info {
	out := append([]Info(nil), s.infos...)
	for i := range out {
		out[i].Helpers = append([]string(nil), out[i].Helpers...)
	}
	return out
}

// Active describes the active variant.
func (s *Slot[F]) Active() Info {
	cur := s.cur.Load()
	for i := range s.vs {
		if &s.vs[i] == cur {
			return s.infos[i]
		}
	}
	return Info{} // unreachable: cur always points into s.vs
}

// FuncName is the symbol name of a function value, the name EcoBPF's symbolizer
// reads from the binary's pclntab (e.g. ".../demo/app/search.rankNaive").
func FuncName(fn any) string {
	v := reflect.ValueOf(fn)
	if v.Kind() != reflect.Func || v.IsNil() {
		return ""
	}
	if f := runtime.FuncForPC(v.Pointer()); f != nil {
		return f.Name()
	}
	return ""
}

// Short drops the import path: ".../demo/app/search.rankNaive" → "search.rankNaive".
func Short(fn string) string {
	if i := strings.LastIndex(fn, "/"); i >= 0 {
		return fn[i+1:]
	}
	return fn
}

package variant

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type fn func() string

//go:noinline
func one() string { return "one" }

//go:noinline
func two() string { return "two" }

func newTestSlot() *Slot[fn] {
	return NewSlot("demo", "Demo function", "demo",
		Variant[fn]{Name: "one", Label: "One", Kind: KindBaseline, Fn: one, File: "one.go", Source: "func one"},
		Variant[fn]{Name: "two", Label: "Two", Kind: KindRedundant, Fn: two, Helpers: []any{one}})
}

func TestSlot(t *testing.T) {
	s := newTestSlot()
	if s.Get()() != "one" || s.Active().Name != "one" {
		t.Fatalf("first variant is not the default")
	}
	if err := s.Set("two"); err != nil || s.Get()() != "two" || s.Active().Label != "Two" {
		t.Fatalf("Set two: %v, active %+v", err, s.Active())
	}
	if err := s.Set("three"); err == nil || !strings.Contains(err.Error(), `no variant "three"`) || s.Get()() != "two" {
		t.Errorf("unknown name: %v (active must stay two)", err)
	}
	if s.Name() != "demo" || s.Label() != "Demo function" || s.Endpoint() != "demo" {
		t.Error("slot description")
	}
	infos := s.Variants()
	if len(infos) != 2 || infos[0].Func != "github.com/AkileshD/Eco-BPF-real-/demo/app/variant.one" || infos[0].Short() != "variant.one" {
		t.Errorf("infos %+v", infos)
	}
	if infos[0].Kind != KindBaseline || len(infos[0].Helpers) != 0 || infos[1].Kind != KindRedundant ||
		len(infos[1].Helpers) != 1 || infos[1].Helpers[0] != infos[0].Func {
		t.Errorf("kinds and helpers %+v", infos)
	}
	infos[0].Name = "changed"
	infos[1].Helpers[0] = "changed"
	if v := s.Variants(); v[0].Name != "one" || v[1].Helpers[0] != infos[0].Func {
		t.Error("Variants returned the slot's own slices")
	}
	// Owns: the function and its helpers, nothing else.
	two := s.Variants()[1]
	for fn, want := range map[string]bool{two.Func: true, infos[0].Func: true, "": false, two.Func + ".func1": false} {
		if two.Owns(fn) != want {
			t.Errorf("Owns(%q) = %v", fn, !want)
		}
	}
	var sw Switch = s // a Slot is a Switch
	_ = sw
}

func TestNewSlotPanics(t *testing.T) {
	for name, build := range map[string]func(){
		"empty": func() { NewSlot[fn]("x", "X", "x") },
		"repeated": func() {
			NewSlot("x", "X", "x", Variant[fn]{Name: "a", Kind: KindBaseline, Fn: one}, Variant[fn]{Name: "a", Kind: KindBaseline, Fn: two})
		},
		"no kind":  func() { NewSlot("x", "X", "x", Variant[fn]{Name: "a", Fn: one}) },
		"odd kind": func() { NewSlot("x", "X", "x", Variant[fn]{Name: "a", Kind: "fast", Fn: one}) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			build()
		}()
	}
}

// Readers call Get while a writer swaps back and forth: run with -race. Every call
// sees one whole variant, and the last Set wins.
func TestSwapUnderLoad(t *testing.T) {
	s := newTestSlot()
	var stop atomic.Bool
	var calls [2]atomic.Int64
	var wg, ready sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		ready.Add(1)
		go func() {
			defer wg.Done()
			for first := true; first || !stop.Load(); first = false {
				switch s.Get()() {
				case "one":
					calls[0].Add(1)
				case "two":
					calls[1].Add(1)
				default:
					t.Error("torn read")
				}
				_ = s.Active()
				if first {
					ready.Done()
				}
			}
		}()
	}
	// Every reader is running before the swaps start; with one CPU (GOMAXPROCS=1) the
	// writer could otherwise finish all 2000 swaps before any reader was scheduled.
	ready.Wait()
	for i := 0; i < 2000; i++ {
		if err := s.Set([]string{"one", "two"}[i%2]); err != nil {
			t.Fatal(err)
		}
	}
	s.Set("two")
	stop.Store(true)
	wg.Wait()
	if calls[0].Load() == 0 && calls[1].Load() == 0 {
		t.Error("readers never ran")
	}
	if s.Get()() != "two" {
		t.Error("last Set lost")
	}
}

func TestFuncName(t *testing.T) {
	if FuncName(nil) != "" || FuncName(3) != "" || FuncName(fn(nil)) != "" {
		t.Error("non-functions have no name")
	}
	if got := FuncName(two); got != "github.com/AkileshD/Eco-BPF-real-/demo/app/variant.two" {
		t.Errorf("FuncName(two) = %q", got)
	}
	if Short("a/b/c.d") != "c.d" || Short("main.main") != "main.main" {
		t.Error("Short")
	}
}

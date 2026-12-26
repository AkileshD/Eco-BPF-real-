package compare

import (
	"bytes"
	"encoding/xml"
	"io"
	"math"
	"strings"
	"testing"
)

// picture as a reader's program sees it.
type svgFile struct {
	Boxes []struct {
		Title string `xml:"title"`
		Rect  struct {
			X      float64 `xml:"x,attr"`
			Y      float64 `xml:"y,attr"`
			Width  float64 `xml:"width,attr"`
			Height float64 `xml:"height,attr"`
			Fill   string  `xml:"fill,attr"`
		} `xml:"rect"`
		Label string `xml:"text"`
	} `xml:"g"`
}

func draw(t *testing.T, d Diff) (string, svgFile) {
	t.Helper()
	var b bytes.Buffer
	if err := WriteSVG(&b, d, "naive.json", "optimized.json"); err != nil {
		t.Fatal(err)
	}
	dec := xml.NewDecoder(bytes.NewReader(b.Bytes()))
	for { // every token, so a mistake anywhere is found
		if _, err := dec.Token(); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("not valid XML: %v", err)
		}
	}
	var f svgFile
	if err := xml.Unmarshal(b.Bytes(), &f); err != nil {
		t.Fatal(err)
	}
	return b.String(), f
}

func TestWriteSVG(t *testing.T) {
	d := Compare(naive, optimized, perRequest)
	text, f := draw(t, d)
	for _, want := range []string{"That is 90% less.", "Before: naive.json (200.00 mJ per request)", "After: optimized.json (20.00 mJ per request)", "estimates"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q", want)
		}
	}
	colors := map[string]string{}
	var whole []float64
	for _, b := range f.Boxes {
		if b.Rect.X < svgMargin || b.Rect.X+b.Rect.Width > svgWidth-svgMargin+0.1 {
			t.Errorf("%s is outside the picture: %+v", b.Title, b.Rect)
		}
		name, _, _ := strings.Cut(b.Title, "\n")
		colors[name] = b.Rect.Fill
		if name == "oncampus" {
			whole = append(whole, b.Rect.Width+1)
		}
	}
	if colors[app+"search.rankNaive"] != gone.color || colors[app+"search.rankOptimized"] != added.color || colors[app+"web.(*Server).render"] != same.color {
		t.Errorf("colors: %v", colors)
	}
	// Both runs have the same scale: 10 times less energy is 10 times narrower.
	if len(whole) != 2 || math.Abs(whole[0]-svgGraph) > 0.1 || math.Abs(whole[1]-svgGraph/10.0) > 0.1 {
		t.Errorf("widths of the two runs: %v", whole)
	}
}

// Function names can hold any character; Rust's have <, > and &.
func TestWriteSVGEscapes(t *testing.T) {
	rust := `<core::iter::Map<I,F> as "Iterator">::next&`
	d := Compare(runOf(1, stack("a<b", 1, "main", rust)), runOf(1, stack("a<b", 2, "main", rust)), Options{})
	_, f := draw(t, d)
	found := false
	for _, b := range f.Boxes {
		found = found || strings.HasPrefix(b.Title, rust+"\n") && b.Label == "+ "+rust
	}
	if !found {
		t.Errorf("no box for %s: %+v", rust, f.Boxes)
	}
}

func TestShadeOf(t *testing.T) {
	for _, tc := range []struct {
		before, after float64
		want          shade
	}{
		{10, 0, gone}, {10, 4.9, gone}, {10, 6, less}, {10, 10, same}, {10, 15, more}, {10, 21, added}, {0, 5, added},
		{100, 92, same}, {100, 108, same}, {100, 88, less}, {100, 115, more}, // within 10%, and not
		{0, 0.5, same}, {1.5, 0.7, same}, {0, 0, same}, // too small to tell
	} {
		if got := shadeOf(Energy{Before: tc.before, After: tc.after}, 1); got != tc.want {
			t.Errorf("%v -> %v: %s, want %s", tc.before, tc.after, got.meaning, tc.want.meaning)
		}
	}
}

func TestFit(t *testing.T) {
	for _, tc := range []struct {
		width float64
		want  string
	}{{200, "search.rankNaive"}, {60, "search.…"}, {30, ""}, {-5, ""}} {
		if got := fit("search.rankNaive", tc.width); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.width, got, tc.want)
		}
	}
}

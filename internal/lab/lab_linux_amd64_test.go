package lab

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/demo/loadgen/load"
	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/sandbox"
)

func TestMain(m *testing.M) {
	sandbox.Enter()
	os.Exit(m.Run())
}

// agent is a made-up one: every program always uses 10 W.
func agent(t *testing.T) *api.Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == api.PathHealth {
			now := time.Now()
			json.NewEncoder(w).Encode(api.HealthResponse{Source: "mock", LastInterval: &now})
			return
		}
		from, err1 := time.Parse(time.RFC3339Nano, r.URL.Query().Get("from"))
		to, err2 := time.Parse(time.RFC3339Nano, r.URL.Query().Get("to"))
		if err1 != nil || err2 != nil || r.URL.Query().Get("pid") == "" {
			t.Errorf("the lab asked %s", r.URL)
		}
		json.NewEncoder(w).Encode(api.FunctionsResponse{Window: api.Window{From: from, To: to, ShownJ: 10 * to.Sub(from).Seconds()}})
	}))
	t.Cleanup(srv.Close)
	return api.NewClient(srv.URL)
}

// The plan's check: a patch that never ends, uses the network, shows old data or breaks when
// several people come at once is stopped, and a good one gets its joules per request.
func TestLab(t *testing.T) {
	out, err := exec.Command("go", "env", "GOCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	cache := strings.TrimSpace(string(out)) // what the machine has compiled already
	ctx := context.Background()
	folder, patched, changed := copies(t, "good")
	if err := Download(ctx, folder); err != nil {
		t.Fatal(err)
	}
	original, err := Build(ctx, folder, cache)
	if err != nil {
		t.Fatal(err)
	}
	good, err := Build(ctx, patched, cache)
	if err != nil {
		t.Fatal(err)
	}
	race := Race{Agent: agent(t), Settle: 200 * time.Millisecond, Run: 2 * time.Second, Runs: 2, Progress: func(s string) { t.Log(s) },
		Load: load.Config{Users: 2, Rate: 20, Students: 100, Mix: load.Mix{Search: 1}, Seed: 1}}

	t.Run("cases", func(t *testing.T) {
		t.Run("good", func(t *testing.T) {
			t.Parallel()
			r, err := race.Compare(ctx, original, good)
			if err != nil {
				t.Fatal(err)
			}
			for _, l := range []Lap{r.Original, r.Patched} {
				if l.JPerRequest < 0.3 || l.JPerRequest > 0.8 || l.Requests < 25 || l.Errors != 0 || l.MsMean <= 0 { // 10 W, 20 a second
					t.Errorf("%+v", l)
				}
			}
			if !r.Same || r.Source != "mock" || len(r.Runs.Original) != 2 || len(r.Runs.Patched) != 2 {
				t.Errorf("%+v", r)
			}
		})
		for patch, want := range map[string]string{
			"endless":  `the patched copy: it gave no answer for /search\?q=binary\+trees within 10s`,
			"network":  `the patched copy: it tried to open a network connection`,
			"broken":   `it does not build: exit status 1\n`,
			"crowd":    `the patched copy: it ended by itself: fatal error: concurrent map`,
			"wrong":    "", // that is a result: the answers differ
			"rollcall": `the patched copy: after a roll call, /attendance still shows the old data`,
			"whose":    `the patched copy: (it gives different answers for /attendance when several|after a second look, it answers /attendance differently|after a check-in, /attendance still shows)`,
			"cached":   "same", // the usual version of the search is another one
			// What a model wrote in S40: it keeps the attendance in memory for good. It has no lock
			// either, but that is seldom seen.
			"../../advisor/testdata/report.buildRowByRow": `the patched copy: (after a check-in, /reports/college still shows the old data|it ended by itself: fatal error: concurrent map)`,
		} {
			t.Run(filepath.Base(patch), func(t *testing.T) {
				t.Parallel()
				_, patched, _ := copies(t, patch)
				bad, err := Build(ctx, patched, cache)
				var r Result
				if err == nil {
					r, err = race.Compare(ctx, original, bad)
				}
				switch {
				case want == "same":
					if err != nil || !r.Same {
						t.Errorf("%+v, %v", r, err)
					}
				case want != "" && (err == nil || !regexp.MustCompile(want).MatchString(err.Error())):
					t.Errorf("%v, want %s", err, want)
				case want == "" && (err != nil || r.Same || r.Differs != "/search?q=binary+trees"):
					t.Errorf("%+v, %v", r, err)
				}
			})
		}
		t.Run("versions", func(t *testing.T) {
			t.Parallel()
			_, patched, _ := copies(t, "cached")
			bad, err := Build(ctx, patched, cache)
			if err != nil {
				t.Fatal(err)
			}
			race := race
			race.Strict, race.Versions = true, "search=cached"
			if _, err := race.Compare(ctx, original, bad); err == nil || err.Error() != "the patched copy: it answers /search?q=binary+trees differently from the original" {
				t.Errorf("a mistake in the version that runs: %v", err)
			}
			race.Versions = "search=fast"
			if _, err := race.Compare(ctx, original, bad); err == nil || !strings.Contains(err.Error(), `the original copy: it ended by itself: exit status 2`) || !strings.Contains(err.Error(), `search has no version "fast": want naive, optimized`) {
				t.Errorf("a version that does not exist: %v", err)
			}
		})
		// A crash at the start is seen at once, not when nothing has answered for a minute.
		t.Run("start", func(t *testing.T) {
			t.Parallel()
			_, patched, _ := copies(t, "start")
			bad, err := Build(ctx, patched, cache)
			if err != nil {
				t.Fatal(err)
			}
			began := time.Now()
			if _, err := Start(ctx, bad, 100, ""); err == nil || !strings.HasPrefix(err.Error(), "it ended by itself: panic: the table is empty") || time.Since(began) > 20*time.Second {
				t.Errorf("after %v: %v", time.Since(began), err)
			}
		})
	})
	if left, _ := filepath.Glob(folder + ".out/run-*"); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if !slices.Equal(changed, []string{naive}) {
		t.Errorf("changed %v", changed)
	}
}

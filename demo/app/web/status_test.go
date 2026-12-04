package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"
)

func getStatus(t *testing.T, base string) (Status, http.Header) {
	t.Helper()
	resp, err := http.Get(base + StatusPath)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status: %d", resp.StatusCode)
	}
	var st Status
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	return st, resp.Header
}

// The status is public, read-only, open to any origin, and not gated by a reseed;
// Staff Room swaps show up in it.
func TestStatusJSON(t *testing.T) {
	ts, _, srv := newTestServerWith(t, NewRegistry(), Options{})
	st, h := getStatus(t, ts.URL)
	if h.Get("Access-Control-Allow-Origin") != "*" || h.Get("Content-Type") != "application/json" {
		t.Errorf("headers: %v", h)
	}
	if st.App != "On Campus" || st.PID != os.Getpid() || len(st.Slots) != 2 || len(st.Swaps) != 0 || st.Compare.Last != nil || st.Compare.Running {
		t.Fatalf("fresh status: %+v", st)
	}
	if s := st.Slots[0]; s.Name != "search" || s.Endpoint != EndpointSearch || s.Active.Name != "naive" || len(s.Variants) != 3 || s.Active.Func == "" {
		t.Errorf("search slot: %+v", s)
	}

	c := newClient(t, ts)
	c.login("admin", "admin")
	c.post("/staff-room/variant", url.Values{"slot": {"report"}, "variant": {"batched"}})
	c.post("/staff-room/variant", url.Values{"slot": {"report"}, "variant": {"batched"}}) // no change: not logged
	st, _ = getStatus(t, ts.URL)
	if len(st.Swaps) != 1 {
		t.Fatalf("swaps: %+v", st.Swaps)
	}
	if w := st.Swaps[0]; w.Slot != "report" || w.From != "Row-by-row" || w.To != "Batched" || w.By != "staff-room" || w.Func != srv.reg.Report.Active().Func || time.Since(w.Time) > time.Minute {
		t.Errorf("swap: %+v", w)
	}
	if st.Slots[1].Active.Name != "batched" {
		t.Errorf("report active: %+v", st.Slots[1].Active)
	}

	srv.reseeding.Store(true)
	getStatus(t, ts.URL) // fails the test unless 200
	srv.reseeding.Store(false)
}

func TestSwapLogBound(t *testing.T) {
	var l swapLog
	for i := 0; i < maxSwaps+7; i++ {
		l.add(Swap{Slot: "s", From: "a", To: "b", Time: time.Unix(int64(i), 0)})
	}
	got := l.snapshot()
	if len(got) != maxSwaps || got[0].Time.Unix() != 7 || got[maxSwaps-1].Time.Unix() != maxSwaps+6 {
		t.Errorf("len %d, first %v", len(got), got[0].Time.Unix())
	}
}

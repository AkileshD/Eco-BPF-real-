package load

import (
	"math"
	"sync"
	"time"
)

// RateWindow is how far back the "now" request rate looks.
const RateWindow = 5 * time.Second

// ActionStats are one action's numbers since the load started.
type ActionStats struct {
	Action    Action
	Requests  uint64        // answered (including errors)
	Errors    uint64        // failed, wrong status, or session lost
	ReqPerSec float64       // over the last RateWindow
	Mean      time.Duration // latency of every answered request
	P95       time.Duration // approximate (latency histogram, buckets 25% wide)
	Max       time.Duration
	LastError string
}

// Stats are a load's numbers since it started.
type Stats struct {
	Started   time.Time
	Elapsed   time.Duration
	Requests  uint64
	Errors    uint64
	ReqPerSec float64 // all actions, over the last RateWindow
	AvgPerSec float64 // all actions, since the start
	Actions   []ActionStats
}

// Latency histogram: bucket i holds latencies up to histBase·histGrowth^i.
const (
	histBase    = 100 * time.Microsecond
	histGrowth  = 1.25
	histBuckets = 72 // up to ~9 minutes
)

type actionRec struct {
	requests, errors uint64
	sum, max         time.Duration
	hist             [histBuckets]uint64
	lastErr          string
	perSec           map[int64]uint64 // unix second → requests, the last few seconds only
}

// recorder collects stats from every user. Safe for concurrent use.
type recorder struct {
	mu      sync.Mutex
	now     func() time.Time
	started time.Time
	acts    map[Action]*actionRec
}

func newRecorder(now func() time.Time) *recorder {
	r := &recorder{now: now, started: now(), acts: map[Action]*actionRec{}}
	for _, a := range Actions {
		r.acts[a] = &actionRec{perSec: map[int64]uint64{}}
	}
	return r
}

func bucketOf(d time.Duration) int {
	if d <= histBase {
		return 0
	}
	i := int(math.Ceil(math.Log(float64(d)/float64(histBase)) / math.Log(histGrowth)))
	return min(i, histBuckets-1)
}

func bucketTop(i int) time.Duration {
	return time.Duration(float64(histBase) * math.Pow(histGrowth, float64(i)))
}

func (r *recorder) add(a Action, d time.Duration, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ar := r.acts[a]
	ar.requests++
	ar.sum += d
	ar.max = max(ar.max, d)
	ar.hist[bucketOf(d)]++
	if err != nil {
		ar.errors++
		ar.lastErr = err.Error()
	}
	sec := r.now().Unix()
	ar.perSec[sec]++
	for s := range ar.perSec { // keep only what RateWindow needs
		if s < sec-int64(RateWindow/time.Second)-1 {
			delete(ar.perSec, s)
		}
	}
}

func (r *recorder) snapshot() Stats {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	st := Stats{Started: r.started, Elapsed: now.Sub(r.started)}
	// The rate counts the last RateWindow whole seconds (the current second is still
	// filling), or the time since the start if that is shorter.
	sec := now.Unix()
	win := int64(RateWindow / time.Second)
	span := min(RateWindow, now.Truncate(time.Second).Sub(r.started)).Seconds()
	for _, a := range Actions {
		ar := r.acts[a]
		as := ActionStats{Action: a, Requests: ar.requests, Errors: ar.errors, Max: ar.max, LastError: ar.lastErr}
		if ar.requests > 0 {
			as.Mean = ar.sum / time.Duration(ar.requests)
			as.P95 = min(percentile(ar.hist[:], ar.requests, 0.95), ar.max)
		}
		var recent uint64
		for s, n := range ar.perSec {
			if s >= sec-win && s < sec {
				recent += n
			}
		}
		if span > 0 {
			as.ReqPerSec = float64(recent) / span
		}
		st.Requests += as.Requests
		st.Errors += as.Errors
		st.ReqPerSec += as.ReqPerSec
		st.Actions = append(st.Actions, as)
	}
	if s := st.Elapsed.Seconds(); s > 0 {
		st.AvgPerSec = float64(st.Requests) / s
	}
	return st
}

// percentile returns the top of the bucket that holds the p-th latency.
func percentile(hist []uint64, n uint64, p float64) time.Duration {
	want := uint64(math.Ceil(p * float64(n)))
	var seen uint64
	for i, c := range hist {
		seen += c
		if seen >= want {
			return bucketTop(i)
		}
	}
	return bucketTop(len(hist) - 1)
}

package ghost

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/endpoint"
	"github.com/AkileshD/Eco-BPF-real-/internal/owner"
)

const app = "github.com/AkileshD/Eco-BPF-real-/demo/app/"

func stack(comm string, j float64, frames ...string) api.Stack {
	return api.Stack{Comm: comm, EnergyJ: j, Frames: frames}
}

// Frames as sampled in the cloud with every wasteful version of On Campus on (S20).
var wasteful = []api.Stack{
	stack("oncampus", 40, "runtime.goexit", "net/http.(*Server).Serve.gowrap3", "net/http.(*conn).serve", "net/http.serverHandler.ServeHTTP", "net/http.HandlerFunc.ServeHTTP", app+"web.(*Server).search-fm", app+"web.(*Server).search", app+"search.rankPrefetch", app+"search.rankOptimized"),
	stack("oncampus", 12, "runtime.goexit", app+"spare.start.func1", app+"auth.checkEveryCore.func1", app+"auth.checkOnCore", "golang.org/x/crypto/bcrypt.CompareHashAndPassword", "golang.org/x/crypto/blowfish.encryptBlock"),
	stack("oncampus", 8, "runtime.goexit", app+"spare.start.func1", app+"report.buildRebuildAll.func1", app+"report.rebuildCourse", app+"report.buildBatched", "database/sql.(*Rows).Next"),
	stack("oncampus", 7, "runtime.goexit", app+"spare.start.func1", app+"notices.latestPrecompress.func1", app+"notices.compressAll", "compress/gzip.(*Writer).Write"),
	stack("oncampus", 6, "runtime.goexit", app+"spare.start.func1", app+"attendance.checkInRecount.func1", app+"attendance.recountClass", app+"attendance.StudentSummary", "database/sql.(*DB).QueryContext"),
	stack("oncampus", 5, "runtime.goexit", app+"spare.start.func1", app+"search.rankPrefetch.func1", app+"search.prefetchGuess", app+"search.rankOptimized", "slices.SortFunc", app+"search.rankOptimized.func2"),
	stack("oncampus", 4, "runtime.goexit", app+"search.rankAllCores.func1", app+"search.tokenizePart", app+"search.Tokenize", "strings.FieldsFunc", app+"search.Tokenize.func1"),
	stack("oncampus", 3, "runtime.goexit", "runtime.gcBgMarkStartWorkers.gowrap1", "runtime.gcBgMarkWorker", "runtime.systemstack", "runtime.gcDrain"),
	stack("oncampus", 1, "runtime.goexit", "runtime.gcenable.gowrap2", "runtime.bgscavenge", "[kernel]"),
	stack("oncampus", 2, "runtime.mcall", "runtime.park_m", "runtime.schedule", "[kernel]"),
	stack("oncampus", 1.5, "runtime.goexit", "net/http.(*Server).Serve.gowrap3", "net/http.(*conn).serve", "net/http.(*conn).readRequest"),
	stack("oncampus", 0.4, "runtime.goexit", "runtime.main", "main.main", "main.run", "net/http.(*Server).Serve", "net.(*TCPListener).Accept"),
	stack("oncampus", 0.1, "runtime.goexit", "net/http.(*Server).Serve.gowrap3", "net/http.(*conn).serve", "crypto/tls.(*Conn).HandshakeContext", app+"web.(*Server).certificate"),
	stack("oncampus", 0.4, "[kernel]"),
	stack("oncampus", 0.3, "[unknown] 0x7f1adc4dee4f", "[unknown]"),
	stack("oncampus", 0.2, "runtime.goexit", "database/sql.OpenDB.gowrap1", "database/sql.(*DB).connectionOpener"),
	stack("busyloop", 50, "runtime.goexit", "runtime.main", "main.main", "main.round", "main.hot"),
}

func TestFind(t *testing.T) {
	got := Find(wasteful, endpoint.Default)
	if len(got) != 2 || got[0].Comm != "oncampus" || got[1].Comm != "busyloop" {
		t.Fatalf("programs: %+v", got)
	}
	p := got[0]
	if math.Abs(p.EnergyJ-90.9) > 1e-9 || p.RequestsJ != 40 {
		t.Errorf("%.2f J, %.2f J in requests", p.EnergyJ, p.RequestsJ)
	}
	parts := map[string]float64{Own: 42, owner.Collector: 4, owner.Runtime: 2, owner.HTTP: 2, owner.Kernel: 0.4, owner.Unnamed: 0.3, owner.Library: 0.2}
	for _, o := range p.Outside {
		if math.Abs(o.EnergyJ-parts[o.Kind]) > 1e-9 {
			t.Errorf("%s: %.2f J, want %.2f", o.Kind, o.EnergyJ, parts[o.Kind])
		}
		delete(parts, o.Kind)
	}
	if len(parts) > 0 {
		t.Errorf("missing: %v", parts)
	}
	// Every wasteful version's helper, with the version that started it, and nothing of Go's own.
	want := []Candidate{
		{app + "auth.checkOnCore", app + "auth.checkEveryCore", 12, Status},
		{app + "report.rebuildCourse", app + "report.buildRebuildAll", 8, Status},
		{app + "notices.compressAll", app + "notices.latestPrecompress", 7, Status},
		{app + "attendance.recountClass", app + "attendance.checkInRecount", 6, Status},
		{app + "search.prefetchGuess", app + "search.rankPrefetch", 5, Status},
		{app + "search.tokenizePart", app + "search.rankAllCores", 4, Status},
	}
	if len(p.Candidates) != len(want) {
		t.Fatalf("candidates: %+v", p.Candidates)
	}
	for i, w := range want {
		if p.Candidates[i] != w {
			t.Errorf("candidate %d: %+v, want %+v", i, p.Candidates[i], w)
		}
	}
	// A program without requests is all background.
	if b := got[1]; b.RequestsJ != 0 || len(b.Candidates) != 1 || b.Candidates[0].Function != "main.main" {
		t.Errorf("busyloop: %+v", b)
	}
}

// Requests and the parts outside add up to the program's energy, and the candidates to
// its own background work, whatever the stacks are.
func TestFindAddsUp(t *testing.T) {
	rng := rand.New(rand.NewPCG(22, 26))
	for range 200 {
		var stacks []api.Stack
		for range rng.IntN(200) {
			s := stack([]string{"a", "b"}[rng.IntN(2)], rng.ExpFloat64())
			for range rng.IntN(8) {
				from := wasteful[rng.IntN(len(wasteful))].Frames
				s.Frames = append(s.Frames, from[rng.IntN(len(from))])
			}
			stacks = append(stacks, s)
		}
		var all, found float64
		for _, s := range stacks {
			all += s.EnergyJ
		}
		for _, p := range Find(stacks, endpoint.Default) {
			found += p.EnergyJ
			sum, own, candidates := p.RequestsJ, 0.0, 0.0
			for _, o := range p.Outside {
				sum += o.EnergyJ
				if o.Kind == Own {
					own = o.EnergyJ
				}
			}
			for _, c := range p.Candidates {
				candidates += c.EnergyJ
			}
			if math.Abs(sum-p.EnergyJ) > 1e-9*p.EnergyJ || math.Abs(own-candidates) > 1e-9*p.EnergyJ {
				t.Fatalf("%s: parts %.9f, program %.9f; own %.9f, candidates %.9f", p.Comm, sum, p.EnergyJ, own, candidates)
			}
		}
		if math.Abs(found-all) > 1e-9*max(all, 1) {
			t.Fatalf("programs %.9f, stacks %.9f", found, all)
		}
	}
}

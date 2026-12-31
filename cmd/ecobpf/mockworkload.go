package main

import (
	"fmt"
	"math/rand"

	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/proclog"
	"github.com/AkileshD/Eco-BPF-real-/internal/sampler"
	"github.com/AkileshD/Eco-BPF-real-/internal/service"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

// Mock workloads for -mock-workload.
const (
	workloadSmall  = "small"  // 2 processes, 8 functions: the default where there is no eBPF
	workloadHeavy  = "heavy"  // 40 processes, ~1,500 functions, 5,000 stacks: dashboard stress
	workloadCampus = "campus" // a college server with a past of two days: see campusDay
)

// mockWorkloadOf returns the named fake workload.
func mockWorkloadOf(name string) (sampler.Sampler, energySymbolizer, processes) {
	if name == workloadHeavy {
		return heavyWorkload(heavyProcs, heavyFuncs, heavyStacks, 2026)
	}
	return mockWorkload()
}

// Size of the heavy workload.
const heavyProcs, heavyFuncs, heavyStacks = 40, 40, 5000

// heavyWorkload is a made-up, deterministic (seeded) workload much bigger than the
// default one, to check the dashboard with realistic sizes: procs processes with
// funcs functions each, and stacks distinct stacks (3 to 30 frames) built as random
// walks down each process's call graph, so the flame graph has shared prefixes.
// Weights are heavy-tailed (a few hot stacks, a long tail); about one stack in ten
// ends in the kernel. Every interval returns the same stacks. The processes are pods,
// containers and systemd services in turn, and every fourth is one more of batch.service.
func heavyWorkload(procs, funcs, stacks int, seed int64) (sampler.Sampler, energySymbolizer, processes) {
	rng := rand.New(rand.NewSource(seed))
	const base, fnSize = 0x10_0000, 0x100
	var syms []symbol.StaticSym
	comms := map[uint32]string{}
	services := make([]service.Service, procs) // a process's cgroup is its number
	callees := make([][][]int, procs)          // [proc][func] → callee funcs
	for p := 0; p < procs; p++ {
		svc := fmt.Sprintf("svc%02d", p)
		comms[uint32(5000+p)] = svc
		services[p] = []service.Service{
			{Name: "shop/" + svc + "-6d5f7c9b8-x2x4z", Kind: service.Pod, Cgroup: "/kubepods.slice/kubepods-pod" + svc + ".slice"},
			{Name: svc, Kind: service.Container, Cgroup: "/system.slice/docker-" + svc + ".scope"},
			{Name: svc + ".service", Kind: service.Systemd, Cgroup: "/system.slice/" + svc + ".service"},
			{Name: "batch.service", Kind: service.Systemd, Cgroup: "/system.slice/batch.service"},
		}[p%4]
		callees[p] = make([][]int, funcs)
		for f := 0; f < funcs; f++ {
			pkg := []string{"main", "store", "cache", "codec", "net/rpc", "crypto/sha256", "compress/flate"}[f%7]
			syms = append(syms, symbol.StaticSym{
				Addr: uint64(base + (p*funcs+f)*fnSize), Size: fnSize,
				Name:   fmt.Sprintf("example.com/%s/%s.Func%03d", svc, pkg, f),
				Module: "/mock/" + svc,
			})
			// Each function calls 2 to 4 of the next few (an acyclic call graph rooted
			// at 0, deep enough for 30-frame stacks).
			for k := 2 + rng.Intn(3); k > 0 && f+1 < funcs; k-- {
				callees[p][f] = append(callees[p][f], f+1+rng.Intn(min(3, funcs-f-1)))
			}
		}
	}
	addr := func(p, f int) uint64 { return uint64(base+(p*funcs+f)*fnSize) + 0x10 }
	seen := map[string]bool{}
	var b sampler.Batch
	var total uint64
	for tries := 0; len(b.Records) < stacks && tries < stacks*20; tries++ {
		p := rng.Intn(procs)
		path := []int{0}
		depth := 3 + rng.Intn(28)
		for len(path) < depth {
			next := callees[p][path[len(path)-1]]
			if len(next) == 0 {
				break
			}
			path = append(path, next[rng.Intn(len(next))])
		}
		key := fmt.Sprint(p, path)
		if seen[key] {
			continue
		}
		seen[key] = true
		user := make([]uint64, len(path)) // leaf first, as the sampler gives them
		for i, f := range path {
			user[len(path)-1-i] = addr(p, f)
		}
		var kernel []uint64
		if rng.Intn(10) == 0 {
			kernel = []uint64{0xffffffff81000100}
		}
		w := uint64(1000 / (0.01 + rng.Float64()*rng.Float64()) * 10) // heavy tail
		total += w
		b.Records = append(b.Records, sampler.Record{Sample: attrib.Sample{
			TGID: uint32(5000 + p), PID: uint32(5000 + p), CgroupID: uint64(p), User: user, Kernel: kernel, Weight: w}})
	}
	for i := range b.Records {
		s := &b.Records[i].Sample
		s.Count = 1 + s.Weight*198/total // there are more stacks here than samples; each has at least one
	}
	b.CPUs = []sampler.CPUStats{
		{CPU: 0, Samples: 99, Weight: total / 2},
		{CPU: 1, Samples: 99, Weight: total - total/2},
	}
	return sampler.NewMock(b, sampler.EventCycles, []int{0, 1}), symbol.NewStatic(syms),
		mockProcesses(comms, func(id uint64) service.Service { return services[id] })
}

// mockProcesses are made-up processes. Their files are in /mock.
func mockProcesses(comms map[uint32]string, services service.Namer) processes {
	comm := func(pid uint32) string {
		if c, ok := comms[pid]; ok {
			return c
		}
		return "?"
	}
	return processes{comm: comm, file: func(pid uint32) string { return "/mock/" + comm(pid) }, services: services, log: &proclog.Log{}}
}

// mockWorkload is the fake sampler data for `ecobpf energy -mock-watts` on a system
// without eBPF (the Mac). It is made up: a busyloop-like process (main.hot and
// main.warm at 7:3 under main.round) as a systemd service, and a web-service-like process
// with some kernel time in a container. Each interval returns the same stacks; the cycle weights are about one
// second of a 2 GHz CPU.
func mockWorkload() (sampler.Sampler, energySymbolizer, processes) {
	const (
		hot, warm, round, mainFn = 0x401000, 0x402000, 0x403000, 0x404000
		hash, handler, serve     = 0x601000, 0x602000, 0x603000
		kern                     = 0xffffffff81000000
	)
	services := map[uint64]service.Service{
		4242: {Name: "busyloop.service", Kind: service.Systemd, Cgroup: "/system.slice/busyloop.service"},
		4300: {Name: "webapp", Kind: service.Container, Cgroup: "/system.slice/docker-webapp.scope"},
	}
	rec := func(tgid uint32, user, kernel []uint64, w uint64) sampler.Record {
		return sampler.Record{Sample: attrib.Sample{TGID: tgid, PID: tgid, CgroupID: uint64(tgid), User: user, Kernel: kernel, Weight: w, Count: (w + 5_000_000) / 10_000_000}}
	}
	// Caller frames are return addresses: a few bytes into the caller.
	batch := sampler.Batch{
		Records: []sampler.Record{
			rec(4242, []uint64{hot + 0x10, round + 0x21, mainFn + 0x31}, nil, 700_000_000),
			rec(4242, []uint64{warm + 0x10, round + 0x41, mainFn + 0x31}, nil, 300_000_000),
			rec(4300, []uint64{hash + 0x80, handler + 0x15, serve + 0x22}, nil, 450_000_000),
			rec(4300, []uint64{handler + 0x40, serve + 0x22}, []uint64{kern + 0x100}, 50_000_000),
		},
		CPUs: []sampler.CPUStats{
			{CPU: 0, Samples: 99, Weight: 1_000_000_000},
			{CPU: 1, Samples: 50, Weight: 500_000_000, Idle: 49},
		},
	}
	sym := symbol.NewStatic([]symbol.StaticSym{
		{Addr: hot, Size: 0x100, Name: "main.hot", Module: "/mock/busyloop"},
		{Addr: warm, Size: 0x100, Name: "main.warm", Module: "/mock/busyloop"},
		{Addr: round, Size: 0x100, Name: "main.round", Module: "/mock/busyloop"},
		{Addr: mainFn, Size: 0x100, Name: "main.main", Module: "/mock/busyloop"},
		{Addr: hash, Size: 0x200, Name: "crypto/sha256.block", Module: "/mock/webapp"},
		{Addr: handler, Size: 0x100, Name: "main.handleLogin", Module: "/mock/webapp"},
		{Addr: serve, Size: 0x100, Name: "net/http.HandlerFunc.ServeHTTP", Module: "/mock/webapp"},
		{Addr: kern, Size: 0x200, Name: "tcp_sendmsg", Module: symbol.KernelModule},
	})
	return sampler.NewMock(batch, sampler.EventCycles, []int{0, 1}), sym,
		mockProcesses(map[uint32]string{4242: "busyloop", 4300: "webapp"}, func(id uint64) service.Service { return services[id] })
}

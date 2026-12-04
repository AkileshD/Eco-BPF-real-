package main

import (
	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/sampler"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
	"github.com/AkileshD/Eco-BPF-real-/internal/top"
)

// mockWorkload is the fake sampler data for `ecobpf energy -mock-watts` on a system
// without eBPF (the Mac). It is made up: a busyloop-like process (main.hot and
// main.warm at 7:3 under main.round) and a web-service-like process with some kernel
// time. Each interval returns the same stacks; the cycle weights are about one
// second of a 2 GHz CPU.
func mockWorkload() (sampler.Sampler, energySymbolizer, top.CommFunc) {
	const (
		hot, warm, round, mainFn = 0x401000, 0x402000, 0x403000, 0x404000
		hash, handler, serve     = 0x601000, 0x602000, 0x603000
		kern                     = 0xffffffff81000000
	)
	rec := func(tgid uint32, user, kernel []uint64, w uint64) sampler.Record {
		return sampler.Record{Sample: attrib.Sample{TGID: tgid, PID: tgid, User: user, Kernel: kernel, Weight: w}}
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
	})
	comms := map[uint32]string{4242: "busyloop", 4300: "webapp"}
	comm := func(pid uint32) string {
		if c, ok := comms[pid]; ok {
			return c
		}
		return "?"
	}
	return sampler.NewMock(batch, sampler.EventCycles, []int{0, 1}), sym, comm
}

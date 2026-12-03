// Package bpf holds the eBPF sampler program (sampler.bpf.c) and its bpf2go output.
//
// The generated files (sampler_x86_bpfel.go and .o) are committed, so the Mac and any
// machine without clang can build. Regenerate them on Linux with `make generate`
// (needs clang, llvm-strip and libbpf headers). CI regenerates them on every push and
// fails if the committed Go bindings are out of date.
//
// include/vmlinux.h is a pinned x86_64 kernel type dump; see include/README.md.
package bpf

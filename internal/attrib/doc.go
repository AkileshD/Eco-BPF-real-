// Package attrib is the pure attribution engine: it splits interval energy across sampled stacks by cycle share.
//
// Input is one Interval (package energy plus cycle-weighted stack samples) and the idle
// baseline. Output is a Report with per-function self/total energy and per-process and
// per-cgroup roll-ups. The package does no I/O: no eBPF, no RAPL, no files. All
// per-function numbers are estimates.
package attrib

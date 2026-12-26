package bpf

// Only amd64 is generated: the Victus is x86_64, and the perf_event context layout
// (struct bpf_perf_event_data) differs per architecture.
//go:generate go tool bpf2go -target amd64 -tags linux -type sample_key -type sample_value -type cpu_stats -type go_server -type web_request -cflags "-O2 -g -Wall -Werror" Sampler sampler.bpf.c -- -I./include

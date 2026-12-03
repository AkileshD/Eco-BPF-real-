# internal/bpf/include

`vmlinux.h` is the x86_64 kernel type dump used to compile `sampler.bpf.c` (CO-RE).
It is vendored and pinned, so every build compiles against the same types.

- Source: https://github.com/libbpf/vmlinux.h, `include/x86/vmlinux_6.19.h`
- Commit: `c32912840154a82205530cd6d498b346ac73a6d1` (2026-08-18)
- Copied unchanged.

The program only uses stable UAPI types (`struct bpf_perf_event_data`, map and flag
enums), so a header from a newer kernel works on the Victus (5.15+): CO-RE relocates
field offsets against the running kernel's BTF at load time.

To refresh it, either copy a newer file from the same repo and record the commit here,
or dump the running kernel's types on an x86_64 Linux box:

    bpftool btf dump file /sys/kernel/btf/vmlinux format c > vmlinux.h

Then run `make generate` (Linux) or `make generate-docker` (Mac) and commit the output.

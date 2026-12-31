# EcoBPF build. `make check` must pass before every session commit.

GO      ?= go
CMD     := ./cmd/ecobpf
PKGS    := ./...
# The Go version in go.mod is what CI installs. test-min runs the tests with exactly that
# toolchain (GOTOOLCHAIN downloads it once), so a local pass predicts a CI pass even when
# the Mac has a newer Go.
GOMIN   := $(shell awk '/^go /{print $$2; exit}' go.mod)
# Cross-build targets that must always compile (see CLAUDE.md).
TARGETS := linux/amd64 darwin/arm64 darwin/amd64

.PHONY: all check fmt fmt-check vet test test-min build busyloop demo loadgen lab image cross generate generate-docker bpf-check doctor victus dev clean

all: build

check: fmt-check vet test test-min cross

fmt:
	gofmt -w .

fmt-check:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

# Vet the host build and the Linux build (Linux-only code sits behind build tags).
vet:
	$(GO) vet $(PKGS)
	GOOS=linux GOARCH=amd64 $(GO) vet $(PKGS)

test:
	$(GO) test -race $(PKGS)

# Skipped when the host Go already is the go.mod version (CI), so tests don't run twice.
test-min:
	@if [ "$$($(GO) env GOVERSION)" = "go$(GOMIN)" ]; then \
		echo "test-min: host is go$(GOMIN), already tested"; \
	else \
		echo "GOTOOLCHAIN=go$(GOMIN) go test -race"; \
		GOTOOLCHAIN=go$(GOMIN) $(GO) test -race $(PKGS) || exit 1; \
	fi

# Without cgo it is one file that needs no other, not even this machine's C library. So it also
# starts on a server with an older Linux.
build:
	CGO_ENABLED=0 $(GO) build -o bin/ecobpf $(CMD)

# Known 70/30 workload for checking `ecobpf top` against `perf top` (Victus queue).
busyloop:
	$(GO) build -o bin/busyloop ./demo/busyloop

# On Campus demo app (S8a). A plain build: frame pointers on (Go default) and no
# -ldflags=-s -w, so EcoBPF can name its functions.
demo:
	$(GO) build -o bin/oncampus ./demo/app

# Load generator for On Campus (S8b). The Staff Room runs the same load built in.
loadgen:
	$(GO) build -o bin/loadgen ./demo/loadgen

# Lab mode (S39): races a patched copy of On Campus in a sandbox. Never run it as root.
lab:
	$(GO) build -o bin/ecobpf-lab ./cmd/ecobpf-lab

# The agent as a container image, ecobpf:dev (S32). Nothing publishes it. With Podman, or
# with Docker as root: make image DOCKER="sudo podman".
DOCKER ?= docker
image:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -o bin/image/ecobpf $(CMD)
	$(DOCKER) build -q -t ecobpf:dev -f deploy/Dockerfile bin/image

# Dev binaries outside the repo (default $TMPDIR/ecobpf-dev). With the repo under
# ~/Desktop or ~/Documents, macOS asks for folder access whenever a freshly built binary
# from bin/ runs; these don't (run them with a working directory outside the repo too).
DEVBIN ?= $(or $(TMPDIR),/tmp/)ecobpf-dev
dev:
	@mkdir -p $(DEVBIN)
	$(GO) build -o $(DEVBIN)/ecobpf $(CMD)
	$(GO) build -o $(DEVBIN)/oncampus ./demo/app
	$(GO) build -o $(DEVBIN)/loadgen ./demo/loadgen
	@echo "dev binaries in $(DEVBIN)"

cross:
	@for t in $(TARGETS); do \
		os=$${t%/*}; arch=$${t#*/}; \
		echo "build $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -o bin/ecobpf-$$os-$$arch $(CMD) || exit 1; \
	done

# Regenerate the eBPF object and its Go bindings (internal/bpf/sampler_x86_bpfel.*).
# Linux only: needs clang, llvm-strip and libbpf headers (apt: clang llvm libbpf-dev).
# The output is committed, so `check` and `build` never need clang.
generate:
	$(GO) generate ./internal/bpf

# Regenerate and compare with what is committed (Linux only). Fails if the Go bindings
# differ. If only the .o differs (another clang version), the committed object is
# restored, so a check never leaves a changed binary behind to be committed by mistake.
BPF_GO  := internal/bpf/sampler_x86_bpfel.go
BPF_OBJ := internal/bpf/sampler_x86_bpfel.o
bpf-check: generate
	@git diff --quiet -- $(BPF_GO) || { echo "bpf-check: generated Go bindings differ from the committed ones:"; git diff --stat -- $(BPF_GO); exit 1; }
	@if git diff --quiet -- $(BPF_OBJ); then echo "bpf-check: bindings and object match"; \
	else git checkout -- $(BPF_OBJ); echo "bpf-check: bindings match; object differs (clang version), committed one restored"; fi

# Same as generate, from a Mac: runs it in an Ubuntu 24.04 container (the CI image).
generate-docker:
	docker run --rm -v "$(CURDIR)":/src -w /src ubuntu:24.04 bash -c '\
		apt-get update -qq && \
		DEBIAN_FRONTEND=noninteractive apt-get install -y -qq clang llvm libbpf-dev golang-go ca-certificates >/dev/null && \
		go generate ./internal/bpf'

# Hardware/permission report. Rebuilds first so the report matches this commit.
doctor: build
	scripts/doctor.sh

# One-shot hardware run of the Victus tasks (Linux, root). Build as your user first:
# `make build busyloop demo loadgen && sudo make victus` (or sudo scripts/victus.sh V2 V4).
victus:
	scripts/victus.sh $(TASKS)

clean:
	rm -rf bin

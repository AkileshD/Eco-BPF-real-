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

.PHONY: all check fmt fmt-check vet test test-min build busyloop demo loadgen cross generate generate-docker doctor clean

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

build:
	$(GO) build -o bin/ecobpf $(CMD)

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

# Same as generate, from a Mac: runs it in an Ubuntu 24.04 container (the CI image).
generate-docker:
	docker run --rm -v "$(CURDIR)":/src -w /src ubuntu:24.04 bash -c '\
		apt-get update -qq && \
		DEBIAN_FRONTEND=noninteractive apt-get install -y -qq clang llvm libbpf-dev golang-go ca-certificates >/dev/null && \
		go generate ./internal/bpf'

# Hardware/permission report. Rebuilds first so the report matches this commit.
doctor: build
	scripts/doctor.sh

clean:
	rm -rf bin

# EcoBPF build. `make check` must pass before every session commit.

GO      ?= go
CMD     := ./cmd/ecobpf
PKGS    := ./...
# Cross-build targets that must always compile (see CLAUDE.md).
TARGETS := linux/amd64 darwin/arm64 darwin/amd64

.PHONY: all check fmt fmt-check vet test build cross generate generate-docker doctor clean

all: build

check: fmt-check vet test cross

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

build:
	$(GO) build -o bin/ecobpf $(CMD)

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

SHELL := /bin/bash
export GOWORK := off

# Toolchain resolution priority (without mutating global Go defaults such as go1.25.6):
# 1) Explicit override: make GO=/path/to/go ... or make GO_ROOT=/path/to/sdk ...
# 2) Machine-local config: .goairix.local.mk (gitignored, sets GO_ROOT)
# 3) Local/stack private SDK: .go/go<ver>.<os>-<arch> or ../.go/go<ver>.<os>-<arch>
# 4) Fallback: system go with GOTOOLCHAIN=auto (uses go.mod version without downgrading newer Go)
-include .goairix.local.mk

GO_MIN_VERSION := $(shell [ -f go.mod ] && awk '/^go / {print $$2; exit}' go.mod)

ifneq ($(filter-out undefined default,$(origin GO)),)
  _GO_ROOT_RESOLVED := $(shell GOTOOLCHAIN=local "$(GO)" env GOROOT 2>/dev/null)
else
  ifneq ($(strip $(GO_ROOT)),)
    _GO_ROOT_RESOLVED := $(shell { [ -x "$(GO_ROOT)/bin/go" ] || [ -x "$(GO_ROOT)/bin/go.exe" ]; } && printf '%s' "$(GO_ROOT)")
  endif
  ifeq ($(strip $(_GO_ROOT_RESOLVED)),)
    ifneq ($(strip $(GO_MIN_VERSION)),)
      _STACK_GO_BIN := $(firstword $(wildcard .go/go$(GO_MIN_VERSION).*/bin/go .go/go$(GO_MIN_VERSION).*/bin/go.exe ../.go/go$(GO_MIN_VERSION).*/bin/go ../.go/go$(GO_MIN_VERSION).*/bin/go.exe))
      ifneq ($(strip $(_STACK_GO_BIN)),)
        _GO_ROOT_RESOLVED := $(patsubst %/bin/go,%,$(patsubst %/bin/go.exe,%,$(_STACK_GO_BIN)))
      endif
    endif
  endif
endif

ifneq ($(strip $(_GO_ROOT_RESOLVED)),)
  _GO_ROOT_ABS := $(abspath $(_GO_ROOT_RESOLVED))
  export GOROOT := $(_GO_ROOT_ABS)
  export PATH := $(_GO_ROOT_ABS)/bin:$(PATH)
  export GOTOOLCHAIN := local
  GO := $(_GO_ROOT_ABS)/bin/go
else
  GO ?= go
  export GOTOOLCHAIN := auto
endif

GOLANGCI_LINT_VERSION := v2.11.3

.PHONY: test test-race test-all vet lint build pack check-baseline check-app-drift sync-app go-version

go-version:
	@"$(GO)" version

test:
	"$(GO)" test ./internal/... ./cmd/...

test-race:
	"$(GO)" test -race ./internal/... ./cmd/...

test-all:
	"$(GO)" test -count=1 -timeout=60m ./...

vet:
	"$(GO)" vet ./...

lint:
	@set -euo pipefail; \
	ver=$$("$(GO)" env GOVERSION); \
	tool_bin="$(CURDIR)/.cache/tools/$$ver/bin"; \
	if [ ! -x "$$tool_bin/golangci-lint" ]; then \
		mkdir -p "$$tool_bin"; \
		GOBIN="$$tool_bin" "$(GO)" install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION); \
	fi; \
	"$$tool_bin/golangci-lint" run ./...

build:
	@mkdir -p dist
	"$(GO)" build -trimpath -o dist/goairix ./cmd/goairix

pack:
	@mkdir -p dist
	"$(GO)" run ./cmd/templatepack -o dist/goairix-templates.zip

check-baseline:
	"$(GO)" test -v ./internal/scaffold -run TestPinnedAppTree

check-app-drift:
	"$(GO)" run ./cmd/appsync

sync-app:
	"$(GO)" run ./cmd/appsync --sync

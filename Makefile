GO ?= go
GO_VERSION := $(shell awk '/^go / {print $$2; exit}' go.mod)
GOTOOLCHAIN ?= go$(GO_VERSION)
GOWORK := off
export GOTOOLCHAIN GOWORK

GOLANGCI_LINT_VERSION := v2.11.3
TOOL_BIN := $(CURDIR)/.cache/tools/go$(GO_VERSION)/bin
GOLANGCI_LINT := $(TOOL_BIN)/golangci-lint

.PHONY: test test-race test-all vet lint build pack check-baseline go-version

go-version:
	@$(GO) version

test:
	$(GO) test ./internal/... ./cmd/...

test-race:
	$(GO) test -race ./internal/... ./cmd/...

test-all:
	$(GO) test -count=1 -timeout=60m ./...

vet:
	$(GO) vet ./...

$(GOLANGCI_LINT):
	@mkdir -p $(TOOL_BIN)
	GOBIN=$(TOOL_BIN) $(GO) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

lint: $(GOLANGCI_LINT)
	$(GOLANGCI_LINT) run ./...

build:
	@mkdir -p dist
	$(GO) build -trimpath -o dist/goairix ./cmd/goairix

pack:
	@mkdir -p dist
	$(GO) run ./cmd/templatepack -o dist/goairix-templates.zip

check-baseline:
	$(GO) test -v ./internal/scaffold -run TestPinnedAppTree

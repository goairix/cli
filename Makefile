GO ?= go
GOWORK := off
export GOWORK

.PHONY: test test-race test-all vet lint build pack check-baseline

test:
	$(GO) test ./internal/... ./cmd/...

test-race:
	$(GO) test -race ./internal/... ./cmd/...

test-all:
	$(GO) test -count=1 -timeout=60m ./...

vet:
	$(GO) vet ./...

lint:
	golangci-lint run ./...

build:
	@mkdir -p dist
	$(GO) build -trimpath -o dist/goairix ./cmd/goairix

pack:
	@mkdir -p dist
	$(GO) run ./cmd/templatepack -o dist/goairix-templates.zip

check-baseline:
	$(GO) test -v ./internal/scaffold -run TestPinnedAppTree

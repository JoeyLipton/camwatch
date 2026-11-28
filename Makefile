BINARY  := camwatch
PREFIX  ?= $(HOME)/.local
GO      ?= go
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: all build test live lint vet fmt fmt-check install uninstall clean

all: lint test build

## build: build ./camwatch for this machine (static, no cgo)
build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(BINARY) .

## test: run the tests with the race detector (no PipeWire or devices needed)
test:
	$(GO) test -race ./...

## live: also talk to the running PipeWire daemon
live:
	CAMWATCH_LIVE=1 $(GO) test -count=1 -run Live -v ./internal/pw

## lint: gofmt, go vet, and staticcheck when it is installed
lint: fmt-check vet
	@if command -v staticcheck >/dev/null 2>&1; then staticcheck ./...; \
	else echo "staticcheck not installed; skipping (CI runs it)"; fi

vet:
	$(GO) vet ./...

fmt:
	gofmt -w .

fmt-check:
	@unformatted="$$(gofmt -l .)"; \
	if [ -n "$$unformatted" ]; then echo "needs gofmt:"; echo "$$unformatted"; exit 1; fi

## install: install camwatch and its man page under $(DESTDIR)$(PREFIX) (default ~/.local)
install: build
	install -Dm755 $(BINARY) $(DESTDIR)$(PREFIX)/bin/$(BINARY)
	install -Dm644 doc/camwatch.1 $(DESTDIR)$(PREFIX)/share/man/man1/camwatch.1

uninstall:
	rm -f $(DESTDIR)$(PREFIX)/bin/$(BINARY)
	rm -f $(DESTDIR)$(PREFIX)/share/man/man1/camwatch.1

clean:
	rm -f $(BINARY)

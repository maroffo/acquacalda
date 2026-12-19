# ABOUTME: Build and quality targets for acquacalda: formatting, vet, lint, unit/integration tests, end-to-end test, vulnerability scan
# ABOUTME: `make check` is the gate before every commit; `make test-e2e` builds the binary and runs it on a fixture

GO ?= go
BIN := bin/acquacalda
GOVULNCHECK ?= $(shell command -v govulncheck 2>/dev/null || echo $(shell go env GOPATH)/bin/govulncheck)

.PHONY: check fmt-check vet lint test test-e2e vuln build clean

check: fmt-check vet lint test

fmt-check:
	@unformatted=$$(gofmt -l $$(git ls-files '*.go' --cached --others --exclude-standard)); \
	if [ -n "$$unformatted" ]; then echo "gofmt needed:"; echo "$$unformatted"; exit 1; fi

vet:
	$(GO) vet ./...

lint:
	golangci-lint run ./...

test:
	$(GO) test -race ./...

test-e2e:
	$(GO) test -race -tags e2e ./e2e/...

vuln:
	$(GOVULNCHECK) ./...

build:
	$(GO) build -o $(BIN) ./cmd/acquacalda

clean:
	rm -rf bin

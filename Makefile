GOPLS := env GOWORK=off go tool -modfile=dev/tools/go.mod gopls

.PHONY: install build test fmt lint lint-go lint-gopls

install:
	go install ./cmd/pgxgen

build:
	go build -v ./cmd/pgxgen

test:
	go test -v ./...

fmt:
	gofumpt -l -w .

lint: lint-go lint-gopls

lint-go:
	golangci-lint run --fix=false ./...

# gopls checks such as writestring report diagnostics on stdout and exit zero.
lint-gopls:
	@diagnostics=$$(find . \( -name .git -o -name build -o -name vendor -o -name testdata \) -prune -o \
		-name '*.go' -exec $(GOPLS) check {} +) || exit 1; \
	if [ -n "$$diagnostics" ]; then printf '%s\n' "$$diagnostics"; exit 1; fi

TOOLS_MOD := dev/tools/go.mod
DEV_NULL := $(if $(filter Windows_NT,$(OS)),NUL,/dev/null)
GO_TOOL := env GOWORK=off go tool -modfile=$(TOOLS_MOD)
GOPLS := $(GO_TOOL) gopls

.PHONY: install build test fmt lint lint-go lint-gopls docs docs-check tools update-tools

install:
	go install ./cmd/pgxgen

build:
	go build -v ./cmd/pgxgen

test:
	go test -v ./...

fmt:
	$(GO_TOOL) gofumpt -l -w .

lint: lint-go lint-gopls

lint-go:
	golangci-lint run --fix=false ./...

# gopls checks such as writestring report diagnostics on stdout and exit zero.
lint-gopls:
	@diagnostics=$$(find . \( -name .git -o -name build -o -name vendor -o -name testdata \) -prune -o \
		-name '*.go' -exec $(GOPLS) check {} +) || exit 1; \
	if [ -n "$$diagnostics" ]; then printf '%s\n' "$$diagnostics"; exit 1; fi

tools:
	env GOWORK=off go -C dev/tools mod download
	env GOWORK=off go -C dev/tools build -o $(DEV_NULL) tool

update-tools:
	env GOWORK=off go -C dev/tools get tool
	env GOWORK=off go -C dev/tools mod tidy
	@$(MAKE) tools

docs: tools
	go run ./internal/docgen

docs-check:
	go run ./internal/docgen -check
	$(GO_TOOL) jv schemas/pgxgen-schema.json docs/examples/*.yaml

.PHONY: integration
ENGINES ?= sqlite
integration:
	bash dev/integration/run.sh $(ENGINES)

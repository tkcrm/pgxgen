## Go checks

Run `make lint` from the repository root. Use the existing
`golangci-lint` on `PATH`. Leave local installation to the developer
and keep CI on `version: latest`.

Upgrade gopls with
`go -C dev/tools get -tool golang.org/x/tools/gopls@<version>` followed by
`go -C dev/tools mod tidy`. Run `make lint` and `go test ./...` after upgrades.

# Working on pgxgen

This repository builds the Go CLI `github.com/tkcrm/pgxgen/cmd/pgxgen`.
It reads a v2 `pgxgen.yaml` and SQL migrations for PostgreSQL, MySQL or SQLite.
Run the commands below from the repository root. Check `git status -sb` and
the current diff first. Keep consumer projects and scratch output out of the
generator's own diff.

## Required workflow for every new feature

1. **Start with a GitHub issue in `tkcrm/pgxgen`.** Search existing issues with
   `gh issue list --search "<keywords>"`. Reuse the matching issue or create
   one with `gh issue create` before implementation. Describe the problem,
   expected behavior and acceptance criteria.
2. Branch from up-to-date `master`. **Name feature branches
   `feature/<issue-number>-<short-kebab-case-description>`.** Use the same
   pattern with `fix/` for bug fixes or `docs/` for documentation. Use the
   GitHub issue number without `#`. Create the linked branch with
   `gh issue develop 123 --base master --name feature/123-add-query-tags --checkout`
   and verify it with `gh issue develop 123 --list`.
3. **Submit every feature through a pull request targeting `master`.** Never
   push feature commits directly to `master`. Include `Closes #123` in the PR
   body, replacing 123 with the actual issue number. A branch name alone
   does not link the PR. Include tests, verification results and any migration
   steps. Verify the link with `gh pr view <number> --json closingIssuesReferences`.
4. Wait for CI to pass before merging. A merge and a release are separate
   actions. Follow the user's instructions about which actions to take.

## Start with the task

Read [README.md](README.md) for the public contract. The bundled
[pgxgen skill](skills/pgxgen/SKILL.md) covers user configuration and CRUD.
Use the [sqlc skill](skills/sqlc/SKILL.md) for query annotations and overrides.
Check examples against the actual CLI and the sqlc version in [go.mod](go.mod).
The skills are readable Markdown even without a skill manager. Use
`rg -n <symbol> internal` to trace callers and tests, and `go doc` to check
dependency APIs against the selected module versions.

| Task | Where to change it |
| --- | --- |
| CLI command, flags, help, validation, `init` or `example` | `cmd/pgxgen/main.go` starts `internal/cli/app.go`. Check the command registration in `NewApp` and its action. |
| YAML option or default | `internal/config/v2.go` defines types and path helpers. `loader.go` loads v2 and merges method defaults. `migrate.go` converts v1. Update `schemas/pgxgen-schema.json`, CLI examples, README and relevant `skills/pgxgen/references/` pages together. |
| Schema input or missing database object | Trace `internal/sqlparser/schemafiles.go` → engine parser → `internal/sqlparser/catalog/`. Directory input sorts SQL files and skips `*.down.sql`. PostgreSQL uses Oliphant, MySQL uses TiDB, SQLite uses ANTLR. |
| Generated query or SQL dialect | `internal/codegen/crud/generator.go` builds template data. Check `internal/engine/` and `internal/codegen/crud/templates/<engine>/*.sql.tmpl`. Custom templates take precedence over embedded defaults. |
| Go identifier, singularization, rename or collision | `internal/codegen/naming/` is shared by CRUD, constants, models and type mapping. Check `config.ParseTableKey` for schema-qualified names. |
| Go type, struct field, enum or tag | `internal/codegen/models/generator.go` and `internal/sqlparser/typemap/`. Check sqlc column overrides, sqlc type overrides, model overrides and engine mappings in that order. |
| sqlc output, import path or driver | `internal/codegen/sqlc/config.go` builds entries, `models.go` resolves model imports and query-side overrides, `generator.go` invokes sqlc. |
| Table and column constants | `internal/codegen/constants/generator.go` groups tables by output directory. `render.go` validates names and emits typed Go declarations. |
| Generation order, paths, writes or watch | `internal/codegen/orchestrator.go`, `result.go`, `writer.go` and `internal/watcher/`. Keep watch mode on the same generation path. |
| SQL formatting | Trace `internal/sqlfmt/sqlfmt.go` through `lexer/`, `parser/` and `formatters/`. Test comments, sqlc annotations and formatting twice. |
| Consolidated DDL | `internal/ddlgen/` consumes the catalog. The `schema` command currently emits PostgreSQL and SQLite DDL. |
| Installation, version or self-update | `scripts/install.sh`, `cmd/pgxgen/main.go`, `internal/updater/`, `internal/ver/` and `.goreleaser.yml`. Preserve the Homebrew guard and stage updates beside the executable for atomic rename. |

## Generation contracts

- Resolve relative project paths from the config directory. Test both shared
  directories (`queries_dir`, `output_dir`) and per-table directories
  (`queries_dir_prefix`, `output_dir_prefix`), including table overrides.
  Only methods listed on a table inherit settings from `defaults.crud.methods`.
- When editing CRUD, test placeholders, soft delete and empty filters across
  all three engines. Verify that an OR condition cannot bypass a primary key
  or soft-delete predicate. Built-in read templates use `TemplateData.ReadWhere`.
- Parse each schema once. Write CRUD, custom SQL and models before invoking
  sqlc. Collect constants across schemas and write each package once. Preserve
  deterministic ordering, original SQL names and handwritten files.
- Use `PrepareResult` and `WriteResults` for pgxgen output. A dry run previews
  file actions and skips sqlc. Run real generation in a scratch module to
  verify query compilation.
- pgxgen calls sqlc in-process through `github.com/sqlc-dev/sqlc/pkg/cli`.
  A standalone sqlc installation is unnecessary. To inspect the temporary
  `.pgxgen/sqlc.yaml`, set `sqlc.keep_generated_config: true` in a test config.
  Change the config builder to fix that file.
- With `models`, pgxgen owns the shared package. Keep its output directory
  distinct from query output. Use sqlc's `output_models_import` and
  `output_models_emit: false`. Avoid post-processing generated Go. Without
  `models`, sqlc emits local models.
- Preserve the public generated API. For example, `users.id` gives
  `TableUsers`, `ColumnUsersID` and `UsersColumns()`. Keep constants free of
  imports. Document intentional breaking changes and caller migrations.

## Tools and checks

Use the Go toolchain from `go.mod`. Run `go run ./cmd/pgxgen --help` to inspect
this checkout. `make build` builds the local binary. `make install` changes the
installed CLI. Format touched Go files with `gofumpt -w <files>`. The command `make fmt`
rewrites the whole tree.

Start with focused tests. Add a regression test that reproduces the failure
before applying a fix. Use `t.TempDir()` for generated projects and `t.Context()`
for subprocesses. Parser fixtures live in `internal/sqlparser/testdata/` and
migration sequences in `testdata/sql/migrations/`.

```sh
go test -count=1 ./internal/config ./internal/cli
go test -count=1 ./internal/sqlparser/... ./internal/ddlgen/...
go test -count=1 ./internal/codegen/...
go test -count=1 ./internal/codegen -run '^TestSharedModels$'
go test -count=1 ./internal/sqlfmt/...
go test -count=1 ./internal/updater ./internal/ver
```

`TestSharedModels` builds generated Go packages together in a temporary
module. Run it for sqlc upgrades, imports, renames, enums and overrides.
For a SQLite grammar change, edit the `.g4` files and run
`make -C internal/sqlparser/sqliteparser` with Java and curl available.
Review regenerated files together. Avoid hand-editing generated parser code.

For Go changes, follow [.github/workflows/go.yml](.github/workflows/go.yml).

```sh
go build ./...
go vet ./...
make lint
go test ./...
goreleaser check
```

- Run `go test -race ./...` for shared state or concurrency changes.
  Use `go fix -diff ./...` to preview Go modernizations.
- `make lint-go` uses the existing `golangci-lint` on `PATH` and
  `.golangci.yml`. Leave local installation to the developer. Keep CI on
  `version: latest`. `make lint-gopls` also catches editor diagnostics such
  as `writestring` even when gopls exits successfully. `make lint` runs both.
- Keep application dependencies in the root module. After changing them run
  `go mod tidy` and review both module files. Keep gopls in `dev/tools`.
  Upgrade it with `go -C dev/tools get -tool golang.org/x/tools/gopls@<version>`
  followed by `go -C dev/tools mod tidy`, `make lint` and `go test ./...`.

## CLI smoke test

This example uses a disposable SQLite project with shared models. It needs
no running database. Inspect the generated SQL and Go files in `$work`.

```sh
work=$(mktemp -d)
go -C "$work" mod init example.org/smoke
echo 'CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT NOT NULL);' > "$work/schema.sql"
cat > "$work/pgxgen.yaml" <<'YAML'
version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    models: {output_dir: models, package_name: models, sql_package: database/sql}
    sqlc:
      defaults: {sql_package: database/sql}
    defaults:
      queries_dir: queries
      output_dir: store
      constants: {include_column_names: true}
    tables:
      users:
        primary_column: id
        crud: {methods: {get: {}}}
YAML
go run ./cmd/pgxgen --config "$work/pgxgen.yaml" validate
go run ./cmd/pgxgen --config "$work/pgxgen.yaml" generate --dry-run
go run ./cmd/pgxgen --config "$work/pgxgen.yaml" generate
GOWORK=off go -C "$work" build ./...
```

## GitHub and releases

Use `git diff --check` and `git status --short` before handoff. Use
`gh pr checks <number> --watch` to follow PR checks.
After a merge, locate the push run with `gh run list --branch master --commit <sha>`
and verify it with `gh run watch <run-id> --exit-status`.

Only release when requested. Pushing a
`v*` tag or dispatching [Release](.github/workflows/release.yml) on `master`
publishes artifacts. GoReleaser supplies the version from the tag.

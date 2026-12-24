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

## Parallel work and review

- Assign one issue, one linked branch and one worktree to each change.
  Keep the main checkout on `master`. For example, from that checkout run
  `gh issue develop 123 --base master --name fix/123-filter-writes --checkout --worktree ../pgxgen-123`
  and verify the link with `gh issue develop 123 --list`. For an existing
  linked branch, fetch it and use `git worktree add` instead.
- Agree on file ownership and dependencies before starting. Run commands
  and generators in the assigned worktree. Serialize overlapping edits,
  including shared guides and their generated copies. Never copy another
  worktree's generated output or change a neighbor's checkout.
- The author reproduces the bug, adds tests, implements the change and
  reviews the final diff, including new files. Report the tests run and any
  gaps. A different reviewer checks the issue criteria and regressions
  read-only. Send confirmed defects back to the author and review fixes
  until no actionable findings remain.
- The lead reviews the final changes and verifies the checks below before
  publishing. Open one PR per issue. Merge one PR at a time after checking
  the reviewed head and compatibility with current `master`. If integration
  changes the patch, repeat review and checks on the updated head.
- After merging, verify CI for the exact push commit on `master` and confirm
  issue closure. Fast-forward the main checkout, verify that the issue
  worktree is clean and that its head matches the merged PR, then remove it
  with `git worktree remove`. Delete only the integrated local branch.
  Check remote auto-deletion and preserve any branch with later commits.
  Do not tag or publish a release as part of this workflow.

## Start with the task

Start with [README.md](README.md) and the relevant guide in [docs/](docs/). The bundled
[pgxgen skill](skills/pgxgen/SKILL.md) covers user configuration and CRUD.
Use the [sqlc skill](skills/sqlc/SKILL.md) for query annotations and overrides.
Check examples against the actual CLI and the sqlc version in [go.mod](go.mod).
The skills are readable Markdown even without a skill manager. Use
`rg -n <symbol> internal` to trace callers and tests, and `go doc` to check
dependency APIs against the selected module versions.

| Task | Where to change it |
| --- | --- |
| CLI command, flags, help, validation, `init` or `example` | `cmd/pgxgen/main.go` starts `internal/cli/app.go`. Check the command registration in `NewApp` and its action. |
| YAML option or default | `internal/config/v2.go` defines types and path helpers. `loader.go` loads v2 and merges method defaults. `migrate.go` converts v1. Update `schemas/pgxgen-schema.json`, the relevant guide and affected examples together. |
| Schema input or missing database object | Trace `internal/sqlparser/schemafiles.go` → engine parser → `internal/sqlparser/catalog/`. Directory input sorts SQL files and skips `*.down.sql`. PostgreSQL uses Oliphant, MySQL uses TiDB, SQLite uses ANTLR. |
| Generated query or SQL dialect | `internal/codegen/crud/generator.go` builds template data. Check `internal/engine/` and `internal/codegen/crud/templates/<engine>/*.sql.tmpl`. Custom templates take precedence over embedded defaults. |
| Go identifier, singularization, rename or collision | `internal/codegen/naming/` is shared by CRUD, constants, models and type mapping. Check `config.ParseTableKey` for schema-qualified names. |
| Go type, struct field, enum or tag | `internal/codegen/models/generator.go` and `internal/sqlparser/typemap/`. Check sqlc column overrides, sqlc type overrides, model overrides and engine mappings in that order. |
| sqlc output, import path or driver | `internal/codegen/sqlc/config.go` builds entries, `models.go` resolves model imports and query-side overrides, `generator.go` invokes sqlc. |
| Table and column constants | `internal/codegen/constants/generator.go` groups tables by output directory. `render.go` validates names and emits typed Go declarations. |
| Generation order, paths, writes or watch | `internal/codegen/plan.go` prepares every schema and package. `orchestrator.go` renders the plan, then `writer.go` publishes results. Keep `internal/watcher/` on the same generation path. |
| Write column inference | `internal/codegen/crud/write_columns.go` selects columns before placeholder allocation. Resolve table and default flags with `TableConfig.WriteColumnOptions`. Keep exclusions available to `explain`. |
| Query routing | `internal/codegen/sqlc/routes.go` resolves table inputs, `sqlc.packages` and custom queries. Use the files selected by `preflight.go` for actual destinations. |
| Read-only inspection | `internal/codegen/check.go` compares outputs and `explain.go` describes one configured table. Reuse the generation plan and `renderReadOnly`. Never write outputs or diagnostic snapshots from these commands. |
| SQL formatting | Trace `internal/sqlfmt/sqlfmt.go` through `lexer/`, `parser/` and `formatters/`. Test comments, sqlc annotations and formatting twice. |
| Consolidated DDL | `internal/ddlgen/` consumes the catalog. The `schema` command currently emits PostgreSQL and SQLite DDL. |
| Installation, version or self-update | `scripts/install.sh`, `cmd/pgxgen/main.go`, `internal/updater/`, `internal/ver/` and `.goreleaser.yml`. Preserve the Homebrew guard and stage updates beside the executable for atomic rename. |

## Documentation sources

Keep the README short. Put detailed user guidance in `docs/configuration.md`,
`docs/crud.md`, `docs/models.md` and `docs/cli.md`. These four guides also ship
with the pgxgen skill. Keep them readable outside the repository. Update
[docs/development.md](docs/development.md) for contributor workflows.

- Edit `internal/config/example/pgxgen.yaml.tmpl` and the engine defaults in
  `internal/config/example/example.go` for CLI and published example changes.
  Maintain the matching SQL migrations in `docs/examples/*.sql`.
- Run `make docs` to refresh `docs/examples/*.yaml` and
  `skills/pgxgen/references/*.md`. Include these outputs in the same change.
  Edit their sources instead of editing generated copies.
- Run `make docs-check` for a read-only comparison and JSON Schema validation.
  Run `go test -count=1 ./internal/docgen` to compare CLI output, validate,
  generate and compile the PostgreSQL, MySQL and SQLite examples.
- Put version-specific migration instructions in
  `.github/release-notes/<exact-tag>.md` before tagging. The release workflow
  prepends the matching guide to the generated changelog.

## Generation contracts

- Resolve relative project paths from the config directory. Test both shared
  directories (`queries_dir`, `output_dir`) and per-table directories
  (`queries_dir_prefix`, `output_dir_prefix`), including table overrides.
  Only methods listed on a table inherit settings from `defaults.crud.methods`.
- When editing CRUD, test placeholders, soft delete and empty filters across
  all three engines. Verify that an OR condition cannot bypass a primary key
  or soft-delete predicate. Built-in read templates use `TemplateData.ReadWhere`.
- For cursor pagination, keep both `find` pages in `buildMethods`. Use one
  template snapshot for the first page and its `After` continuation. Check
  the cursor predicate, parameter order, soft delete and source of the
  effective cursor settings in `explain`. Resolve Go filenames from sqlc's
  selected queries when aliases refer to the same SQL file.
- Check `infer_primary_key` and `infer_write_columns` independently.
  Verify explicit table opt-outs, generated columns, insert-only
  `skip_default_columns`, empty updates and empty batch inserts. Use
  `Column.IsNullable()` for SQL nullability, including SQLite primary keys.
- In `watch`, follow config replacements, custom templates and handwritten
  query sources. Keep generation serialized. Suppress the generator's own
  writes by identity and content, including changes during a run.
- Parse each schema once. Render CRUD, custom SQL and models in memory.
  Collect constants across schemas and write each package once. Run sqlc
  in a private workspace with the rendered queries and handwritten inputs.
  Preserve deterministic ordering, original SQL names and handwritten files.
- Use `PrepareResult` for every generated file, including sqlc output.
  Call `WriteResultsContext` once after all requested stages succeed so a
  write failure or cancellation can roll back earlier replacements. A dry
  run uses the read-only worker from `check` and the same ownership rules
  as generation. Compare previews with real generation in a scratch module.
- pgxgen runs its embedded `github.com/sqlc-dev/sqlc/pkg/cli` in a child
  process so sqlc errors cannot skip cleanup. A standalone installation is
  unnecessary. Set `sqlc.keep_generated_config: true` to inspect the snapshot
  at `.pgxgen/sqlc-<schema>-<digest>.yaml`.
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
installed CLI. Format touched Go files with
`env GOWORK=off go tool -modfile=dev/tools/go.mod gofumpt -w <files>`.
The command `make fmt` rewrites the whole tree.

Start with focused tests. Add a regression test that reproduces the failure
before applying a fix. Use `t.TempDir()` for generated projects and `t.Context()`
for subprocesses. Parser fixtures live in `internal/sqlparser/testdata/` and
migration sequences in `testdata/sql/migrations/`.

```sh
go test -count=1 ./internal/config ./internal/cli
go test -count=1 ./internal/sqlparser/... ./internal/ddlgen/...
go test -count=1 ./internal/codegen/...
go test -count=1 ./internal/codegen -run '^TestSharedModels$'
go test -count=2 ./internal/cli -run '^Test(Explain|WriteColumns|InferPrimaryKey)'
go test -count=2 ./internal/codegen -run '^Test(MixedQueryPackages|HandwrittenQueryPackages)'
go test -count=2 ./internal/codegen ./internal/codegen/crud -run '^TestCursor'
go test -race ./internal/watcher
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
make docs-check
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
  `go mod tidy` and review both module files.
- Pin Go development tools (gopls, gofumpt and jv) in `dev/tools/go.mod`.
  Use the Makefile targets, which run
  `env GOWORK=off go tool -modfile=dev/tools/go.mod <tool>` from the root.
  Do not install or use global copies. Different versions can change output.
- Add or update one tool with `go -C dev/tools get -tool <package>@<version>`,
  then `go -C dev/tools mod tidy` and `make tools`. Use `make update-tools`
  to upgrade all tools deliberately. Run `make docs` and the checks above.
  Review the tool module and generated changes separately.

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
go run ./cmd/pgxgen --config "$work/pgxgen.yaml" explain main.users
go run ./cmd/pgxgen --config "$work/pgxgen.yaml" generate --dry-run
go run ./cmd/pgxgen --config "$work/pgxgen.yaml" generate
go run ./cmd/pgxgen --config "$work/pgxgen.yaml" check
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

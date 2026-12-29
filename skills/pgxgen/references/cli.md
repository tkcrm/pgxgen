<!-- Generated from docs/cli.md by make docs. DO NOT EDIT. -->

# pgxgen CLI

Run `pgxgen --help` for the command list and `pgxgen <command> --help` for
flags. The global `--config` option defaults to `pgxgen.yaml`. Put it before
the command, for example `pgxgen --config db/pgxgen.yaml validate`.

## Create a config

```sh
pgxgen init
```

The interactive setup asks for the engine, paths, model generation and sqlc.
It refuses to overwrite an existing config. Add your tables and methods
before generation.

Alternatively, print an example to standard output. Redirecting to a file
overwrites it, so use a new path.

```sh
pgxgen example                         # PostgreSQL
pgxgen example --engine mysql
pgxgen example --engine sqlite > sqlite.yaml
```

## Explain a table

Use the configuration schema name followed by the table key. For example,
the SQLite example project uses `main` as its configuration schema.

```sh
pgxgen explain main.users
```

The report shows where values came from, including settings supplied by
`defaults` and settings overridden on the table. An excerpt from this example
shows the paths relative to the configuration directory.

```text
main.users (sqlite)
Schema  sql/migrations/sqlite [schema_dir]
Key     id [tables.users.primary_column]
Queries  sql/queries/sqlite/users/users_gen.sql [defaults.queries_dir_prefix]
Constants  internal/store/repos/users/constants_gen.go (package users) [defaults.output_dir_prefix]
  column names true [defaults.constants.include_column_names]
Go package  users in internal/store/repos/users [defaults.output_dir_prefix]
Go queries  internal/store/repos/users/users_gen.sql.go
Driver  database/sql [sqlc.defaults.sql_package], query_parameter_limit 1 [sqlc default]
```

For SQL namespaces, use `pgxgen explain main.shop.users` to select
`shop.users` in the configuration schema `main`. A short name works when
it selects exactly one configured table. Project schema names can contain
dots. The selector must identify a unique combination of project schema
and table. If a bare YAML key matches several catalog tables, qualify
that key in the configuration first. Unknown or ambiguous selectors exit
with an error.

The command prepares the project as a whole and shows the selected
table's rendered CRUD SQL, filters, skipped columns and output packages.
For writes, it shows the source of `infer_write_columns` and the columns
excluded by that rule. For inserts it also reports `skip_default_columns`.
Custom queries tied to the table show their SQL paths and the Go files
selected by sqlc routing. If multiple paths identify the same SQL file,
the Go path reflects the filename sqlc uses.

With `crud.methods.find.cursor`, the report shows the first page and its `After`
continuation. Both pages use the cursor order and page limit. Only the
continuation adds the cursor predicate. The report identifies the table
or default setting that supplies the cursor.

For a custom CRUD template, it lists the template path and labels the
method name and filters as inputs. Read the rendered SQL for the actual
query name and predicates. The command leaves generated files, ownership
history and diagnostic snapshots untouched.

SQL-only projects show SQL types. With shared `models`, pgxgen reads the
generated fields in memory, identifies type and tag overrides and previews
query paths without running sqlc. With local sqlc models, pgxgen compiles
the project in the same external temporary workspace used by `check` and
reads the emitted Go types and tags. It lists schema-wide override inputs
separately because sqlc does not report which rule produced each field.
A compilation failure stops the report.

## Check generated files in CI

Run `pgxgen check` after checking out the project. For example, a CI job
with pgxgen and the project's Go dependencies available can run both steps.

```sh
pgxgen --config db/pgxgen.yaml check && go build ./...
```

The check runs full generation for every schema, including embedded sqlc.
It compares CRUD and custom SQL, models, query packages and constants with
the files on disk. It exits zero when they match. Drift returns a nonzero
exit status and lists each `missing`, `modified` or `obsolete` file in path
order, relative to the configuration directory. Paths on another Windows
volume remain absolute. Configuration or compiler errors return nonzero
and report the cause. A failed check prints no partial list.

With `defaults.crud.auto_clean: true`, commit the ownership manifest with the
generated files. The check compares that manifest and uses the same ownership
rules as generation to identify obsolete outputs. It leaves unrelated files
alone. If a managed file was edited, review the changes before regenerating.
Generation refuses to overwrite those edits. Only active cleanup history
identifies obsolete files. Other checks cover the current outputs.

The check leaves the project untouched. It runs sqlc in the system temporary
directory, which must be outside the configuration directory. If sqlc
cannot safely expand the temporary path, choose a `TMPDIR` without glob
characters. The check ignores diagnostic sqlc snapshots even with
`keep_generated_config: true`. The Go build is a separate CI step.

## Validate and generate

```sh
pgxgen validate
pgxgen generate --dry-run
pgxgen generate --debug
```

Before any writes, `validate`, `check`, `generate` and `watch` verify every
schema. They check configured tables, primary columns, soft-delete columns
and write filters after applying defaults. A missing reference in the last schema stops
the run before the first schema writes output.

Validation checks all configured stages. Generation subcommands check the
requirements for their selected stage. For example, `generate crud` needs
a query directory for each table with enabled methods. It can run without a
Go module or a Go output directory. With `sqlc` enabled, full generation needs
a query path and a Go output directory for each configured table. For
handwritten SQL alone, `queries_dir` can also name a file or glob. Each
source must contain SQL or receive a query from CRUD or `custom_queries`
before sqlc runs. With automatic cleanup enabled,
a previously managed source can become empty when its last generated
query is removed. Output directories may be created during generation.

CRUD checks include method names, skipped columns, keys in `column_values`,
and simple column references in `where`, `order.by` and `returning`. SQL
expressions such as `lower(email)` are left to the SQL compiler. The
built-in update template requires at least one column after `skip_columns`.

Validation checks the shared model import path without compiling queries.
For sqlc projects, keep `*`, `?` and `[` out of the absolute configuration
directory path. They can cause a glob to select SQL from a different project.

Use `--dry-run` to preview the selected stages without changing the project.
A full preview resolves model imports and compiles queries with sqlc in the
same temporary workspace as `check`. It skips diagnostic snapshots. Planned
changes alone exit successfully. Use `check` to fail CI on drift.
Use `--debug` for timing.

| Command | Result |
| --- | --- |
| `pgxgen generate` or `pgxgen generate all` | Run every configured stage, including embedded sqlc |
| `pgxgen generate crud` | Write CRUD and custom query SQL |
| `pgxgen generate models` | Write the Go models defined by `models` |
| `pgxgen generate constants` | Write typed SQL names |

Use at most one stage per command. Unknown stages and extra arguments
stop generation before pgxgen reads the configuration. To run sqlc, use
`pgxgen generate` or `pgxgen generate all`.

pgxgen reads each schema once and prepares queries, models and constants
in memory. It collects constants across schemas sharing an output directory.
For full generation, sqlc compiles the new queries together with handwritten
SQL in a private workspace. pgxgen waits for every schema to succeed before
publishing any generated SQL or Go files. Unchanged files keep their timestamps.

With `defaults.crud.auto_clean: true`, the preview includes changes to the
ownership manifest and marks obsolete tracked files with `---`. It enforces
the same protections against overwriting edited files as generation.
The first successful run records outputs without deleting legacy files.
Back up existing projects and move only known generated outputs aside
before enabling cleanup. Even identical untracked files at output paths
block generation. Leave handwritten files in place.

Before replacing files, pgxgen prepares new content and backups in private
`.pgxgen-write-*` directories beside the destinations. Each file is replaced
separately. Press Ctrl+C to cancel any generation command, including
`generate crud`, `generate models` and `generate constants`. If publication
has started, cancellation or a write failure rolls back changes in reverse
order, including the ownership manifest. Wait for cleanup before retrying.
Avoid concurrent edits or running two generators in the same project.
If a detected edit prevents rollback, pgxgen keeps the backup and reports
its path.

A forced termination or power loss can interrupt these steps. After stopping
all generators, compare files in each remaining `.pgxgen-write-*/before/`
with their counterparts in the parent output directory. Restore affected
files from these copies or version control, check for newly created files,
then rerun generation. Remove leftover temporary directories only after
verifying the project.

| File | Location |
| --- | --- |
| `<table>_gen.sql`, `custom_<name>_gen.sql` | Resolved query directory |
| `models.go` or `models.output_file_name` | `models.output_dir` |
| Temporary sqlc config | `.pgxgen/sqlc-run-*.yaml` beside the config, removed after the run |
| Optional ownership manifest | `.pgxgen/outputs-<config-id>.json` under `auto_clean_root` (defaults to the config directory) with `defaults.crud.auto_clean: true` |
| Optional sqlc snapshot | `.pgxgen/sqlc-<schema>-<digest>.yaml` with `sqlc.keep_generated_config: true` |
| `db.go`, `*.sql.go`, optional `querier.go` | Resolved Go output directory |
| `constants_gen.go` | Resolved Go output directory |

Run `pgxgen watch` to regenerate after changes to the configuration,
schemas, CRUD templates or handwritten SQL. To watch a project from another
directory, run
`pgxgen --config /path/to/project/pgxgen.yaml watch`. Relative paths in the
YAML start at the configuration directory.

Watch detects edits and atomic replacements of the selected YAML file.
After a valid save, it updates the watched paths and regenerates.
If it cannot read or validate the replacement or register the new paths,
it reports the error and keeps watching with the last valid configuration.
Fix the YAML and save it again to retry. A missing required input at startup
still stops the command.

For a single `schema_dir` file, watch reacts to edits and atomic replacements
of that file. For a directory, watch tracks its immediate `.sql` files,
ignoring case and excluding `.down.sql`. Shared directories are watched
once. When you replace a migration directory or point its symlink to a
different directory, watch follows the new directory and regenerates.

For each enabled CRUD method, watch checks the corresponding override in
`templates.crud_dir/<engine>/<method>.sql.tmpl`, including `soft_delete` for
a configured soft delete. Creating a template in a new or existing directory,
editing it and replacing it atomically all trigger generation. Removing the
override restores the embedded template.

When sqlc is enabled, watch tracks the files, directories and globs in
`sqlc.packages[].queries` and each table’s resolved `queries_dir`. Without
those routes, a fixed `defaults.queries_dir` and `defaults.output_dir` let
watch pick up the first handwritten query even in a new directory.
An inferred path for a generated custom query does not include its neighbors.

Watch detects additions, edits, replacements and removals. A directory
selects immediate files with a lowercase `.sql` suffix, excluding dotfiles
and `.down.sql` files. Handwritten files ending in `_gen.sql` count too.
Migrations, queries and templates must be regular files or symlinks to
regular files. Watch checks for new paths and changed link targets every
500 ms. SQL written or removed by the current run, generated Go files and
temporary sqlc configuration files do not trigger another run.

Watch waits for 500 ms without changes before regenerating. Only one run
can be active. Changes during a run trigger one follow-up after both the
run and the quiet period end. If generation fails, watch reports the error
and retries on the next change.

Ctrl+C drops pending changes, cancels the active run and waits for cleanup.
The sqlc subprocess can be interrupted. In-process work such as parsing one
schema or rendering its models finishes before the next cancellation check.

## Inspect migrations

The standalone `schema` command prints consolidated DDL for PostgreSQL
(default) or SQLite. It accepts one SQL file or a migration directory.
Directory input skips down migrations.

```sh
pgxgen schema sql/migrations/postgresql > schema.sql
pgxgen schema --engine sqlite sql/migrations/sqlite
```

For PostgreSQL, `schema` preserves both identity modes, `GENERATED ALWAYS`
and `GENERATED BY DEFAULT`. It keeps sequence names, bounds, increments,
cache and cycle settings. The consolidated table reflects
`ADD GENERATED … AS IDENTITY`, `SET GENERATED` and `DROP IDENTITY`.
When a serial column becomes an identity, the output uses the underlying
integer type. Sequence and type changes follow the table definition in
migration order for each identity column. `SET START` changes the value for
a future restart, while `RESTART` affects the next generated value.

The output describes DDL. It does not copy live sequence counters or replay
standalone `ALTER SEQUENCE` statements. Unsupported identity options such
as `OWNED BY` produce a parsing error. Keep identity columns in CRUD
`skip_columns` when PostgreSQL should assign the value.

## Format SQL

The standalone `fmt` command accepts a file or recursively scans a directory.
It follows a directory symlink passed as the target and skips nested directory
symlinks. It prompts before writing. Select `postgresql` (default), `mysql` or `sqlite`
with `--engine` or `-e`.

```sh
pgxgen fmt sql/queries
pgxgen fmt --engine mysql --check sql/queries/mysql
pgxgen fmt --dry-run sql
pgxgen fmt --yes sql/queries
```

Use `--check` (`-c`) in CI. It exits with status 1 if a file needs formatting
and 0 if every file passes. `--dry-run` previews changes and accepts formatting
differences. Combine `--check --dry-run` to preview changes and fail on
differences. Both flags prevent writes, even with `--yes` (`-y`), which skips
the confirmation prompt in write mode.

Every mode exits with status 1 if a file cannot be read or formatted safely.
For example, an unterminated string or an unsupported statement such as
`VACUUM;` causes an error. The formatter checks only the syntax it needs for
formatting. It does not validate SQL against a database. The command reports
the affected paths before prompting or writing any files. Write errors also
return status 1 and can leave earlier files updated.

## Migrate a v1 config

Every v0.6.x release supports `pgxgen migrate`. No final converter version
or removal date is planned. Retirement would require a separate announcement.
Maintaining the v1 mappings and regression tests lets older projects upgrade
directly, while `validate`, `check`, `generate` and `watch` use only v2.

Choose an unused filename beside the original config for the preview.

```sh
pgxgen migrate --sqlc-config sqlc.yaml > new.yaml
pgxgen --config new.yaml validate
```

Preview writes one v2 YAML document to standard output. Diagnostics go to
standard error. Keeping both files together preserves relative paths.
Shell redirection truncates the destination before pgxgen runs.

Compare the preview with the v1 file. The converter skips legacy sections
such as `gen_models`, `gen_keystone_models` and `gen_typescript_from_structs`.
It also ignores `sqlc[].models.replace_sqlc_nullable_types`. Review your
model customizations and nullable types. Try generation in a copy of your
project and check the generated API before switching.

After reviewing the preview, migrate the original file. The command reads
v1 again, so apply any manual adjustments to the new v2 file before generation.

```sh
pgxgen migrate --in-place --sqlc-config sqlc.yaml
pgxgen validate
pgxgen generate
```

For both modes, provide a
single v1 document with at least one entry in `sqlc` or `generate.models`.
Each entry needs a `schema_dir`. Older files can omit `version`.

Migration derives project schema names from directory names. Both
`a/migrations` and `b/migrations` normally suggest `main`. The first
keeps `main`, and the next gets `main_2` or the next available suffix.
Names from other directories are reserved first. Review these names
before enabling cleanup or using them in `pgxgen explain`.

Without `--sqlc-config`, pgxgen looks for `sqlc.yaml` next to the pgxgen
config. A missing default file is optional. An explicit path must be nonempty
and readable. Relative paths inside each YAML file use that file's directory.

Migration matches each `schema_dir` to a sqlc v2 `schema`. Each sqlc query
directory needs a table in v1, even for handwritten SQL. Add a table with
an `output_dir` and no CRUD methods for handwritten queries. If several sqlc
entries use one schema, set each table's v1 `crud.tables.<table>.output_dir`
to the matching `queries` directory. Entries for the same schema must agree
on the engine, Go defaults and overrides. Separate output packages can have
different `query_parameter_limit` values. Migration stops before backup on
ambiguous matches and unsupported sqlc settings, such as a Go package
name different from its output directory name.

Use `--in-place` on the original file. If you use a symlink, pass the path
to its target. pgxgen checks the converted settings, saves the exact v1 bytes
as `pgxgen.yaml.v1.bak`, then replaces the original with a temporary file
from the same directory. With `--config`, the backup uses the selected file's
path plus `.v1.bak`. A repeat run reports version 2 and leaves both files
untouched. An existing backup always blocks in-place migration.

### Recover the v1 project

If replacement fails, the original and the completed backup remain. Compare
them and move the backup to a safe location before retrying. To roll back a
successful migration, save any v2 edits elsewhere and restore the original.

```sh
cp pgxgen.yaml.v1.bak pgxgen.yaml
cmp pgxgen.yaml.v1.bak pgxgen.yaml
```

The backup covers only the pgxgen config. Keep your old sqlc config and
restore any generated files separately from version control. To generate
from v1 again, use your previous toolchain. See the
[release notes](https://github.com/tkcrm/pgxgen/releases) for API changes.

## Version and updates

Use `pgxgen version` to inspect the installed version. For Homebrew installs,
run `brew upgrade pgxgen`. The built-in updater refuses Homebrew-managed
installations, including links to the Homebrew Cellar.

For a standalone installation, run `pgxgen update`. The command prints the
resolved path of the running executable. A renamed binary keeps its local
name. If you launch it through a symlink, pgxgen replaces the file at the
end of the link and keeps the link itself. It stages the new binary beside
that file and checks the destination again before renaming it. If the
replacement fails, the previous executable stays in place.

From a source checkout on macOS or Linux, `scripts/install.sh` downloads the
latest release using `curl`, `jq`, `gzip`, `tar` and either `sha256sum` or
`shasum`. It defaults to `/usr/local/bin`.
Set `PGXGEN_INSTALL_DIR` to an existing absolute directory you can write to
for a local installation without `sudo`.

```sh
mkdir -p "$HOME/.local/bin"
PGXGEN_INSTALL_DIR="$HOME/.local/bin" bash scripts/install.sh
"$HOME/.local/bin/pgxgen" version
```

The installer stages the executable in the destination directory, then
renames it into place. It refuses to replace a symlink. A failed download,
extraction or replacement leaves your previous executable in place.

### Verify release downloads

Before extracting an archive, both `pgxgen update` and `scripts/install.sh`
compare its SHA-256 with the entry for its exact filename in the same
release's `checksums.txt`. This checks integrity against the published file.
It cannot authenticate the publisher if both files have been replaced.

Both commands stop if the list is missing, malformed, contains duplicate
names or lacks the requested archive. This applies to older releases too.
On a mismatch, keep your existing binary and retry the download. If the
problem persists, check the archive and checksum filenames on the
[release page](https://github.com/tkcrm/pgxgen/releases) and report the tag
and platform. For an older release without checksums, build from a trusted
source checkout instead.

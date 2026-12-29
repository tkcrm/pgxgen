<!-- Generated from docs/configuration.md by make docs. DO NOT EDIT. -->

# Configuring pgxgen

Start with `pgxgen init` for an existing project or print a working example
with `pgxgen example --engine sqlite`. The engine can also be `postgresql`
(the default) or `mysql`. Use one v2 `pgxgen.yaml` for all schemas.

## Run a published example

Download the matching YAML and SQL files from the examples table in the
pgxgen README. In a new directory, save the YAML as `pgxgen.yaml` and the SQL
as `sql/migrations/<engine>/001_users.sql`. Use the engine name exactly as it
appears in the YAML. To try SQLite, start with both files in an empty directory.

```sh
go mod init example.org/shop
mkdir -p sql/migrations/sqlite
cp sqlite.sql sql/migrations/sqlite/001_users.sql
cp sqlite.yaml pgxgen.yaml
pgxgen validate
pgxgen generate
go mod tidy
go build ./...
```

You can inspect the generated `users` queries in `sql/queries/sqlite/users/`,
the shared model in `internal/models/` and the Go repository in
`internal/store/repos/users/`. Generation reads files and needs no live database.

## File structure

The [JSON Schema](https://github.com/tkcrm/pgxgen/blob/master/schemas/pgxgen-schema.json)
lists fields and accepted values. The examples include a YAML language server
directive for editor completion. A minimal schema definition looks like this.

```yaml
# yaml-language-server: $schema=https://raw.githubusercontent.com/tkcrm/pgxgen/master/schemas/pgxgen-schema.json
version: "2"
schemas:
  - name: main
    engine: postgresql
    schema_dir: sql/migrations/postgresql
```

Use one YAML document per file. Starting with v0.6.0, `validate`, `generate`
(including `--dry-run`) and `watch` reject unknown options before generation.
For example, if the error points to `schemas[0].tables.users.primary_colum`,
change the key to `primary_column` in the first schema and rerun
`pgxgen validate`. Table names, column names in `where` and `column_values`,
and keys in `sqlc.overrides.rename` still come from your project.

Each entry in `schemas` has its own engine, inputs and output settings.
Resolve relative paths from the directory containing `pgxgen.yaml`.
`schema_dir` accepts a file or directory. Directory input reads SQL files in
lexicographic order and skips `*.down.sql`. Extension matching ignores case,
so `001.SQL` is included. Use sortable migration names.

The remaining snippets show sections of one schema unless marked otherwise.

## Read Goose migrations

For PostgreSQL, MySQL and SQLite, pgxgen reads the forward section of a
combined Goose migration. Plain SQL files and separate up and down files
can share the same directory. The next file can alter a table created by
the preceding file.

```sql
-- +goose Up
CREATE TABLE users (id INTEGER PRIMARY KEY);

-- +goose Down
DROP TABLE users;
```

Put each directive on its own line using the spelling shown. Indentation
is allowed. Use one `-- +goose Up` before any SQL and at most one
`-- +goose Down` after it. You can place `-- +goose NO TRANSACTION` once
before Up. Pair `-- +goose StatementBegin` and `-- +goose StatementEnd`
within the same section. Blocks cannot nest. pgxgen reads the statements
as SQL for the selected engine and never executes them. Leave quotes and
block comments balanced in both sections. Unsupported directives such as
`ENVSUB ON` and misplaced markers produce a file and line error.

Text inside quoted values, identifiers, PostgreSQL dollar quotes and
block comments does not split the migration. The embedded sqlc compiler
checks for `-- +goose Down` at the start of a line even inside a string.
pgxgen prepares private copies of all migrations for sqlc, including plain
SQL files. It preserves the resolved file order, treats characters such as
`[` in migration paths literally and copies only the forward section of
Goose migrations. In sqlc diagnostics, each copy has a one-based index
and the original filename when it fits. pgxgen adds a lowercase `.sql`
suffix when required by sqlc.

pgxgen can re-express multiline defaults, simple inserts and PostgreSQL
function bodies there while preserving values and line numbers. If a
marker could affect a generated name or enum value, generation stops
with the source file and line. Rephrase the literal before retrying.
Your migration files, consolidated DDL and saved sqlc configuration
retain the original values and project paths.

## Choose a repository layout

For a package per table, set both prefixes.

```yaml
defaults:
  queries_dir_prefix: sql/queries
  output_dir_prefix: internal/store/repos
  package_prefix: repo_
```

For `users`, SQL goes to `sql/queries/users` and Go to
`internal/store/repos/repo_users`. The optional `package_prefix` and
`package_suffix` affect Go output only.

For one shared package, replace those settings with fixed paths.

```yaml
defaults:
  queries_dir: sql/queries
  output_dir: internal/store
```

Use distinct method names within a shared package. A table's `queries_dir`
and `output_dir` override the corresponding defaults.

Each generated file needs a distinct destination. Before writing, pgxgen
checks the selected generators across all schemas, resolving relative paths,
`..` components and existing symbolic links. It also detects existing output
files linked to one another with hard links. A conflict reports the path and
both generators. Use `pgxgen validate` to check all stages or
`pgxgen generate --dry-run` to preview file changes.

Tables in one schema can share a sqlc package. Give each schema its own sqlc
output directory and keep model packages separate from sqlc packages.
Within a sqlc directory, reserve `*.sql.go`, `batch.go` and `copyfrom.go` for
sqlc, even when the current queries do not use them.

Constants from multiple schemas can share an output directory. pgxgen
combines them into one `constants_gen.go` and checks their Go names.
If models share that directory, keep the default `models.go` or set
`models.output_file_name` to another unused filename.

## Enable methods on tables

```yaml
defaults:
  queries_dir_prefix: sql/queries
  output_dir_prefix: internal/store/repos
  crud:
    methods:
      create:
        skip_columns: [id]
  constants:
    include_column_names: true
tables:
  users:
    primary_column: id
    crud:
      methods:
        create: {}
        get: { name: GetByID }
  posts:
    primary_column: id
    crud:
      methods:
        get: {}
```

Only `users` gets a create method. An empty object enables a method and
inherits its configured defaults. Table-level `where` and `column_values`
replace the entire inherited map. Setting `limit: false` or `returning: ""`
does not clear an inherited limit or returning clause. Set these options
only on the tables that need them if they vary across tables.

**Specify a key or an explicit filter for updates and deletes.**
Keep `primary_column: id` for existing single-column queries. For a composite
key, set `primary_columns: [user_id, role_id]` on the table. The list must
contain distinct, nonblank column names in parameter order. Use only one of
the two settings. The list excludes every key from update assignments.
The CRUD guide includes a join table example under **Composite keys**.

To read the declared primary key from migrations, set
`tables.<table>.infer_primary_key: true` or enable
`defaults.crud.infer_primary_key: true` for the schema. The default is
`false`. An explicit key takes priority. A table-level `false` opts out of
an inherited setting for filter-only methods. Inferred columns behave like
`primary_columns`. Check the resolved order with `pgxgen validate` before
regenerating. See **Use the declared primary key** in the CRUD guide.

Enable `infer_write_columns: true` under `defaults.crud` or on a table to
exclude database-assigned and computed values from inserts and updates.
Updates also exclude declared and configured key columns. Set
`skip_default_columns: true` separately to leave ordinary defaults to the
database during insert. Both settings default to `false`. Table settings
override the corresponding schema defaults independently. See **Infer write
columns** in the CRUD guide for permitted overrides and batch behavior.

pgxgen rejects unfiltered writes, including soft deletes, after merging
defaults. To authorize a write to every row, set `allow_all_rows: true` on
the individual table's `update` or `delete` method. The option is unavailable
in `defaults`.

For a PostgreSQL table outside the default schema, use a key like
`shop.orders`. Create the schema in the migrations before creating its tables.
SQL retains the qualified name. Per-table paths use `shop_orders`, while
the Go names include `ShopOrder`, `GetShopOrder` and `TableShopOrders`.
This keeps `orders` and `shop.orders` distinct.

## Models and sqlc

Enable `models` for shared Go types. Use a separate output directory for queries.
Enable `sqlc` to compile SQL into Go. Both sections are optional.

```yaml
models:
  output_dir: internal/models
  package_name: models
  sql_package: pgx/v5
  emit_json_tags: true
sqlc:
  defaults:
    sql_package: pgx/v5
    emit_interface: true
    emit_empty_slices: true
    query_parameter_limit: 3
  overrides:
    rename: { api_key: APIKey }
    columns:
      - column: users.email
        go_struct_tag: 'validate:"required,email"'
```

Use `database/sql` for MySQL and SQLite. For PostgreSQL keep the driver
consistent in both sections. A table can override the parameter limit with
`tables.users.sqlc.query_parameter_limit`.

During generation and watch, sqlc uses a private temporary YAML file under
`.pgxgen/` beside the project config. The `.pgxgen/stage-*/` directory holds
the generated SQL inputs and sqlc output. Module discovery, templates and
model imports still use the original project paths. pgxgen removes the
temporary YAML and workspace on success or failure and preserves existing
files, including `.pgxgen/sqlc.yaml` and your templates. Pressing Ctrl+C
during `generate`, `generate all` or `watch` cancels the sqlc subprocess
and waits for cleanup.
A forced process termination can leave temporary files behind.

Both `generate --dry-run` and `check` run sqlc in a temporary directory
outside the project and never save diagnostic snapshots.

For generation and watch, set `sqlc.keep_generated_config: true` to save a
snapshot before sqlc runs, including when compilation fails. The snapshot
uses the final project paths. After a failed run, those paths may still
contain the previous generation. This independent copy requires a
filesystem that supports hard links. pgxgen prints the path
`.pgxgen/sqlc-<schema>-<digest>.yaml`. The label keeps up to 48 characters,
replacing everything except ASCII letters, digits and hyphens with underscores.
The digest identifies the full schema name and config contents. Repeated runs
reuse identical snapshots. Changed settings create a new file, so you can
delete old snapshots after inspection. An edited snapshot or a symlink at
the chosen path stops generation without replacing it.

### Generate Go from handwritten SQL

A schema can compile queries without a `tables` section. To move from a
separate sqlc v2 file, copy its `schema` path into `schema_dir`, its
`queries` paths into a list and `gen.go.out` into `output_dir`. Put common
Go settings under `sqlc.defaults`. For example, given migrations that
create `users(id, email)` and named SQL queries in both input directories,
use this complete project configuration.

```yaml
version: "2"
schemas:
  - name: app
    engine: sqlite
    schema_dir: sql/migrations
    sqlc:
      defaults: {sql_package: database/sql, emit_interface: true}
      packages:
        - queries: [sql/a, sql/b]
          output_dir: store
          query_parameter_limit: 2
    custom_queries:
      - name: ListUserEmails
        type: many
        output_dir: sql/a
        sql: SELECT email FROM users ORDER BY email;
```

End each query with a semicolon so the same SQL works with PostgreSQL,
MySQL and SQLite. Run `pgxgen generate` and `go build ./...` from the
module root. Removing
`custom_queries` leaves the handwritten methods. Add `models` as usual to
share model types between packages.

Each `sqlc.packages[].queries` entry can name a file, a directory of
immediate `.sql` files or a quoted glob such as `"sql/*/*.sql"`. Sources
must contain existing or planned SQL, except when cleanup retires their
last managed file. Overlapping sources in the same package use each file
once. Tables and package entries targeting the same Go directory share
one query namespace and must agree on the effective
`query_parameter_limit`. The default is 1. A query source cannot feed
two different packages in one schema.

sqlc derives Go filenames from the SQL filenames. Go ignores files
starting with `_`, so rename handwritten inputs such as `_users.sql`
to `users.sql`. If a table named `_users` produces `_users_gen.sql`,
qualify the table key where supported. For example, SQLite's
`main._users` produces `main__users_gen.sql.go`. Check generated method
names after changing a table key. SQL-only generation is unaffected.

Within one Go package, avoid filenames that differ only in case, even
across directories. For example, rename `b/Users.sql` to `b/reports.sql`
if the package already reads `a/users.sql`. Identical filenames such as
`a/users.sql` and `b/users.sql` are allowed. sqlc combines their methods
in a single file. Separate Go packages can reuse names independently.

## Custom SQL and templates

For a custom query, set `table` to use the table's resolved query directory.
An explicit `output_dir` takes precedence and refers to **SQL output**.
Omit `sqlc` to keep custom queries as SQL files only. Running
`pgxgen generate crud` also writes SQL without compiling Go.

```yaml
custom_queries:
  - name: ListUserEmails
    table: users
    type: many
    sql: |
      SELECT email FROM users ORDER BY email;
```

When sqlc is enabled, pgxgen routes each generated custom file as follows.

1. A matching table source or `sqlc.packages` source determines its Go
   package. Without tables or explicit packages, a fixed
   `defaults.queries_dir` and `defaults.output_dir` pair also includes
   handwritten SQL from that directory. The directory can be empty or
   absent if the custom file lives elsewhere.
2. If no source matches and there is exactly one Go destination, pgxgen
   adds only the generated file. Other SQL files beside it stay outside
   the package. With no declared sources, a fixed `defaults.output_dir`
   suffices. A custom query using `table` without an explicit SQL path
   can also use the per-table directory prefixes.
3. If no destination exists, more than one matches, or several packages
   exist and none matches, generation stops. Add the intended source to
   `sqlc.packages` or adjust the paths to leave one match.

To override a CRUD template, add a top-level `templates` section beside
`schemas`. Paths can be absolute or relative to the config directory.

```yaml
templates:
  crud_dir: .pgxgen/templates/crud
```

Place overrides at `<crud_dir>/<engine>/<method>.sql.tmpl`. For example,
`postgresql/get.sql.tmpl` replaces the built-in PostgreSQL get template.
Missing files fall back to embedded templates. Use `{{ .ReadWhere }}` in read
templates to include the soft-delete condition.

### Removing `templates.models_dir` from v2 files

Starting with v0.6.0, strict loading rejects `templates.models_dir` even if
the value is empty. Delete that key and keep `templates.crud_dir` if you use
custom SQL templates. If the section is now empty, remove `templates` too.
Keep `version: "2"` and run `pgxgen validate`. The `migrate` command is for v1.

pgxgen has always generated Go models directly without reading this directory.
Removing the option leaves model output unchanged. To customize models,
set `models.output_dir` and `models.package_name` under the schema, use
`sqlc.overrides.rename` for Go names, `models.type_overrides` for types and
`models.custom_tags` for additional struct tags.

## Clean obsolete generated files

Cleanup is off by default. In earlier versions `defaults.crud.auto_clean`
had no effect. To try it, set the flag on the schema and run
`pgxgen generate --dry-run` before a real generation or starting watch mode.

```yaml
defaults:
  crud:
    auto_clean: true
```

By default, all tracked SQL and Go files must be under the directory
containing `pgxgen.yaml`. If the config lives in `sql/` and Go packages
live in a sibling `internal/` directory, set `auto_clean_root` at the top
level. This example uses the project directory as the cleanup boundary.

```yaml
# yaml-language-server: $schema=https://raw.githubusercontent.com/tkcrm/pgxgen/master/schemas/pgxgen-schema.json
version: "2"
auto_clean_root: ..
schemas:
  - name: main
    engine: sqlite
    schema_dir: migrations
    sqlc: {defaults: {sql_package: database/sql}}
    defaults:
      queries_dir_prefix: queries
      output_dir_prefix: ../internal/store/repos
      crud: {auto_clean: true}
    tables:
      users: {primary_column: id, crud: {methods: {get: {}}}}
```

Use `.` (the default) or a chain of parent directories such as `..` or
`../..`. Choose the narrowest directory containing the config and all
tracked outputs. Absolute paths, the filesystem root and symlinks between
the chosen root and the config directory are rejected. All other relative
paths still start at the config directory. In this example pgxgen writes
queries to `sql/queries/users/`, Go files to `internal/store/repos/users/`
and the manifest to `.pgxgen/` at the project root.

Upgrade all pgxgen commands that share this root, including CI, before
setting a parent directory. v0.6.0 rejects manifests with nested config
paths even when running another config with cleanup disabled.

Choose the root before enabling cleanup and keep it even when temporarily
disabling cleanup. Changing the root starts a separate history. To switch
roots, retire tracked outputs under the old root first. Existing ownership
claims still prevent another manifest from taking over those paths.

Keep generated CRUD and custom query SQL out of other schemas’ migration
directories, even when cleanup is off. With `auto_clean` enabled, also keep
it out of the generating schema’s own migration directory. Use a separate
`queries_dir` or custom query `output_dir`. A subdirectory works because
migration discovery is non-recursive. If your schema is a single file,
you can point `schema_dir` directly at that file instead.

1. Keep the current tables, methods and output paths. Back up the project.
   On an existing project, use version control and generator comments to
   identify this config's previous SQL and Go outputs. Move only those
   files to a safe location outside the project. Leave handwritten files
   in place. Review stale SQL individually because sqlc still reads any
   remaining queries in its input directories.
2. Run `pgxgen generate --dry-run`. With cleanup enabled, an existing
   output needs an ownership record even if its contents match exactly.
   An untracked file may belong to another project. Resolve any conflicts
   before continuing. If ownership is unclear, leave cleanup off.
3. Run `pgxgen generate` once to establish ownership. The first successful
   run adds a comment at the end of generated SQL and records the actual
   outputs in `.pgxgen/outputs-<config-id>.json` under the cleanup root.
   This run deletes nothing. Compare the results with your backup.
4. Change methods, tables or output directories. Run
   `pgxgen generate --dry-run` again. Lines starting with `---` identify
   planned deletions. The preview compiles queries and includes changes to
   sqlc output and the ownership manifest.
5. Run `pgxgen generate` to apply the changes. pgxgen excludes obsolete SQL
   from compilation, rebuilds packages with remaining handwritten queries
   and skips empty packages. It removes unchanged, tracked SQL and Go files
   that the selected stages no longer produce, including sqlc helpers,
   models and constants. A partial command such as `generate crud` only
   updates that stage. Follow it with full generation to refresh Go callers.

Keep the manifest with the matching generated files. It records relative
paths, schema owners, stages and SHA-256 hashes. It also remembers retired
SQL paths so the next run can accept a formerly managed empty source.
A handwritten replacement at a retired path is an ordinary input. The
manifest is published last, with the same rollback protection as outputs.
Do not edit it by hand. Losing it or renaming the config starts a new
history. Resolve any overlapping ownership with the old config first.
pgxgen checks for other ownership manifests under `.pgxgen/` in the
parent directories of each output. This check also applies when the new
config has cleanup disabled and has never generated files. Editing or
removing an output leaves its path reserved until the owner retires it.
To transfer ownership, remove that output from the old config and regenerate
it before running the new one.
Before removing SQL, `generate crud` checks adjacent SQL files and configured
query sources for links to that output. It skips missing sources and does
not search the rest of the project.

Use distinct schema names and keep tracked outputs under the cleanup
root, outside hidden directories and away from symlinks. Shared
constants require every contributing schema to opt in. Removing an entire
schema retains its files and history. To clean up
before retiring a schema, remove its tables, custom queries and models and
generate once while the schema still has cleanup enabled. Diagnostic sqlc
snapshots remain separate.

Disabling `auto_clean` stops deletion and tracking of new paths. When
pgxgen regenerates an already tracked file it still checks for manual
edits, keeps the SQL marker and updates the manifest with that file.
Before turning cleanup back on, move any known generated files created
at new, untracked paths aside as in step 1. Preview again to check for
deletions of obsolete tracked files.

A modified tracked file, malformed manifest or ownership conflict stops the
run. Save local edits elsewhere and restore the matching generated files
and manifest from version control before retrying.

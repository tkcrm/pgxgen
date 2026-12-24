# pgxgen

[![Go Reference](https://pkg.go.dev/badge/github.com/tkcrm/pgxgen.svg)](https://pkg.go.dev/github.com/tkcrm/pgxgen)
[![Go Version](https://img.shields.io/badge/go-1.27-blue)](https://go.dev/)
[![Go Report Card](https://goreportcard.com/badge/github.com/tkcrm/pgxgen)](https://goreportcard.com/report/github.com/tkcrm/pgxgen)
[![License](https://img.shields.io/github/license/tkcrm/pgxgen)](LICENSE)

Code generation tool for PostgreSQL, MySQL, and SQLite. Generates CRUD SQL, Go models, and [sqlc](https://github.com/sqlc-dev/sqlc) query code from a single config file.

## Features

- **One config** — `pgxgen.yaml` replaces both `pgxgen.yaml` and `sqlc.yaml`
- **CRUD generation** — template-based SQL with soft delete, batch insert support
- **Go models** — structs with json/db tags, custom tags, type overrides, enum generation
- **sqlc integration** — auto-generates `sqlc.yaml` and runs sqlc
- **Multi-engine** — PostgreSQL + MySQL + SQLite in one project
- **Per-table repos** or **single repo** layout
- **Schema dump** — consolidated DDL output from migrations (no config needed)
- **SQL formatting** — format SQL files with dialect support (PostgreSQL, MySQL, SQLite)
- **Watch mode**, **dry-run**, **validation**, **interactive init**

## AI Agent Skills

This repository includes [AI agent skills](https://github.com/sxwebdev/skills) with documentation and usage examples for all packages. Install them with the [skills](https://github.com/sxwebdev/skills) CLI:

```bash
go install github.com/sxwebdev/skills/cmd/skills@latest
skills init
skills repo add tkcrm/pgxgen -all
```

## Install

Homebrew (macOS and Linux, pre-built bottles for macOS on Apple Silicon and Linux x86_64):

```bash
brew trust --tap tkcrm/tap
brew install tkcrm/tap/pgxgen
```

Go 1.27.3 or later (cgo is optional):

```bash
go install github.com/tkcrm/pgxgen/cmd/pgxgen@latest
```

Pre-built binaries for Linux, macOS and Windows are attached to every [release](https://github.com/tkcrm/pgxgen/releases).

Or from source:

```bash
git clone https://github.com/tkcrm/pgxgen.git
cd pgxgen && go build -o pgxgen ./cmd/pgxgen
```

## Quick start

```bash
# Create config interactively
pgxgen init

# Or generate an example config
pgxgen example > pgxgen.yaml

# Generate everything
pgxgen generate

# Preview without writing
pgxgen generate --dry-run
```

## Configuration

```yaml
version: "2"

schemas:
  - name: main
    engine: postgresql # postgresql | mysql | sqlite
    schema_dir: sql/migrations

    # Go model generation
    models:
      output_dir: internal/models
      output_file_name: models_gen.go # default: models.go
      package_name: models
      package_path: github.com/your-org/project/internal/models
      sql_package: pgx/v5 # pgx/v5 | pgx/v4 | database/sql
      emit_json_tags: true
      emit_db_tags: true
      emit_pointers_for_null: false
      include_struct_comments: false # adds // @name StructName for Swagger
      custom_types: [MyCustomType] # types defined in models package
      skip_tables: [migrations, schema_version]
      skip_enums: [internal_status]
      type_overrides:
        - sql_type: uuid
          go_type: github.com/google/uuid.UUID
          import: github.com/google/uuid
      custom_tags:
        - name: validate
          format: required # applied to NOT NULL columns

    # sqlc auto-generation (pgxgen generates sqlc.yaml automatically)
    sqlc:
      keep_generated_config: false # keep .pgxgen/sqlc.yaml after run
      defaults:
        sql_package: pgx/v5 # pgx/v5 | pgx/v4 | database/sql
        emit_prepared_queries: false
        emit_interface: true
        emit_json_tags: true
        emit_db_tags: true
        emit_exported_queries: false
        emit_exact_table_names: false
        emit_empty_slices: true
        emit_result_struct_pointers: true
        emit_params_struct_pointers: false
        emit_enum_valid_method: true
        emit_all_enum_values: true
        query_parameter_limit: 1
        json_tags_case_style: camel # camel | pascal | snake | none
      overrides:
        rename: { d: Params }
        types:
          - db_type: uuid
            go_type: github.com/google/uuid.UUID
          - db_type: uuid
            nullable: true
            go_type: github.com/google/uuid.NullUUID
          # Object form (with explicit import):
          # - db_type: jsonb
          #   go_type:
          #     type: MyJSON
          #     import: github.com/your-org/project/internal/types
        columns:
          - column: users.email
            go_struct_tag: 'validate:"required,email"'
          # - column: users.metadata
          #   go_type: github.com/your-org/project/internal/types.Metadata

    # Defaults inherited by all tables in this schema
    defaults:
      # Pattern A — per-table repos (each table gets its own directory):
      queries_dir_prefix: sql/queries # → sql/queries/{table}
      output_dir_prefix: internal/store/repos # → internal/store/repos/{table}
      package_prefix: "" # optional: prepended to table name for package
      package_suffix: "" # optional: appended to table name for package

      # Pattern B — single repo (use instead of *_prefix above):
      # queries_dir: sql/queries
      # output_dir: internal/store

      crud:
        exclude_table_name: true # Get instead of GetUser
        methods:
          create:
            skip_columns: [id, updated_at]
            returning: "*"
            column_values: { created_at: "now()" }
      constants:
        include_column_names: true

    # Per-table settings (crud + constants + sqlc + soft_delete)
    tables:
      users:
        primary_column: id
        # queries_dir: sql/queries/custom    # override defaults for this table
        # output_dir: internal/store/custom  # override defaults for this table
        # sqlc:
        #   query_parameter_limit: 3
        # constants:
        #   include_column_names: false
        # soft_delete:
        #   column: deleted_at
        crud:
          methods:
            create:
              skip_columns: [id, updated_at]
              column_values: { created_at: "now()" }
              returning: "*"
            update:
              skip_columns: [id, created_at]
              column_values: { updated_at: "now()" }
              returning: "*"
            get: { name: GetByID }
            delete: {}
            find:
              order: { by: created_at, direction: DESC } # direction default: DESC
              limit: true
              where_additional: ["status = 'active'"] # extra raw SQL conditions
            total: {}
            exists:
              where:
                email: {} # default: = $1
                age: { operator: ">=", value: "$2" } # custom operator/value
            # batch_create:
            #   skip_columns: [id, created_at]

    # Custom SQL queries (free-form, generated alongside CRUD)
    custom_queries:
      - name: GetActiveUsers
        type: many # one | many | exec | copyfrom
        table: users # optional: use the table's queries_dir
        # output_dir: sql/queries/reports  # explicit SQL directory
        sql: |
          SELECT * FROM users
          WHERE is_active = true
          ORDER BY created_at DESC

# Custom templates (optional, override built-in templates)
templates:
  crud_dir: .pgxgen/templates/crud
```

Set `primary_column` or explicit filters for key-based writes. Omitting both
can generate an unfiltered update or delete. Only CRUD methods declared on
a table inherit the corresponding method defaults.

Custom queries use the associated table’s resolved SQL directory unless
`custom_queries[].output_dir` overrides it. Point sqlc at that directory
to include those files in generation.

The v2 loader accepts `defaults.crud.auto_clean` and `templates.models_dir`
but neither setting currently affects generation. Review stale SQL files
manually when removing tables. Model generation renders Go directly.

### Path patterns

**Per-table repos** (each table gets its own directory):

```yaml
defaults:
  queries_dir_prefix: sql/queries # → sql/queries/{table}
  output_dir_prefix: internal/store/repos # → internal/store/repos/{table}
```

**Single repo** (all tables in one directory):

```yaml
defaults:
  queries_dir: sql/queries
  output_dir: internal/store
```

### Shared Go models

When a schema defines both `models` and `sqlc`, pgxgen writes the models once.
Each query package imports them under the alias `models`. Use a separate
directory for the models. If you omit `models.package_path`, pgxgen infers
the import path from the nearest `go.mod` above `models.output_dir`.

Shared models follow sqlc's `rename` and `emit_exact_table_names` settings.
For example, `user_id` becomes `UserID` and `role_ids` becomes `RoleIds`.
To keep a specific spelling, set it in `sqlc.overrides.rename`.

List handwritten types in `models.custom_types` and reference them by name
in SQL type or column overrides, for example `go_type: {type: MyCustomType}`.
Keep their definitions in a separate Go file in the models package.
If you omit the `models` section, sqlc generates local models as usual.

### Typed SQL constants

With `constants.include_column_names: true`, each repository gets a
`constants_gen.go` file with no imports. Table and column names keep their
original SQL values. Column lists follow schema order and return a fresh slice.

```go
table := TableUsers.String()              // "users"
column := ColumnUsersID.String()          // "id"
columns := UsersColumns().Strings()       // e.g. []string{"id", "email"}
```

For `shop.orders`, use `TableShopOrders`, `ColumnShopOrdersID` and
`ShopOrdersColumns()`. To generate only a table name, set
`constants: {include_column_names: false}` on that table.

### CRUD methods

MySQL uses `:exec` for creates and updates even when `returning` is set.
PostgreSQL and SQLite can use `RETURNING`.

| Method         | SQL                                | sqlc type                          |
| -------------- | ---------------------------------- | ---------------------------------- |
| `create`       | INSERT                             | `:one` (with returning) or `:exec` |
| `update`       | UPDATE                             | `:one` (with returning) or `:exec` |
| `delete`       | DELETE (or UPDATE for soft delete) | `:exec`                            |
| `get`          | SELECT ... LIMIT 1                 | `:one`                             |
| `find`         | SELECT with WHERE, ORDER, LIMIT    | `:many`                            |
| `total`        | SELECT count(1)                    | `:one`                             |
| `exists`       | SELECT EXISTS                      | `:one`                             |
| `batch_create` | INSERT (copyfrom/multi-values)     | `:copyfrom`                        |

### Soft delete

The built-in `get`, `find`, `total` and `exists` templates filter out deleted rows.
Custom read templates can use `{{ .ReadWhere }}` for the combined WHERE clause.

```yaml
tables:
  posts:
    primary_column: id
    soft_delete:
      column: deleted_at
    crud:
      methods:
        delete: {} # → UPDATE SET deleted_at = now() WHERE id = $1
        get: {} # → WHERE id = $1 AND deleted_at IS NULL
        find: {} # → auto adds WHERE deleted_at IS NULL
```

### Schema-qualified table names

For tables in non-default schemas, use dot notation in the table key. The migration files must include `CREATE SCHEMA` before creating objects in that schema:

```sql
-- sql/migrations/001_init.sql
CREATE SCHEMA shop;

CREATE TABLE users ( id UUID PRIMARY KEY, email TEXT NOT NULL );
CREATE TABLE shop.orders ( id UUID PRIMARY KEY, total NUMERIC NOT NULL );

CREATE TYPE shop.order_status AS ENUM ('pending', 'shipped', 'delivered');
```

```yaml
tables:
  users: # public schema (default)
    primary_column: id
    crud:
      methods:
        get: {}
        create: { returning: "*" }

  shop.orders: # "shop" schema
    primary_column: id
    crud:
      methods:
        get: {}
        create: { returning: "*" }
```

When a schema prefix is specified:

- **SQL** uses the schema-qualified name: `INSERT INTO shop.orders`, `SELECT * FROM shop.orders`
- **Go identifiers** are prefixed with the schema name: `CreateShopOrder`, `GetShopOrder`
- **File paths** are prefixed with the schema name: `sql/queries/shop_orders/shop_orders_gen.sql`
- **Go types** (models, enums) are prefixed to match sqlc's naming convention: `shop.orders` → `ShopOrder`, `shop.order_status` → `ShopOrderStatus`
- **Cross-schema references** are resolved correctly — a column of type `shop.order_status` in any schema resolves to `ShopOrderStatus`

This ensures no collisions when the same table name exists in different schemas. Tables in the default schema (`public` for PostgreSQL, `main` for SQLite) remain unprefixed.

## Commands

| Command                     | Description                                                                 |
| --------------------------- | --------------------------------------------------------------------------- |
| `pgxgen generate`           | Generate everything (crud + models + sqlc + constants)                      |
| `pgxgen generate crud`      | Generate CRUD SQL only                                                      |
| `pgxgen generate models`    | Generate Go models only                                                     |
| `pgxgen generate --dry-run` | Preview pgxgen writes and skip sqlc                                         |
| `pgxgen schema <path>`      | Output consolidated DDL from migrations                                     |
| `pgxgen fmt <path>`         | Format SQL files (with confirmation)                                        |
| `pgxgen fmt <path> --check` | Check SQL formatting (for CI, exit 1 if unformatted)                        |
| `pgxgen validate`           | Validate config and schema (for CI)                                         |
| `pgxgen watch`              | Watch schema files, regenerate on changes                                   |
| `pgxgen init`               | Create config interactively                                                 |
| `pgxgen example`            | Print example config with all features                                      |
| `pgxgen migrate`            | Migrate v1 config to v2                                                     |
| `pgxgen update`             | Self-update to latest release (`brew upgrade pgxgen` for Homebrew installs) |

## Schema dump

Print consolidated DDL for PostgreSQL or SQLite migrations. The command runs without a `pgxgen.yaml` config.

```bash
pgxgen schema sql/migrations/postgres                  # PostgreSQL (default)
pgxgen schema sql/migrations/sqlite -e sqlite          # SQLite
pgxgen schema sql/migrations/postgres > schema.sql     # Save to file
pgxgen schema sql/migrations/001_init.up.sql           # Single file
```

Captures tables, columns with defaults, PRIMARY KEY, FOREIGN KEY, UNIQUE, CHECK constraints, indexes (including partial), extensions, enums, and comments. Tables are ordered by foreign key dependencies.

## SQL formatting

Format SQL files with dialect-aware formatting. Shows files to format and asks for confirmation before writing. This command is standalone and does not require a `pgxgen.yaml` config.

```bash
pgxgen fmt .                                    # Format all .sql files recursively
pgxgen fmt sql/migrations                       # Format directory
pgxgen fmt sql/migrations/001_init.up.sql       # Format single file
pgxgen fmt . --check                            # Check only (for CI)
pgxgen fmt . --dry-run                          # Process without saving (test)
pgxgen fmt . --yes                              # Skip confirmation
pgxgen fmt . -e mysql                           # MySQL dialect
```

Supports PostgreSQL (default), MySQL, and SQLite dialects. Preserves comments, handles dollar-quoting (PostgreSQL), backtick identifiers (MySQL).

## Migrating to v0.6.0

Keep your v2 YAML configuration and run `pgxgen generate`. Update handwritten Go
callers and run `go mod tidy` to remove `github.com/gobeam/stringy` if unused.
There are no compatibility aliases.

| Previous API                            | v0.6.0                                                                |
| --------------------------------------- | --------------------------------------------------------------------- |
| `TableNameUsers`                        | `TableUsers`                                                          |
| `ColumnNameUsersId`                     | `ColumnUsersID`                                                       |
| `UsersColumnNames()`                    | `UsersColumns()`                                                      |
| `ColumnName.StructName()`               | Removed. Use the model field directly or provide an explicit mapping. |
| `utils.ToPascalCase`                    | Removed. Use the generated identifiers directly.                      |
| `GetCategorie`                          | `GetCategory`                                                         |
| `Exist` with `exclude_table_name: true` | `Exists`                                                              |
| Standalone model field `RoleIDs`        | `RoleIds`                                                             |

Models, enums, constants and generated CRUD names use sqlc-style word boundaries.
Only the complete lowercase word `id` becomes `ID`. For example, `identity`
becomes `Identity`, `api_key` becomes `ApiKey` and `user_id` becomes `UserID`.

Explicit CRUD method names take precedence. Generated methods singularize the
table for single-record operations and batch creates. `find` and `total` keep
the original table name. Use `sqlc.overrides.rename` to control identifier
spelling. The lookup key for a column is its SQL name. Table constants use
the table key with dots replaced by underscores. Singularized model and CRUD
names use the singular key. Enum types and values have separate keys, such as
`user_status` and `user_status_active`. Use exported Go names for models and fields.
If you already define a nullable enum wrapper, list it in `models.custom_types`
to suppress generation of that type.

## Migration from v1

```bash
pgxgen migrate --in-place --sqlc-config sqlc.yaml
rm sqlc.yaml
pgxgen generate
```

## JSON Schema

IDE autocompletion is available via [schemas/pgxgen-schema.json](schemas/pgxgen-schema.json):

```yaml
# yaml-language-server: $schema=https://raw.githubusercontent.com/tkcrm/pgxgen/master/schemas/pgxgen-schema.json
version: "2"
```

## Linting

Install [golangci-lint](https://golangci-lint.run/docs/welcome/install/local/)
using your preferred method and run `make lint` from the repository root.
CI installs the latest release and runs the same checks on pull requests
to `master` and pushes to `master`.

- `make lint-go` runs the `golangci-lint` binary on your `PATH` with
  [.golangci.yml](.golangci.yml).
- `make lint-gopls` checks editor diagnostics, including inefficient
  concatenation in `WriteString`. Go builds gopls from the separate
  [tools module](dev/tools/go.mod).

## Releasing

Either run **Actions → Release → Run workflow** on `master` with the version
(for example `v0.6.0`): the run tags the head of `master` itself once the
tests pass. Or push a `v*` tag:

```bash
git tag v0.6.0 && git push origin v0.6.0
```

The [Release](.github/workflows/release.yml) workflow tests the tag, builds the
binaries with GoReleaser in `goreleaser-cross`, publishes the GitHub release
with a grouped changelog, and opens the
version bump in [tkcrm/homebrew-tap](https://github.com/tkcrm/homebrew-tap).
There `brew test-bot` builds the bottles and `brew pr-pull` publishes them
without further steps.

The tap bump needs the `HOMEBREW_TAP_TOKEN` secret: a token that can write
contents and pull requests of `tkcrm/homebrew-tap`. The built-in
`GITHUB_TOKEN` cannot be used, because pull requests it opens do not start
the tap's workflows.

The version in the binary comes from the tag through `-ldflags`, so there is
nothing to bump in the code before tagging.

## License

[MIT](LICENSE)

# pgxgen

[![Go checks](https://github.com/tkcrm/pgxgen/actions/workflows/go.yml/badge.svg)](https://github.com/tkcrm/pgxgen/actions/workflows/go.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/tkcrm/pgxgen.svg)](https://pkg.go.dev/github.com/tkcrm/pgxgen)
[![License](https://img.shields.io/github/license/tkcrm/pgxgen)](LICENSE)

Generate CRUD SQL, Go models and type-safe queries from SQL migrations for
**PostgreSQL, MySQL and SQLite**. pgxgen runs [sqlc](https://github.com/sqlc-dev/sqlc)
internally. One `pgxgen.yaml` configures the entire project.

- Choose one Go package for all queries or a package per table.
- Share models across packages and customize types, field names and tags.
- Combine generated CRUD methods with handwritten SQL and soft delete.
- Generate typed table and column names.
- Format SQL, inspect migrations and regenerate on file changes.

## Install

With Homebrew on macOS or Linux

```sh
brew trust --tap tkcrm/tap
brew install tkcrm/tap/pgxgen
```

Or with Go 1.27.3 or later

```sh
go install github.com/tkcrm/pgxgen/cmd/pgxgen@latest
```

Find Linux, macOS and Windows binaries and migration notes on
[GitHub Releases](https://github.com/tkcrm/pgxgen/releases).

## Quick start

In a Go module with SQL migrations, run `pgxgen init` for interactive setup.
Alternatively, create a new config from an example for your engine.

```sh
pgxgen example --engine postgresql > pgxgen.yaml
```

Set `schema_dir` to your migrations and edit `tables` to match your schema.
Specify a primary column or explicit filters for updates and deletes.

```sh
pgxgen validate
pgxgen generate --dry-run
pgxgen generate
```

## Documentation

- [Configuration](docs/configuration.md) and [JSON Schema](schemas/pgxgen-schema.json)
- [CRUD methods, filters and soft delete](docs/crud.md)
- [Shared models, type mapping and constants](docs/models.md)
- [CLI commands](docs/cli.md) or `pgxgen --help`
- [Development and releases](docs/development.md)

## Examples

| Engine | Configuration | Matching migration |
| --- | --- | --- |
| PostgreSQL | [YAML](docs/examples/postgresql.yaml) | [SQL](docs/examples/postgresql.sql) |
| MySQL | [YAML](docs/examples/mysql.yaml) | [SQL](docs/examples/mysql.sql) |
| SQLite | [YAML](docs/examples/sqlite.yaml) | [SQL](docs/examples/sqlite.sql) |

## AI agent skills

Install the [pgxgen](skills/pgxgen/SKILL.md) and [sqlc](skills/sqlc/SKILL.md)
skills with the [skills CLI](https://github.com/sxwebdev/skills).

```sh
skills add tkcrm/pgxgen -all
```

## License

[MIT](LICENSE)

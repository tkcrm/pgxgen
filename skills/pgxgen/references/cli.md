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

## Validate and generate

```sh
pgxgen validate
pgxgen generate --dry-run
pgxgen generate --debug
```

Validation checks required settings, parses the schema, and checks configured
tables and primary columns. It does not compile queries. A dry run shows
planned file actions and skips sqlc, which needs query files on disk.
Use `--debug` for timing. The same flags work on the generation subcommands.

| Command | Result |
| --- | --- |
| `pgxgen generate` or `pgxgen generate all` | Run every configured stage, including embedded sqlc |
| `pgxgen generate crud` | Write CRUD and custom query SQL |
| `pgxgen generate models` | Write the Go models defined by `models` |
| `pgxgen generate constants` | Write typed SQL names |

pgxgen reads each schema once, writes queries and models, then runs sqlc.
It collects constants across schemas sharing an output directory.

| File | Location |
| --- | --- |
| `<table>_gen.sql`, `custom_<name>_gen.sql` | Resolved query directory |
| `models.go` or `models.output_file_name` | `models.output_dir` |
| `sqlc.yaml` | Temporary `.pgxgen/` beside the config |
| `db.go`, `*.sql.go`, optional `querier.go` | Resolved Go output directory |
| `constants_gen.go` | Resolved Go output directory |

Run `pgxgen watch` to regenerate after changes to SQL files in the
configured schema directories. Restart watch after changing the YAML.

## Inspect migrations

The standalone `schema` command prints consolidated DDL for PostgreSQL
(default) or SQLite. It accepts one SQL file or a migration directory.
Directory input skips down migrations.

```sh
pgxgen schema sql/migrations/postgresql > schema.sql
pgxgen schema --engine sqlite sql/migrations/sqlite
```

## Format SQL

The standalone `fmt` command accepts a file or recursively scans a directory.
It prompts before writing. Select `postgresql` (default), `mysql` or `sqlite`
with `--engine` or `-e`.

```sh
pgxgen fmt sql/queries
pgxgen fmt --engine mysql --check sql/queries/mysql
pgxgen fmt --dry-run sql
pgxgen fmt --yes sql/queries
```

Use `--check` (`-c`) in CI to exit with a failure if formatting would change
a file. Use `--dry-run` to preview and `--yes` (`-y`) to skip confirmation.

## Migrate a v1 config

```sh
pgxgen migrate --sqlc-config sqlc.yaml
pgxgen migrate --in-place --sqlc-config sqlc.yaml
pgxgen validate
pgxgen generate
```

The first command prints the converted config. The second backs up the
original as `pgxgen.yaml.v1.bak` and writes v2. Check the regenerated project
before retiring the old sqlc config. See [release notes](https://github.com/tkcrm/pgxgen/releases)
for API changes between versions.

## Version and updates

Use `pgxgen version` to inspect the installed version. For Homebrew installs,
run `brew upgrade pgxgen`. For standalone binaries, run `pgxgen update`.

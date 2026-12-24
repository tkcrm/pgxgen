#!/usr/bin/env bash
# Run from the repository root. Only selected engines may use a test DSN.
set -euo pipefail
export GOWORK=off
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
work=$(cd "$work" && pwd)
go build -o "$work/pgxgen" ./cmd/pgxgen

generate() {
    local dir=$1
    "$work/pgxgen" --config "$dir/pgxgen.yaml" validate
    "$work/pgxgen" --config "$dir/pgxgen.yaml" generate
}

for engine in "${@:-sqlite}"; do
    echo "Testing generated clients on $engine"
    adapter=sql
    driver=database/sql
    case "$engine" in
        postgresql)
            : "${PGXGEN_TEST_POSTGRES_DSN:?set a disposable PostgreSQL test DSN}"
            adapter=pgx
            driver=pgx/v5
            timestamp=timestamptz
            generated_key="INTEGER GENERATED ALWAYS AS IDENTITY"
            psql --version
            go test -count=1 -v -timeout=3m ./internal/codegen ./internal/sqlparser \
                -run '^(TestPostgreSQLUpdateBalance|TestPostgresRenamedColumnDDL|TestPostgresSchemaRestore|TestPostgresIdentity|TestPostgresIdentityQualified|TestWriteColumnsSerialGeneratedDDL)$'
            ;;
        mysql)
            : "${PGXGEN_TEST_MYSQL_DSN:?set a disposable MySQL test DSN}"
            timestamp="TIMESTAMP NULL"
            generated_key="INTEGER AUTO_INCREMENT"
            ;;
        sqlite)
            timestamp=DATETIME
            generated_key=INTEGER
            ;;
        *) echo "Unsupported engine: $engine" >&2; exit 1 ;;
    esac

    # The tests in base can import both base/internal and the parent internal.
    project="$work/$engine"
    migrations="sql/migrations/$engine"
    mkdir -p "$project/base/$migrations" "$project/$migrations"
    cp dev/integration/go.{mod,sum} "$project/"
    cp docs/examples/"$engine".sql "$project/base/$migrations/001_users.sql"
    cp docs/examples/"$engine".yaml "$project/base/pgxgen.yaml"
    generate "$project/base"

    cp "$project/base/$migrations/001_users.sql" "$project/$migrations/"
    echo "ALTER TABLE users ADD COLUMN deleted_at $timestamp;" > "$project/$migrations/002_soft_delete.sql"
    sed -e '/primary_column: id/a\
        soft_delete: {column: deleted_at}
' -e 's/skip_columns: \[id, updated_at\]/skip_columns: [id, updated_at, deleted_at]/' \
      -e 's/skip_columns: \[id, created_at\]/skip_columns: [id, created_at, deleted_at]/' \
        "$project/base/pgxgen.yaml" > "$project/pgxgen.yaml"
    generate "$project"

    mkdir "$project/writes"
    sed -e "s/ENGINE/$engine/g" -e "s|DRIVER|$driver|g" dev/integration/testdata/write_columns.yaml.tmpl > "$project/writes/pgxgen.yaml"
    sed "s/GENERATED_KEY/$generated_key/g" dev/integration/testdata/write_columns.sql > "$project/writes/writes.sql"
    generate "$project/writes"

    mkdir "$project/roles"
    sed -e "s/ENGINE/$engine/g" -e "s|DRIVER|$driver|g" dev/integration/testdata/roles.yaml.tmpl > "$project/roles/pgxgen.yaml"
    sed "s/SOFT_TIMESTAMP/$timestamp/" dev/integration/testdata/roles.sql > "$project/roles/roles.sql"
    generate "$project/roles"

    cp dev/integration/database.go dev/integration/testdata/{crud,write_columns,roles,"$adapter"}_test.go "$project/base/"
    go -C "$project" build -mod=readonly ./...
    PGXGEN_TEST_ENGINE="$engine" go -C "$project" test -mod=readonly -count=1 -v -timeout=1m ./base

    cp -R "$project" "$project.snapshot"
    "$work/pgxgen" --config "$project/base/pgxgen.yaml" generate
    "$work/pgxgen" --config "$project/pgxgen.yaml" generate
    "$work/pgxgen" --config "$project/writes/pgxgen.yaml" generate
    "$work/pgxgen" --config "$project/roles/pgxgen.yaml" generate
    diff -ru "$project.snapshot" "$project"
done

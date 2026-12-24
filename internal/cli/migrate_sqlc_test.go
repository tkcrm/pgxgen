package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/cli"
	"github.com/tkcrm/pgxgen/internal/config"
)

func migrateWithSQLC(t *testing.T, path string, flags ...string) error {
	t.Helper()
	return cli.NewApp("test").Run(t.Context(), append([]string{"pgxgen", "--config", path, "migrate", "--in-place"}, flags...))
}

func TestMigrateSQLCMatchesSchemas(t *testing.T) {
	const source = `version: "1"
sqlc:
  - schema_dir: ./pg
    models: {move: {output_dir: models, package_name: models}}
    crud:
      tables:
        users: {primary_column: id, output_dir: ./queries/users, methods: {get: {}}}
        posts: {primary_column: id, output_dir: queries/posts, methods: {get: {}}}
  - schema_dir: my
    crud:
      tables:
        items: {primary_column: id, methods: {get: {}}}
`
	const head = `version: "2"
overrides:
  go:
    rename: {id: Identifier}
    overrides:
      - {engine: postgresql, db_type: int4, go_type: int32}
      - {engine: mysql, column: items.title, go_type: string}
sql:
`
	const users = `  - engine: postgresql
    schema: ../pg
    queries: ../queries/users/
    gen:
      go: {out: ../repos/people, sql_package: pgx/v5, emit_prepared_queries: true, query_parameter_limit: 0}
`
	const posts = `  - engine: postgresql
    schema: ../pg/./
    queries: ../queries/tmp/../posts
    gen:
      go: {out: ../other/posts, sql_package: pgx/v5, emit_prepared_queries: true, query_parameter_limit: 3}
`
	const mysql = `  - engine: mysql
    schema: ../my
    queries: ../queries/my
    gen:
      go: {out: ../repos/shop, package: shop, sql_package: database/sql, emit_interface: true, rename: {title: Label}}
`
	var previous string
	for _, entries := range []string{users + mysql + posts, mysql + posts + users} {
		path := migrationFile(t, source)
		dir := filepath.Dir(path)
		write := func(name, sql string) {
			t.Helper()
			file := filepath.Join(dir, name)
			require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
			require.NoError(t, os.WriteFile(file, []byte(sql), 0o600))
		}
		write("go.mod", "module example.org/shop\n\ngo 1.27.0\n")
		write("pg/001.sql", "CREATE TABLE users(id integer PRIMARY KEY); CREATE TABLE posts(id integer PRIMARY KEY);")
		write("my/001.sql", "CREATE TABLE items(id bigint PRIMARY KEY AUTO_INCREMENT, title text NOT NULL);")
		write("legacy/sqlc.yaml", head+entries)
		require.NoError(t, migrateWithSQLC(t, path, "--sqlc-config", filepath.Join(dir, "legacy", "sqlc.yaml")))
		require.Equal(t, source, readMigrationFile(t, path+".v1.bak"))
		cfg, err := config.LoadV2Config(path)
		require.NoError(t, err)
		pg, my := cfg.Schemas[0], cfg.Schemas[1]
		require.Equal(t, "postgresql", pg.Engine)
		require.Equal(t, "mysql", my.Engine)
		require.Equal(t, "pgx/v5", pg.Models.SqlPackage)
		require.True(t, pg.Sqlc.Defaults.EmitPreparedQueries)
		require.True(t, my.Sqlc.Defaults.EmitInterface)
		require.Equal(t, "database/sql", my.Sqlc.Defaults.SqlPackage)
		require.Equal(t, "Identifier", pg.Renames()["id"])
		require.Equal(t, "Label", my.Renames()["title"])
		require.Len(t, pg.Sqlc.Overrides.Types, 1)
		require.Empty(t, pg.Sqlc.Overrides.Columns)
		require.Len(t, my.Sqlc.Overrides.Columns, 1)
		require.Empty(t, my.Sqlc.Overrides.Types)
		require.Equal(t, "queries/users", pg.ResolveQueriesDir("users"))
		require.Equal(t, "repos/people", pg.Tables["users"].OutputDir)
		require.Equal(t, "other/posts", pg.Tables["posts"].OutputDir)
		require.Equal(t, 0, *pg.Tables["users"].Sqlc.QueryParameterLimit)
		require.Equal(t, 3, *pg.Tables["posts"].Sqlc.QueryParameterLimit)
		require.Equal(t, "queries/my", my.ResolveQueriesDir("items"))
		require.Equal(t, "repos/shop", my.ResolveOutputDir("items"))
		require.NoError(t, cli.NewApp("test").Run(t.Context(), []string{"pgxgen", "--config", path, "validate"}))
		require.NoError(t, cli.NewApp("test").Run(t.Context(), []string{"pgxgen", "--config", path, "generate"}))
		for _, dirName := range []string{"repos/people", "other/posts", "repos/shop"} {
			require.FileExists(t, filepath.Join(dir, dirName, "db.go"))
		}
		if previous != "" {
			require.Equal(t, previous, readMigrationFile(t, path))
		}
		previous = readMigrationFile(t, path)
	}
}

func TestMigrateSQLCOptionalDefault(t *testing.T) {
	path := migrationFile(t, legacyConfig)
	require.NoError(t, migrateWithSQLC(t, path))
	path = migrationFile(t, legacyConfig)
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(path), "sqlc.yaml"), []byte("invalid: ["), 0o600))
	require.ErrorContains(t, migrateWithSQLC(t, path), "sqlc.yaml")
	require.NoFileExists(t, path+".v1.bak")
	require.Equal(t, legacyConfig, readMigrationFile(t, path))
}

func TestMigrateSQLCRejectsInvalidInputsBeforeWriting(t *testing.T) {
	const header = "version: '2'\nsql:\n"
	const entry = "  - {schema: migrations, queries: q, engine: postgresql, gen: {go: {out: store}}}\n"
	for _, tc := range []struct{ name, data, want string }{
		{"missing", "", "sqlc.yaml"},
		{"directory", "", "sqlc.yaml"},
		{"syntax", "broken: [", "sqlc.yaml"},
		{"wrong version", "version: '1'\nsql: []", "version"},
		{"extra document", header + entry + "---\nsql: []", "single"},
		{"empty", header + "  []", "sql"},
		{"null entry", header + entry + "  - null", "sql[1]"},
		{"unknown engine", header + "  - {schema: migrations, queries: q, engine: bad, gen: {go: {out: repo}}}", "engine"},
		{"unmatched", header + "  - {schema: wrong, queries: q, engine: mysql, gen: {go: {out: repo}}}", "migrations"},
		{"duplicate", header + entry + entry, "ambiguous"},
		{"conflicting defaults", header + entry + "  - {schema: migrations, queries: q2, engine: postgresql, gen: {go: {out: other, emit_json_tags: true}}}", "conflict"},
		{"unsupported package", header + "  - {schema: migrations, queries: q, engine: mysql, gen: {go: {out: repo, package: shop}}}", "package"},
		{"unsupported option", header + "  - {schema: migrations, queries: q, engine: mysql, gen: {go: {out: repo, initialisms: [id, url]}}}", "initialisms"},
		{"invalid override", header + "  - {schema: migrations, queries: q, engine: mysql, gen: {go: {out: repo, overrides: [{db_type: uuid}]}}}", "go_type"},
		{"bad limit", header + "  - {schema: migrations, queries: q, engine: mysql, gen: {go: {out: repo, query_parameter_limit: -1}}}", "query_parameter_limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := migrationFile(t, legacyConfig)
			sqlc := filepath.Join(filepath.Dir(path), "sqlc.yaml")
			if tc.name == "directory" {
				require.NoError(t, os.Mkdir(sqlc, 0o700))
			} else if tc.name != "missing" {
				require.NoError(t, os.WriteFile(sqlc, []byte(tc.data), 0o600))
			}
			err := migrateWithSQLC(t, path, "--sqlc-config", sqlc)
			require.ErrorContains(t, err, tc.want)
			require.ErrorContains(t, err, sqlc)
			require.Equal(t, legacyConfig, readMigrationFile(t, path))
			require.NoFileExists(t, path+".v1.bak")
		})
	}
}

func TestMigrateSQLCExplicitEmpty(t *testing.T) {
	path := migrationFile(t, legacyConfig)
	err := migrateWithSQLC(t, path, "--sqlc-config", "")
	require.ErrorContains(t, err, "--sqlc-config")
	require.Equal(t, legacyConfig, readMigrationFile(t, path))
	require.NoFileExists(t, path+".v1.bak")
}

func TestMigrateSQLCSharedOutputs(t *testing.T) {
	const source = `sqlc:
  - schema_dir: db
    crud:
      tables:
        users: {output_dir: qa}
        items: {output_dir: qb}
`
	const prefix = `version: "2"
sql:
  - {schema: db, queries: qa, engine: sqlite, gen: {go: {out: repos/shared}}}
  - {schema: db, queries: qb, engine: sqlite, gen: {go: {out: `
	for _, tc := range []struct {
		output, limit string
		ok            bool
	}{
		{"repos/shared", "1", true},
		{"repos/x/../shared", "0", false},
		{"alias/shared", "2", false},
		{"repos/items", "2", true},
	} {
		t.Run(tc.output, func(t *testing.T) {
			path := migrationFile(t, source)
			dir := filepath.Dir(path)
			if tc.output == "alias/shared" {
				require.NoError(t, os.Mkdir(filepath.Join(dir, "repos"), 0o700))
				if err := os.Symlink(filepath.Join(dir, "repos"), filepath.Join(dir, "alias")); err != nil {
					t.Skipf("symlink: %v", err)
				}
			}
			sqlc := filepath.Join(dir, "sqlc.yaml")
			data := prefix + tc.output + ", query_parameter_limit: " + tc.limit + "}}}\n"
			require.NoError(t, os.WriteFile(sqlc, []byte(data), 0o600))
			err := migrateWithSQLC(t, path)
			if tc.ok {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, "query_parameter_limit")
			require.Equal(t, source, readMigrationFile(t, path))
			require.NoFileExists(t, path+".v1.bak")
		})
	}
}

func TestMigrateSQLCSchemaConflicts(t *testing.T) {
	const head = `version: "2"
sql:
  - {schema: db, engine: sqlite, queries: qa, gen: {go: {out: store}}}
`
	const other = "  - {schema: db, engine: sqlite, queries: qb, gen: {go: {out: other}}}\n"
	for _, tc := range []struct{ name, item, sqlc, want string }{
		{"unmatched table", "crud: {tables: {users: {output_dir: missing}}}", head, "missing"},
		{"unspecified table", "crud: {tables: {users: {}}}", head + other, "ambiguous"},
		{"unmatched queries", "crud: {tables: {users: {output_dir: qa}}}", head + other, "qb"},
		{"different constants", "constants: {tables: {users: {output_dir: elsewhere}}}", head, "constants"},
		{"overlap", "models: {move: {output_dir: store, package_name: store}}", head, "models.output_dir"},
		{"write filter", "crud: {tables: {users: {methods: {delete: {}}}}}", head, "unfiltered write"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := "sqlc: [{schema_dir: db, " + tc.item + "}]"
			path := migrationFile(t, source)
			sqlc := filepath.Join(filepath.Dir(path), "sqlc.yaml")
			require.NoError(t, os.WriteFile(sqlc, []byte(tc.sqlc), 0o600))
			require.ErrorContains(t, migrateWithSQLC(t, path), tc.want)
			require.Equal(t, source, readMigrationFile(t, path))
			require.NoFileExists(t, path+".v1.bak")
		})
	}
}

func migrationQueries(t *testing.T, source, options string) string {
	t.Helper()
	const sqlc = "version: '2'\nsql: [{schema: db, queries: q, engine: postgresql, gen: {go: {out: store"
	path := migrationFile(t, source)
	dir := filepath.Dir(path)
	for file, data := range map[string]string{
		"db/users.sql":  "CREATE TABLE users(id INT PRIMARY KEY, created TIMESTAMPTZ NOT NULL, updated TIMESTAMPTZ);",
		"q/read.sql":    "-- name: ReadUsers :many\nSELECT * FROM users;",
		"aux/items.sql": "CREATE TABLE items(id INT PRIMARY KEY);",
		"sqlc.yaml":     sqlc + options + "}}}]",
	} {
		name := filepath.Join(dir, file)
		require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o700))
		require.NoError(t, os.WriteFile(name, []byte(data), 0o600))
	}
	return path
}

func TestMigrateSQLCHandwrittenQueries(t *testing.T) {
	const source = `sqlc: [{schema_dir: db, crud: {tables: {users: {output_dir: q}}}}]
generate: {models: [{schema_dir: aux, output_dir: models, package_name: models, sql_package: database/sql}]}`
	path := migrationQueries(t, source, ", overrides: [{column: users.created, go_type: time.Time}, {column: users.updated, go_type: {type: Time, import: time, pointer: true}}]")
	dir := filepath.Dir(path)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.org/users\n\ngo 1.27.0\n"), 0o600))
	require.NoError(t, migrateWithSQLC(t, path))
	require.NoError(t, cli.NewApp("test").Run(t.Context(), []string{"pgxgen", "--config", path, "generate"}))
	require.Contains(t, readMigrationFile(t, filepath.Join(dir, "store", "read.sql.go")), "ReadUsers")
	require.Contains(t, readMigrationFile(t, filepath.Join(dir, "store", "models.go")), "*time.Time")
	require.Contains(t, readMigrationFile(t, filepath.Join(dir, "models", "models.go")), "type Item struct")
	cmd := exec.CommandContext(t.Context(), "go", "build", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
}

func TestMigrateSQLCUnrepresentableSources(t *testing.T) {
	const users = "sqlc: [{schema_dir: db, crud: {tables: {users: {output_dir: q}}}}]"
	for _, tc := range []struct{ name, source, options, want string }{
		{"no table", "sqlc: [{schema_dir: db}]", "", "unmapped sqlc queries"},
		{"bad scalar type", users, ", overrides: [{db_type: int4, go_type: 'bad type!!!'}]", "go_type"},
		{"non-basic type", users, ", overrides: [{db_type: int4, go_type: Unknown}]", "go_type"},
		{"missing type name", users, ", overrides: [{db_type: int4, go_type: 'github.com/org/repo'}]", "go_type"},
		{"invalid import", users, ", overrides: [{db_type: int4, go_type: 'bad type.Foo'}]", "go_type"},
		{"package without import", users, ", overrides: [{db_type: int4, go_type: {package: foo, type: Bar}}]", "go_type"},
		{"malformed type object", users, ", overrides: [{db_type: int4, go_type: {type: 'bad type!!!'}}]", "go_type"},
		{"separate models", users + "\ngenerate: {models: [{schema_dir: aux, output_dir: store, package_name: store}]}", "", "models.output_dir"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := migrationQueries(t, tc.source, tc.options)
			require.ErrorContains(t, migrateWithSQLC(t, path), tc.want)
			require.Equal(t, tc.source, readMigrationFile(t, path))
			require.NoFileExists(t, path+".v1.bak")
		})
	}
}

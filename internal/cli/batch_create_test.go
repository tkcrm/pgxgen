package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBatchCreateTargets(t *testing.T) {
	const cfg = `version: "2"
schemas:
  - name: first
    engine: sqlite
    schema_dir: schema.sql
    models: {output_dir: early, package_name: early}
  - name: batch
    engine: %s
    schema_dir: schema.sql
    %s
    defaults:
      queries_dir: queries
      output_dir: store
      crud:
        methods:
          batch_create: {skip_columns: [id]}
    tables:
      users:
        crud: {methods: {batch_create: null}}
`
	for _, tc := range []struct{ engine, pkg, want string }{
		{"postgresql", "pgx/v4", ""},
		{"postgresql", "pgx/v5", ""},
		{"postgresql", "database/sql", "pgx/v5"},
		{"postgresql", "default", "pgx/v5"},
		{"postgresql", "off", ""},
		{"mysql", "database/sql", "github.com/go-sql-driver/mysql"},
		{"mysql", "pgx/v5", "github.com/go-sql-driver/mysql"},
		{"mysql", "default", "github.com/go-sql-driver/mysql"},
		{"mysql", "off", ""},
		{"sqlite", "database/sql", "not supported for SQLite"},
		{"sqlite", "off", "not supported for SQLite"},
	} {
		t.Run(tc.engine+"/"+tc.pkg, func(t *testing.T) {
			sqlc := "sqlc: {defaults: {sql_package: " + tc.pkg + "}}"
			switch tc.pkg {
			case "default":
				sqlc = "sqlc: {}"
			case "off":
				sqlc = ""
			}
			path := writeFilterProject(t, fmt.Sprintf(cfg, tc.engine, sqlc))
			root := filepath.Dir(path)
			query := filepath.Join(root, "queries", "users_gen.sql")
			for _, cmd := range []string{"validate", "generate --dry-run", "generate"} {
				err := runProject(t, path, cmd)
				if tc.want != "" {
					require.ErrorContains(t, err, tc.want, cmd)
					require.ErrorContains(t, err, "batch_create")
					require.ErrorContains(t, err, "users")
					if tc.engine != "sqlite" {
						require.ErrorContains(t, err, ":copyfrom")
						require.ErrorContains(t, err, "generate crud")
						require.ErrorContains(t, err, "sqlc.defaults.sql_package")
					}
				} else {
					require.NoError(t, err, cmd)
					if cmd == "generate" {
						continue
					}
				}
				for _, name := range []string{"queries", "store", "early", ".pgxgen"} {
					require.NoDirExists(t, filepath.Join(root, name))
				}
			}
			if tc.want == "" && tc.pkg != "off" {
				require.FileExists(t, filepath.Join(root, "store", "copyfrom.go"))
			}
			if tc.engine == "sqlite" {
				require.ErrorContains(t, runProject(t, path, "generate crud"), tc.want)
				return
			}
			require.NoError(t, runProject(t, path, "generate crud"))
			data, err := os.ReadFile(query)
			require.NoError(t, err)
			require.Contains(t, string(data), "BatchCreateUser :copyfrom")
			require.Contains(t, string(data), "INSERT INTO users (name, deleted_at)")
		})
	}
}

func TestCustomBatchCreateWithoutCopyFrom(t *testing.T) {
	path := writeFilterProject(t, `version: "2"
templates: {crud_dir: custom}
schemas:
  - name: app
    engine: mysql
    schema_dir: schema.sql
    sqlc: {defaults: {sql_package: database/sql}}
    defaults: {queries_dir: queries, output_dir: store}
    tables:
      users:
        crud: {methods: {batch_create: {skip_columns: [id, name, deleted_at]}}}
`)
	dir := filepath.Join(filepath.Dir(path), "custom", "mysql")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	tmpl := filepath.Join(dir, "batch_create.sql.tmpl")
	require.NoError(t, os.WriteFile(tmpl, []byte(`-- name: {{ .MethodName }} :exec
INSERT INTO {{ .TableName }} (name) VALUES (?), (?), (':copyfrom');
`), 0o600))
	for _, cmd := range []string{"validate", "generate --dry-run", "generate"} {
		require.NoError(t, runProject(t, path, cmd))
	}
	query := filepath.Join(filepath.Dir(path), "queries", "users_gen.sql")
	before, err := os.ReadFile(query)
	require.NoError(t, err)
	for _, command := range []string{":copyfrom", "\t:copyfrom"} {
		sql := "-- name: {{ .MethodName }} " + command + "\nINSERT INTO {{ .TableName }} (name) VALUES (?);\n"
		require.NoError(t, os.WriteFile(tmpl, []byte(sql), 0o600))
		for _, cmd := range []string{"validate", "generate --dry-run", "generate"} {
			require.ErrorContains(t, runProject(t, path, cmd), "github.com/go-sql-driver/mysql")
		}
		after, err := os.ReadFile(query)
		require.NoError(t, err)
		require.Equal(t, before, after)
	}
}

func TestEmptyBatchCreateColumns(t *testing.T) {
	const cfg = `version: "2"
schemas:
  - name: batch
    engine: postgresql
    schema_dir: schema.sql
    sqlc: {defaults: {sql_package: pgx/v5}}
    defaults: {queries_dir: queries, output_dir: store}
    tables:
      users:
        crud: {methods: {batch_create: {%s}}}
`
	for _, options := range []string{
		"skip_columns: [id, name, deleted_at]",
		"column_values: {id: '42', name: 'NULL', deleted_at: 'NULL'}",
		"skip_columns: [id], column_values: {name: 'NULL', deleted_at: 'NULL'}",
	} {
		t.Run(options, func(t *testing.T) {
			path := writeFilterProject(t, fmt.Sprintf(cfg, options))
			for _, cmd := range []string{"validate", "generate --dry-run", "generate", "generate crud"} {
				err := runProject(t, path, cmd)
				require.ErrorContains(t, err, "crud.methods.batch_create", cmd)
				require.ErrorContains(t, err, "no columns")
				require.NoDirExists(t, filepath.Join(filepath.Dir(path), "queries"))
				require.NoDirExists(t, filepath.Join(filepath.Dir(path), "store"))
			}
		})
	}
}

package codegen_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/codegen/crud"
	"github.com/tkcrm/pgxgen/internal/codegen/naming"
	"github.com/tkcrm/pgxgen/internal/codegen/sqlc"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/engine"
)

func TestCRUDCapabilities(t *testing.T) {
	for _, tc := range []struct {
		engine, placeholder, timestamp, operation string
		sqlOnlyBatch, pgxBatch                    bool
	}{
		{"postgresql", "$1", "now()", "one", true, true},
		{"mysql", "?", "NOW()", "exec", true, false},
		{"sqlite", "?", "datetime('now')", "one", false, false},
	} {
		t.Run(tc.engine, func(t *testing.T) {
			eng, err := engine.New(tc.engine)
			require.NoError(t, err)
			g := crud.New(eng, nil, "")
			columns := []string{"id", "name", "deleted_at"}
			table := config.TableConfig{
				PrimaryColumn: "id",
				SoftDelete:    &config.SoftDeleteConfig{Column: "deleted_at"},
				Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{
					"create": {Returning: "id"},
					"update": {Returning: "id"},
					"delete": {},
					"get":    {},
				}},
			}
			require.NoError(t, g.ValidateMethods("users", "", table, nil, columns))
			data, err := g.GenerateTable("users", "users", table, nil, columns, make(naming.Scope))
			require.NoError(t, err)
			sql := string(data)
			require.Contains(t, sql, "-- name: CreateUser :"+tc.operation)
			require.Contains(t, sql, "-- name: UpdateUser :"+tc.operation)
			if tc.operation == "one" {
				require.Equal(t, 2, strings.Count(sql, "RETURNING id"))
			} else {
				require.NotContains(t, sql, "RETURNING")
			}
			require.Contains(t, sql, "SET deleted_at = "+tc.timestamp+"\nWHERE id="+tc.placeholder+";")
			require.Contains(t, sql, "WHERE id="+tc.placeholder+" AND deleted_at IS NULL")

			table.Crud.Methods = map[string]*config.MethodConfig{"batch_create": {SkipColumns: []string{"id", "deleted_at"}}}
			check := g.ValidateMethods("users", "", table, nil, columns)
			data, err = g.GenerateTable("users", "users", table, nil, columns, make(naming.Scope))
			if tc.sqlOnlyBatch {
				require.NoError(t, check)
				require.NoError(t, err)
				require.Equal(t, "-- name: BatchCreateUser :copyfrom\nINSERT INTO users (name)\nVALUES ("+tc.placeholder+");\n", string(data))
			} else {
				require.ErrorContains(t, check, "not supported for SQLite")
				require.ErrorContains(t, err, "not supported for SQLite")
			}

			for _, pkg := range []string{"", "database/sql", "pgx/v4", "pgx/v5"} {
				schema := &config.SchemaConfig{Engine: tc.engine, Sqlc: &config.SqlcConfig{Defaults: &config.SqlcDefaultsConfig{SqlPackage: pkg}}}
				err := sqlc.CheckBatchDriver(schema)
				if tc.pgxBatch && strings.HasPrefix(pkg, "pgx/") {
					require.NoError(t, err, pkg)
				} else {
					require.ErrorContains(t, err, ":copyfrom", pkg)
				}
			}
		})
	}
}

func TestCustomSoftDeleteTimestamp(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "sqlite")
	require.NoError(t, os.Mkdir(dir, 0o700))
	const tmpl = "-- name: {{ .MethodName }} :exec\nUPDATE {{ .TableName }} SET {{ .SoftDeleteColumn }} = {{ timestamp }} {{ .WhereClause }} AND active = 1;"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "soft_delete.sql.tmpl"), []byte(tmpl), 0o600))
	eng, err := engine.New("sqlite")
	require.NoError(t, err)
	g := crud.New(eng, nil, root)
	table := config.TableConfig{
		PrimaryColumn: "id",
		SoftDelete:    &config.SoftDeleteConfig{Column: "deleted_at"},
		Crud:          &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{"delete": {}}},
	}
	data, err := g.GenerateTable("users", "users", table, nil, []string{"id", "active", "deleted_at"}, make(naming.Scope))
	require.NoError(t, err)
	require.Contains(t, string(data), "SET deleted_at = datetime('now') WHERE id=? AND active = 1;")
}

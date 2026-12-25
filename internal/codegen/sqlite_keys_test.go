package codegen_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/codegen"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
	"gopkg.in/yaml.v3"
)

func sqliteKeysProject(t *testing.T, models, columns, key, methods string, options ...func(*config.SchemaConfig)) (string, *codegen.Orchestrator) {
	t.Helper()
	dir := t.TempDir()
	for _, file := range []string{"go.mod", "go.sum"} {
		data, err := os.ReadFile(filepath.Join("..", "..", file))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, file), data, 0o600))
	}
	ddl := "CREATE TABLE users(" + columns + ");"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "schema.sql"), []byte(ddl), 0o600))
	path := filepath.Join(dir, "pgxgen.yaml")
	shared := ""
	if models == "shared" {
		shared = "models: {output_dir: models, package_name: models, sql_package: database/sql}"
	}
	require.NoError(t, os.WriteFile(path, fmt.Appendf(nil, `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    %s
    sqlc: {defaults: {sql_package: database/sql}}
    defaults: {queries_dir: queries, output_dir: store}
    tables:
      users:
        %s
        crud: {methods: {%s}}
`, shared, key, methods), 0o600))
	cfg, err := config.LoadV2Config(path)
	require.NoError(t, err)
	for _, option := range options {
		option(&cfg.Schemas[0])
	}
	return dir, codegen.NewOrchestrator(logger.New(), cfg, path)
}

func TestSQLiteLossyKeys(t *testing.T) {
	for _, models := range []string{"local", "shared"} {
		for _, tc := range []struct{ name, columns, key, methods, field, column string }{
			{"infer", "id NUMERIC NOT NULL PRIMARY KEY", "infer_primary_key: true", "delete: {}", "infer_primary_key", "id"},
			{"composite", "tenant INTEGER NOT NULL, id dEcImAl(20,0) NOT NULL, PRIMARY KEY(tenant,id)", "infer_primary_key: true", "get: {}", "infer_primary_key", "id"},
			{"date", "id DATE NOT NULL PRIMARY KEY", "infer_primary_key: true", "delete: {}", "infer_primary_key", "id"},
			{"datetime", "id DaTeTiMe NOT NULL PRIMARY KEY", "infer_primary_key: true", "delete: {}", "infer_primary_key", "id"},
			{"timestamp", "tenant INTEGER NOT NULL, id [timestamp](3) NOT NULL, PRIMARY KEY(tenant,id)", "infer_primary_key: true", "get: {}", "infer_primary_key", "id"},
			{"boolean", "id BOOLEAN NOT NULL PRIMARY KEY", "infer_primary_key: true", "delete: {}", "infer_primary_key", "id"},
			{"bool", "id bool(1) NOT NULL PRIMARY KEY", "infer_primary_key: true", "delete: {}", "infer_primary_key", "id"},
			{"boolean cursor", "id INTEGER PRIMARY KEY, flag BOOL NOT NULL", "", "find: {cursor: {columns: [flag, id]}}", "cursor", "flag"},
			{"cursor key", "id NUMERIC NOT NULL PRIMARY KEY", "primary_column: id", "find: {cursor: {columns: [id], direction: DESC}}", "cursor", "id"},
			{"cursor order", "id INTEGER PRIMARY KEY, price DECIMAL(20,2) NOT NULL", "", "find: {cursor: {columns: [price, id], direction: ASC}}", "cursor", "price"},
			{"quoted", `id "NuMeRiC"(20) NOT NULL PRIMARY KEY`, "", "find: {cursor: {columns: [id]}}", "cursor", "id"},
		} {
			t.Run(models+"/"+tc.name, func(t *testing.T) {
				dir, o := sqliteKeysProject(t, models, tc.columns, tc.key, tc.methods)
				err := o.Validate()
				require.ErrorContains(t, err, tc.field)
				require.ErrorContains(t, err, `"`+tc.column+`"`)
				require.ErrorContains(t, err, "INTEGER")
				for _, opts := range []codegen.GenerateOpts{{DryRun: true}, {}} {
					_, err := o.Generate(t.Context(), opts)
					require.ErrorContains(t, err, tc.field)
					require.NoDirExists(t, filepath.Join(dir, "queries"))
					require.NoDirExists(t, filepath.Join(dir, "models"))
					require.NoDirExists(t, filepath.Join(dir, "store"))
				}
			})
		}
	}
}

func TestSQLiteLossyKeyOverride(t *testing.T) {
	for _, decl := range []string{"NUMERIC", "DATETIME", "BOOLEAN"} {
		t.Run(decl, func(t *testing.T) {
			_, o := sqliteKeysProject(t, "shared", "id "+decl+" NOT NULL PRIMARY KEY", "infer_primary_key: true", "delete: {}", func(s *config.SchemaConfig) {
				s.Sqlc.Overrides = &config.SqlcOverridesConfig{
					Columns: []config.SqlcColumnOverride{{Column: "users.id", GoType: "int64"}},
				}
			})
			require.ErrorContains(t, o.Validate(), "INTEGER")
		})
	}
}

func TestSQLiteExplicitKeys(t *testing.T) {
	for _, decl := range []string{"NUMERIC", "DATETIME", "BOOLEAN"} {
		for _, key := range []string{"primary_column: id", "primary_columns: [id]"} {
			t.Run(decl+"/"+key, func(t *testing.T) {
				_, o := sqliteKeysProject(t, "local", "id "+decl+" NOT NULL PRIMARY KEY", key+"\n        infer_primary_key: true", "delete: {}")
				require.NoError(t, o.Validate())
			})
		}
	}
}

func TestSQLiteKeyConversions(t *testing.T) {
	for _, models := range []string{"local", "shared"} {
		for _, tc := range []struct{ decl, typ string }{
			{"TEXT", "bool"},
			{"TEXT", "int64"},
			{"TEXT", "float64"},
			{"VaRChar(8)", "database/sql.NullInt64"},
			{"CLOB", "database/sql.Null[uint]"},
			{"TEXT", "rune"},
			{"REAL", "float32"},
			{"DOUBLE PRECISION", "database/sql.Null[float32]"},
			{"FLOAT", "*float32"},
		} {
			t.Run(models+"/"+tc.decl+"/"+tc.typ, func(t *testing.T) {
				_, o := sqliteKeysProject(t, models, "id "+tc.decl+" NOT NULL PRIMARY KEY", "infer_primary_key: true", "delete: {}", func(s *config.SchemaConfig) {
					s.Sqlc.Overrides = &config.SqlcOverridesConfig{
						Columns: []config.SqlcColumnOverride{{Column: "users.id", GoType: tc.typ}},
					}
				})
				require.ErrorContains(t, o.Validate(), "override")
			})
		}
	}
}

func TestSQLiteKeyOverrideNullability(t *testing.T) {
	// sqlc only uses inline constraints for nullable overrides. Shared
	// models use the actual column nullability from the catalog.
	for _, models := range []string{"local", "shared"} {
		for _, tc := range []struct {
			columns, dbType, typ  string
			nullable, sqlc, model bool
		}{
			{"id TEXT PRIMARY KEY", "TEXT", "bool", false, true, false},
			{"id TEXT PRIMARY KEY", "TEXT", "bool", true, false, true},
			{"id INTEGER, PRIMARY KEY(id)", "INTEGER", "float64", true, true, false},
			{"id INTEGER, PRIMARY KEY(id)", "INTEGER", "float64", false, false, true},
			{"id INTEGER NOT NULL, PRIMARY KEY(id)", "INTEGER", "float64", true, false, false},
		} {
			t.Run(fmt.Sprintf("%s/%s/nullable=%t", models, tc.columns, tc.nullable), func(t *testing.T) {
				_, o := sqliteKeysProject(t, models, tc.columns, "infer_primary_key: true", "delete: {}", func(s *config.SchemaConfig) {
					s.Sqlc.Overrides = &config.SqlcOverridesConfig{
						Types: []config.SqlcTypeOverride{{DbType: tc.dbType, GoType: tc.typ, Nullable: tc.nullable}},
					}
				})
				err := o.Validate()
				if tc.sqlc || models == "shared" && tc.model {
					require.ErrorContains(t, err, tc.typ)
				} else {
					require.NoError(t, err)
				}
			})
		}
	}
}

func TestSQLiteIntegerKeyClient(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles a generated module")
	}
	for _, models := range []string{"local", "shared"} {
		t.Run(models, func(t *testing.T) {
			dir, o := sqliteKeysProject(t, models, "id INTEGER PRIMARY KEY, score NUMERIC NOT NULL", "infer_primary_key: true",
				"find: {cursor: {columns: [id], direction: DESC}}, delete: {}")
			_, err := o.Generate(t.Context(), codegen.GenerateOpts{})
			require.NoError(t, err)
			testSQLiteKeyClient(t, dir, "sqlite_keys_test.go")
		})
	}
}

func testSQLiteKeyClient(t *testing.T, dir, fixture string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", fixture))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "store", fixture), data, 0o600))
	cmd := exec.CommandContext(t.Context(), "go", "test", "-mod=readonly", "-count=1", "./store")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
}

func TestSQLiteIntegerKeyOverrides(t *testing.T) {
	for _, models := range []string{"local", "shared"} {
		for _, tc := range []struct{ name, sqlc, model, localWant, sharedWant string }{
			{"column", "columns: [{column: users.id, go_type: float64}]", "", "float64", "float64"},
			{"bool", "columns: [{column: users.id, go_type: bool}]", "", "bool", "bool"},
			{"nullable bool", "columns: [{column: users.id, go_type: {import: database/sql, type: NullBool}}]", "", "sql.NullBool", "sql.NullBool"},
			{"generic bool", "", "sql.Null[bool]", "", "sql.Null[bool]"},
			{"nullable float", "columns: [{column: users.id, go_type: database/sql.NullFloat64}]", "", "sql.NullFloat64", "sql.NullFloat64"},
			{"nullable float map", "columns: [{column: users.id, go_type: {import: database/sql, type: NullFloat64}}]", "", "sql.NullFloat64", "sql.NullFloat64"},
			{"generic float", "columns: [{column: users.id, go_type: 'database/sql.Null[float64]'}]", "", "sql.Null[float64]", "sql.Null[float64]"},
			{"generic model", "", "sql.Null[float32]", "", "sql.Null[float32]"},
			{"custom nullable", "columns: [{column: users.id, go_type: example.org/sql.NullFloat64}]", "", "", ""},
			{"wildcard", "columns: [{column: '*.id', go_type: float32}]", "", "float32", "float32"},
			{"type", "types: [{db_type: INTEGER, go_type: {type: float32}}]", "", "float32", "float32"},
			{"safe column wins", "types: [{db_type: INTEGER, go_type: float32}], columns: [{column: users.id, go_type: int64}]", "float64", "", ""},
			{"qualified column", "columns: [{column: users.id, go_type: float64}, {column: main.users.id, go_type: int64}]", "", "float64", ""},
			{"nullable only", "types: [{db_type: INTEGER, nullable: true, go_type: float64}]", "", "", ""},
			{"other column", "columns: [{column: users.other, go_type: float64}]", "", "", ""},
			{"custom", "columns: [{column: users.id, go_type: example.org/values.ID}]", "", "", ""},
			{"model", "", "float64", "", "float64"},
			{"case", "types: [{db_type: integer, go_type: float32}]", "", "", "float32"},
		} {
			want := tc.localWant
			if models == "shared" {
				want = tc.sharedWant
			}
			for _, mode := range []string{"infer_primary_key", "cursor"} {
				t.Run(models+"/"+tc.name+"/"+mode, func(t *testing.T) {
					key, methods := "infer_primary_key: true", "delete: {}"
					if mode == "cursor" {
						key, methods = "primary_column: id", "find: {cursor: {columns: [id]}}"
					}
					_, o := sqliteKeysProject(t, models, "id INTEGER PRIMARY KEY, other INTEGER NOT NULL", key, methods, func(s *config.SchemaConfig) {
						require.NoError(t, yaml.Unmarshal([]byte("{"+tc.sqlc+"}"), &s.Sqlc.Overrides))
						if s.Models != nil && tc.model != "" {
							s.Models.TypeOverrides = []config.TypeOverrideConfig{{SqlType: "integer", GoType: tc.model}}
						}
					})
					err := o.Validate()
					if want == "" {
						require.NoError(t, err)
						return
					}
					require.ErrorContains(t, err, mode)
					require.ErrorContains(t, err, want)
					require.ErrorContains(t, err, "int64")
				})
			}
		}
	}
}

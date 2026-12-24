package crud

import (
	"os"
	"path/filepath"
	"testing"

	sqlcpkg "github.com/sqlc-dev/sqlc/pkg/cli"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/codegen/naming"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/engine"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
	"gopkg.in/yaml.v3"
)

func newTestGenerator(t *testing.T, engineName string) *Generator {
	t.Helper()
	eng, err := engine.New(engineName)
	require.NoError(t, err)
	return New(eng, nil, "")
}

func generateTable(t *testing.T, engineName, tableName string, tableConfig config.TableConfig, defaultCrud *config.CrudDefaultsConfig, columns []string) string {
	t.Helper()
	gen := newTestGenerator(t, engineName)
	result, err := gen.GenerateTable(tableName, tableName, tableConfig, defaultCrud, columns, make(naming.Scope))
	require.NoError(t, err)
	return string(result)
}

var testColumns = []string{"id", "name", "email", "created_at", "updated_at"}

func TestBatchCreate_Basic(t *testing.T) {
	tests := []struct {
		name     string
		engine   string
		contains []string
	}{
		{
			name:   "postgresql",
			engine: "postgresql",
			contains: []string{
				"-- name: BatchCreateUser :copyfrom",
				"INSERT INTO users (id, name, email, created_at, updated_at)",
				"VALUES ($1, $2, $3, $4, $5);",
			},
		},
		{
			name:   "mysql",
			engine: "mysql",
			contains: []string{
				"-- name: BatchCreateUser :copyfrom",
				"INSERT INTO users (id, name, email, created_at, updated_at)",
				"VALUES (?, ?, ?, ?, ?);",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tableConfig := config.TableConfig{
				Crud: &config.TableCrudConfig{
					Methods: map[string]*config.MethodConfig{
						"batch_create": {},
					},
				},
			}

			result := generateTable(t, tt.engine, "users", tableConfig, nil, testColumns)

			for _, expected := range tt.contains {
				assert.Contains(t, result, expected)
			}
		})
	}
}

func TestGenerateTable_SingleTrailingNewline(t *testing.T) {
	tests := []struct {
		name    string
		methods map[string]*config.MethodConfig
	}{
		{
			name:    "single method",
			methods: map[string]*config.MethodConfig{"create": {}},
		},
		{
			name: "multiple methods",
			methods: map[string]*config.MethodConfig{
				"create": {},
				"update": {},
				"delete": {},
				"get":    {},
				"find":   {},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tableConfig := config.TableConfig{
				PrimaryColumn: "id",
				Crud:          &config.TableCrudConfig{Methods: tt.methods},
			}

			gen := newTestGenerator(t, "postgresql")
			data, err := gen.GenerateTable("users", "users", tableConfig, nil, testColumns, make(naming.Scope))
			require.NoError(t, err)
			require.NotEmpty(t, data)

			assert.Equal(t, byte('\n'), data[len(data)-1], "file must end with newline")
			assert.NotEqual(t, byte('\n'), data[len(data)-2], "file must not end with blank line")
		})
	}
}

func TestBatchCreate_UnsupportedSQLite(t *testing.T) {
	tableConfig := config.TableConfig{
		Crud: &config.TableCrudConfig{
			Methods: map[string]*config.MethodConfig{
				"batch_create": {},
			},
		},
	}

	gen := newTestGenerator(t, "sqlite")
	_, err := gen.GenerateTable("users", "users", tableConfig, nil, testColumns, make(naming.Scope))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "batch_create is not supported for SQLite")
}

func TestBatchCreate_SkipColumns(t *testing.T) {
	tableConfig := config.TableConfig{
		Crud: &config.TableCrudConfig{
			Methods: map[string]*config.MethodConfig{
				"batch_create": {
					SkipColumns: []string{"id", "created_at", "updated_at"},
				},
			},
		},
	}

	result := generateTable(t, "postgresql", "users", tableConfig, nil, testColumns)

	assert.Contains(t, result, "-- name: BatchCreateUser :copyfrom")
	assert.Contains(t, result, "INSERT INTO users (name, email)")
	assert.Contains(t, result, "VALUES ($1, $2);")
	assert.NotContains(t, result, "id")
	assert.NotContains(t, result, "created_at")
	assert.NotContains(t, result, "updated_at")
}

func TestBatchCreate_ColumnValues(t *testing.T) {
	tableConfig := config.TableConfig{
		Crud: &config.TableCrudConfig{
			Methods: map[string]*config.MethodConfig{
				"batch_create": {
					SkipColumns: []string{"id"},
					ColumnValues: map[string]string{
						"created_at": "now()",
					},
				},
			},
		},
	}

	result := generateTable(t, "postgresql", "users", tableConfig, nil, testColumns)

	assert.Contains(t, result, "-- name: BatchCreateUser :copyfrom")
	// created_at should be excluded because column_values can't work with copyfrom
	assert.NotContains(t, result, "created_at")
	assert.NotContains(t, result, "now()")
	assert.Contains(t, result, "INSERT INTO users (name, email, updated_at)")
	assert.Contains(t, result, "VALUES ($1, $2, $3);")
}

func TestBatchCreate_CustomName(t *testing.T) {
	tableConfig := config.TableConfig{
		Crud: &config.TableCrudConfig{
			Methods: map[string]*config.MethodConfig{
				"batch_create": {
					Name: "InsertBulkUsers",
				},
			},
		},
	}

	result := generateTable(t, "postgresql", "users", tableConfig, nil, testColumns)

	assert.Contains(t, result, "-- name: InsertBulkUsers :copyfrom")
}

func TestSchemaQualifiedTableName(t *testing.T) {
	tableConfig := config.TableConfig{
		PrimaryColumn: "id",
		Crud: &config.TableCrudConfig{
			Methods: map[string]*config.MethodConfig{
				"create": {Returning: "*"},
				"get":    {},
			},
		},
	}

	gen := newTestGenerator(t, "postgresql")
	// sqlTableName is schema-qualified, goName is schema-prefixed for Go identifiers
	result, err := gen.GenerateTable("shop.orders", "shop_orders", tableConfig, nil, testColumns, make(naming.Scope))
	require.NoError(t, err)
	sql := string(result)

	// SQL should use schema-qualified table name
	assert.Contains(t, sql, "INSERT INTO shop.orders")
	assert.Contains(t, sql, "SELECT * FROM shop.orders")

	// Go method names should use schema-prefixed name
	assert.Contains(t, sql, "-- name: CreateShopOrder :one")
	assert.Contains(t, sql, "-- name: GetShopOrder :one")
}

func TestSchemaQualifiedGetTableColumns(t *testing.T) {
	cat := &catalog.Catalog{
		DefaultSchema: "public",
		Schemas: []*catalog.Schema{
			{
				Name: "public",
				Tables: []*catalog.Table{
					{Name: "users", Schema: "public", Columns: []*catalog.Column{
						{Name: "id"}, {Name: "name"},
					}},
				},
			},
			{
				Name: "shop",
				Tables: []*catalog.Table{
					{Name: "orders", Schema: "shop", Columns: []*catalog.Column{
						{Name: "id"}, {Name: "total"}, {Name: "user_id"},
					}},
				},
			},
		},
	}

	// Bare name — searches all schemas, finds first match
	cols := GetTableColumns(cat, "users")
	assert.Equal(t, []string{"id", "name"}, cols)

	// Schema-qualified — matches only the specific schema
	cols = GetTableColumns(cat, "shop.orders")
	assert.Equal(t, []string{"id", "total", "user_id"}, cols)

	// Schema-qualified — wrong schema returns nil
	cols = GetTableColumns(cat, "public.orders")
	assert.Nil(t, cols)
}

func TestBatchCreate_ExcludeTableName(t *testing.T) {
	tableConfig := config.TableConfig{
		Crud: &config.TableCrudConfig{
			Methods: map[string]*config.MethodConfig{
				"batch_create": {},
			},
		},
	}

	defaultCrud := &config.CrudDefaultsConfig{
		ExcludeTableName: true,
	}

	result := generateTable(t, "postgresql", "users", tableConfig, defaultCrud, testColumns)

	assert.Contains(t, result, "-- name: BatchCreate :copyfrom")
}

// TestBatchCreate_SqlcIntegration verifies that sqlc can process the generated batch_create SQL.
// Note: :copyfrom is only supported by pgx (PostgreSQL) and go-sql-driver/mysql.
// SQLite does not support :copyfrom in sqlc.
// MySQL :copyfrom does not support TIMESTAMP columns.
func TestBatchCreate_SqlcIntegration(t *testing.T) {
	tests := []struct {
		name       string
		engine     string
		schema     string
		columns    []string
		skipCols   []string
		sqlPackage string
		sqlDriver  string
	}{
		{
			name:   "postgresql",
			engine: "postgresql",
			schema: `CREATE TABLE users (
	id UUID NOT NULL PRIMARY KEY,
	name VARCHAR(255) NOT NULL,
	email VARCHAR(255) NOT NULL,
	created_at TIMESTAMP NOT NULL DEFAULT now(),
	updated_at TIMESTAMP
);`,
			columns:    []string{"id", "name", "email", "created_at", "updated_at"},
			skipCols:   []string{"id"},
			sqlPackage: "pgx/v5",
		},
		{
			name:   "mysql",
			engine: "mysql",
			// MySQL copyfrom does not support TIMESTAMP columns
			schema: `CREATE TABLE users (
	id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
	name VARCHAR(255) NOT NULL,
	email VARCHAR(255) NOT NULL,
	is_active BOOLEAN NOT NULL DEFAULT FALSE
);`,
			columns:   []string{"id", "name", "email", "is_active"},
			skipCols:  []string{"id"},
			sqlDriver: "github.com/go-sql-driver/mysql",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := t.TempDir()

			// Create directory structure
			schemaDir := filepath.Join(tmpDir, "schema")
			queriesDir := filepath.Join(tmpDir, "queries")
			outputDir := filepath.Join(tmpDir, "output")
			require.NoError(t, os.MkdirAll(schemaDir, 0o755))
			require.NoError(t, os.MkdirAll(queriesDir, 0o755))
			require.NoError(t, os.MkdirAll(outputDir, 0o755))

			// Write schema
			require.NoError(t, os.WriteFile(
				filepath.Join(schemaDir, "schema.sql"),
				[]byte(tt.schema),
				0o644,
			))

			// Generate batch_create SQL
			tableConfig := config.TableConfig{
				Crud: &config.TableCrudConfig{
					Methods: map[string]*config.MethodConfig{
						"batch_create": {
							SkipColumns: tt.skipCols,
						},
					},
				},
			}

			sql := generateTable(t, tt.engine, "users", tableConfig, nil, tt.columns)
			require.NotEmpty(t, sql)

			// Write generated SQL
			require.NoError(t, os.WriteFile(
				filepath.Join(queriesDir, "users_gen.sql"),
				[]byte(sql),
				0o644,
			))

			// Build sqlc.yaml
			type sqlcGenGo struct {
				Out        string `yaml:"out"`
				Package    string `yaml:"package"`
				SqlPackage string `yaml:"sql_package,omitempty"`
				SqlDriver  string `yaml:"sql_driver,omitempty"`
			}
			type sqlcGen struct {
				Go sqlcGenGo `yaml:"go"`
			}
			type sqlcSQL struct {
				Schema  string  `yaml:"schema"`
				Queries string  `yaml:"queries"`
				Engine  string  `yaml:"engine"`
				Gen     sqlcGen `yaml:"gen"`
			}
			type sqlcConfig struct {
				Version string    `yaml:"version"`
				SQL     []sqlcSQL `yaml:"sql"`
			}

			cfg := sqlcConfig{
				Version: "2",
				SQL: []sqlcSQL{
					{
						Schema:  "schema",
						Queries: "queries",
						Engine:  tt.engine,
						Gen: sqlcGen{
							Go: sqlcGenGo{
								Out:        "output",
								Package:    "output",
								SqlPackage: tt.sqlPackage,
								SqlDriver:  tt.sqlDriver,
							},
						},
					},
				},
			}

			cfgData, err := yaml.Marshal(cfg)
			require.NoError(t, err)

			sqlcPath := filepath.Join(tmpDir, "sqlc.yaml")
			require.NoError(t, os.WriteFile(sqlcPath, cfgData, 0o644))

			// Run sqlc
			exitCode := sqlcpkg.Run([]string{"generate", "-f", sqlcPath})
			assert.Equal(t, 0, exitCode, "sqlc generate should succeed for engine %s", tt.engine)

			// Verify output files were generated
			entries, err := os.ReadDir(outputDir)
			require.NoError(t, err)
			assert.NotEmpty(t, entries, "sqlc should generate output files")
		})
	}
}

func TestDefaultMethodNames(t *testing.T) {
	g := newTestGenerator(t, "postgresql")
	g.renames = map[string]string{"account": "Customer"}
	for _, tc := range []struct{ method, table, want string }{
		{"get", "categories", "GetCategory"},
		{"batch_create", "people", "BatchCreatePerson"},
		{"update", "shop_orders", "UpdateShopOrder"},
		{"get", "user_id_tokens", "GetUserIDToken"},
		{"get", "accounts", "GetCustomer"},
		{"delete", "campus", "DeleteCampus"},
		{"find", "categories", "FindCategories"},
		{"total", "audit_ids", "TotalAuditIds"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			require.Equal(t, tc.want, g.defaultMethodName(tc.method, tc.table, nil))
		})
	}
}

func TestCRUDMethodNameOverrides(t *testing.T) {
	g := newTestGenerator(t, "postgresql")
	cfg := config.TableConfig{Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{
		"exists": {}, "get": {Name: "LoadByID"},
	}}}
	defaults := &config.CrudDefaultsConfig{ExcludeTableName: true}
	sql, err := g.GenerateTable("categories", "categories", cfg, defaults, testColumns, make(naming.Scope))
	require.NoError(t, err)
	require.Contains(t, string(sql), "-- name: Exists ")
	require.Contains(t, string(sql), "-- name: LoadByID ")
	cfg.Crud.Methods["get"].Name = "Exists"
	_, err = g.GenerateTable("categories", "categories", cfg, defaults, testColumns, make(naming.Scope))
	require.ErrorContains(t, err, "conflicts")
}

func TestReadFilters(t *testing.T) {
	for _, tc := range []struct{ engine, first, second string }{
		{"postgresql", "$1", "$2"},
		{"mysql", "?", "?"},
		{"sqlite", "?", "?"},
	} {
		t.Run(tc.engine, func(t *testing.T) {
			t.Parallel()
			table := config.TableConfig{
				PrimaryColumn: "id",
				SoftDelete:    &config.SoftDeleteConfig{Column: "deleted_at"},
				Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{
					"get":    {},
					"exists": {},
					"find": {Where: map[string]config.WhereParamConfig{
						"email": {Operator: "LIKE"},
						"name":  {Value: "'alice'"},
						"role":  {},
					}},
				}},
			}
			sql := generateTable(t, tc.engine, "users", table, nil, testColumns)
			assert.Contains(t, sql, "FROM users WHERE id="+tc.first+" AND deleted_at IS NULL LIMIT 1")
			assert.Contains(t, sql, "EXISTS (SELECT 1 FROM users WHERE deleted_at IS NULL LIMIT 1)")
			assert.Contains(t, sql, "WHERE email LIKE "+tc.first+" AND name = 'alice' AND role="+tc.second+" AND deleted_at IS NULL")
			table.Crud.Methods["exists"].Where = map[string]config.WhereParamConfig{"id": {}}
			table.PrimaryColumn = ""
			sql = generateTable(t, tc.engine, "users", table, nil, testColumns)
			assert.Contains(t, sql, "EXISTS (SELECT 1 FROM users WHERE id="+tc.first+" AND deleted_at IS NULL LIMIT 1)")
			assert.Contains(t, sql, "SELECT * FROM users WHERE deleted_at IS NULL LIMIT 1")
		})
	}
}

func TestMySQLWritesWithReturning(t *testing.T) {
	table := config.TableConfig{PrimaryColumn: "id", Crud: &config.TableCrudConfig{
		Methods: map[string]*config.MethodConfig{
			"create": {Returning: "*"},
			"update": {Returning: "*"},
		},
	}}
	sql := generateTable(t, "mysql", "users", table, nil, testColumns)
	require.Contains(t, sql, "-- name: CreateUser :exec")
	require.Contains(t, sql, "-- name: UpdateUser :exec")
	require.NotContains(t, sql, "RETURNING")
}

func TestExplicitFiltersAndPlaceholders(t *testing.T) {
	table := config.TableConfig{
		PrimaryColumn: "id",
		SoftDelete:    &config.SoftDeleteConfig{Column: "deleted_at"},
		Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{
			"find": {
				Where: map[string]config.WhereParamConfig{
					"age":         {Operator: ">=", Value: "$2"},
					"archived_at": {Value: "IS NULL"},
					"score":       {Value: ">= 1"},
					"status":      {Operator: "IN"},
				},
				WhereAdditional: []string{"role = 'x' OR role = '$3'", "created_at < $4::timestamp"},
				Limit:           true,
			},
			"delete": {WhereAdditional: []string{"role = 'x' OR role = 'y'"}},
		}},
	}
	sql := generateTable(t, "postgresql", "users", table, nil, testColumns)
	assert.Contains(t, sql, "WHERE age >= $2 AND archived_at IS NULL AND score >= 1 AND status IN ($1)")
	assert.Contains(t, sql, "AND (role = 'x' OR role = '$3') AND (created_at < $4::timestamp) AND deleted_at IS NULL LIMIT $3 OFFSET $5")
	assert.Contains(t, sql, "WHERE id=$1 AND (role = 'x' OR role = 'y')")
}

func TestCursorTemplateSnapshot(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "postgresql", "find.sql.tmpl")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	const template = "-- name: {{ .MethodName }} :many\nSELECT * FROM users {{ .ReadWhere }} {{ .OrderClause }} {{ .LimitClause }};\n"
	require.NoError(t, os.WriteFile(path, []byte(template), 0o600))
	users := &catalog.Table{
		Name: "users", Schema: "public",
		Columns:    []*catalog.Column{{Name: "id", NotNull: true, IsPrimary: true}},
		PrimaryKey: &catalog.PrimaryKey{Columns: []string{"id"}},
	}
	cat := &catalog.Catalog{Schemas: []*catalog.Schema{{Name: "public", Tables: []*catalog.Table{users}}}}
	eng, err := engine.New("postgresql")
	require.NoError(t, err)
	g := New(eng, nil, root).ForTable(cat, users)
	cfg := config.TableConfig{Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{
		"find": {Name: "Page", Cursor: &config.CursorConfig{Columns: []string{"id"}}},
	}}}
	methods, err := g.PrepareMethods("users", "public", cfg, nil, []string{"id"})
	require.NoError(t, err)
	require.Len(t, methods, 2)
	require.Equal(t, path, methods[0].CustomPath)
	require.Equal(t, path, methods[1].CustomPath)
	require.False(t, methods[0].CursorAfter)
	require.True(t, methods[1].CursorAfter)
	require.NoError(t, os.WriteFile(path, []byte("{{broken"), 0o600))
	sql, err := g.RenderMethods("users", methods, make(naming.Scope))
	require.NoError(t, err)
	require.Contains(t, string(sql), "-- name: Page :many")
	require.Contains(t, string(sql), "-- name: PageAfter :many\nSELECT * FROM users WHERE id < $1 ORDER BY id DESC LIMIT $2;")
}

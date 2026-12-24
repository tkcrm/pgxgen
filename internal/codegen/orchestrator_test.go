package codegen

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

const testSchemaSQL = `CREATE TABLE users (
  id TEXT PRIMARY KEY,
  email TEXT NOT NULL,
  name TEXT NOT NULL,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
`

// setupTestProject writes a minimal SQL schema to a temp dir and returns
// (configDir, configPath). The configPath file itself is not written —
// tests construct V2Config in code and pass configPath only so the
// orchestrator can derive configDir from it.
func setupTestProject(t *testing.T) (string, string) {
	t.Helper()
	tmp := t.TempDir()
	migrationsDir := filepath.Join(tmp, "sql", "migrations")
	require.NoError(t, os.MkdirAll(migrationsDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(migrationsDir, "001_init.sql"), []byte(testSchemaSQL), 0o644))
	return tmp, filepath.Join(tmp, "pgxgen.yaml")
}

func newTestConfig(withSqlc bool) *config.V2Config {
	cfg := &config.V2Config{
		Version: "2",
		Schemas: []config.SchemaConfig{
			{
				Name:      "main",
				Engine:    "sqlite",
				SchemaDir: "sql/migrations",
				Defaults: &config.DefaultsConfig{
					QueriesDirPrefix: "sql/queries",
					OutputDirPrefix:  "internal/store/repos",
					Crud: &config.CrudDefaultsConfig{
						Methods: map[string]*config.MethodConfig{
							"get":    {},
							"delete": {},
						},
					},
				},
				Tables: map[string]config.TableConfig{
					"users": {
						PrimaryColumn: "id",
						Crud: &config.TableCrudConfig{
							Methods: map[string]*config.MethodConfig{
								"get":    {},
								"delete": {},
							},
						},
					},
				},
			},
		},
	}
	if withSqlc {
		cfg.Schemas[0].Sqlc = &config.SqlcConfig{
			Defaults: &config.SqlcDefaultsConfig{
				SqlPackage:    "database/sql",
				EmitInterface: true,
			},
		}
	}
	return cfg
}

// sqlc must see the staged queries even on a fresh project without
// pre-existing query directories.
func TestGenerate_CrudWrittenBeforeSqlc(t *testing.T) {
	tmp, configPath := setupTestProject(t)
	cfg := newTestConfig(true)

	queriesPath := filepath.Join(tmp, "sql", "queries", "users")
	require.NoDirExists(t, queriesPath, "queries dir must not pre-exist — this is the fresh-project scenario")

	orch := NewOrchestrator(logger.New(), cfg, configPath)
	_, err := orch.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err, "Generate must succeed on a fresh project")

	assert.FileExists(t, filepath.Join(queriesPath, "users_gen.sql"), "CRUD SQL must be written")

	sqlcOutDir := filepath.Join(tmp, "internal", "store", "repos", "users")
	assert.DirExists(t, sqlcOutDir, "sqlc must have produced its output directory")
	assert.FileExists(t, filepath.Join(sqlcOutDir, "models.go"), "without models config sqlc owns the models")

	entries, err := os.ReadDir(sqlcOutDir)
	require.NoError(t, err)
	var goFiles []string
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".go" {
			goFiles = append(goFiles, e.Name())
		}
	}
	assert.NotEmpty(t, goFiles, "sqlc must have generated at least one .go file in %s", sqlcOutDir)
}

// TestGenerate_SchemaQualifiedTableNames verifies that when table keys
// contain a schema prefix (e.g. "myschema.users"), CRUD SQL uses the
// schema-qualified name in SQL statements and schema-prefixed Go name for paths.
func TestGenerate_SchemaQualifiedTableNames(t *testing.T) {
	tmp := t.TempDir()
	migrationsDir := filepath.Join(tmp, "sql", "migrations")
	require.NoError(t, os.MkdirAll(migrationsDir, 0o755))

	schemaSQL := `CREATE SCHEMA myschema;
CREATE TABLE myschema.users (
  id TEXT PRIMARY KEY,
  email TEXT NOT NULL,
  name TEXT NOT NULL
);`
	require.NoError(t, os.WriteFile(filepath.Join(migrationsDir, "001_init.sql"), []byte(schemaSQL), 0o644))

	configPath := filepath.Join(tmp, "pgxgen.yaml")
	cfg := &config.V2Config{
		Version: "2",
		Schemas: []config.SchemaConfig{
			{
				Name:      "main",
				Engine:    "postgresql",
				SchemaDir: "sql/migrations",
				Defaults: &config.DefaultsConfig{
					QueriesDirPrefix: "sql/queries",
					OutputDirPrefix:  "internal/store/repos",
				},
				Tables: map[string]config.TableConfig{
					"myschema.users": {
						PrimaryColumn: "id",
						Crud: &config.TableCrudConfig{
							Methods: map[string]*config.MethodConfig{
								"get":    {},
								"create": {Returning: "*"},
							},
						},
					},
				},
			},
		},
	}

	orch := NewOrchestrator(logger.New(), cfg, configPath)
	_, err := orch.Generate(t.Context(), GenerateOpts{Targets: []string{"crud"}})
	require.NoError(t, err)

	// File should use schema-prefixed Go name for path
	sqlPath := filepath.Join(tmp, "sql", "queries", "myschema_users", "myschema_users_gen.sql")
	assert.FileExists(t, sqlPath, "CRUD SQL file should use schema-prefixed Go name for path")

	// Schema-qualified dot path should NOT exist
	assert.NoFileExists(t, filepath.Join(tmp, "sql", "queries", "myschema.users", "myschema.users_gen.sql"))
	// Bare name path should NOT exist either (schema prefix required)
	assert.NoFileExists(t, filepath.Join(tmp, "sql", "queries", "users", "users_gen.sql"))

	// SQL content should use schema-qualified name
	data, err := os.ReadFile(sqlPath)
	require.NoError(t, err)
	content := string(data)
	assert.Contains(t, content, "myschema.users", "SQL should contain schema-qualified table name")
	assert.Contains(t, content, "INSERT INTO myschema.users", "INSERT should use schema-qualified name")
	assert.Contains(t, content, "SELECT * FROM myschema.users", "SELECT should use schema-qualified name")

	// Method names should use schema-prefixed Go name
	assert.Contains(t, content, "CreateMyschemaUser", "method name should use schema-prefixed name")
	assert.Contains(t, content, "GetMyschemaUser", "method name should use schema-prefixed name")
}

// TestGenerate_SameNameTablesInDifferentSchemas verifies that two tables
// with the same bare name in different schemas produce distinct output files,
// method names, and SQL with correct schema qualification.
func TestGenerate_SameNameTablesInDifferentSchemas(t *testing.T) {
	tmp := t.TempDir()
	migrationsDir := filepath.Join(tmp, "sql", "migrations")
	require.NoError(t, os.MkdirAll(migrationsDir, 0o755))

	schemaSQL := `CREATE SCHEMA shop;
CREATE TABLE orders (
  id TEXT PRIMARY KEY,
  total TEXT NOT NULL
);
CREATE TABLE shop.orders (
  id TEXT PRIMARY KEY,
  amount TEXT NOT NULL
);`
	require.NoError(t, os.WriteFile(filepath.Join(migrationsDir, "001_init.sql"), []byte(schemaSQL), 0o644))

	configPath := filepath.Join(tmp, "pgxgen.yaml")
	cfg := &config.V2Config{
		Version: "2",
		Schemas: []config.SchemaConfig{
			{
				Name:      "main",
				Engine:    "postgresql",
				SchemaDir: "sql/migrations",
				Defaults: &config.DefaultsConfig{
					QueriesDirPrefix: "sql/queries",
					OutputDirPrefix:  "internal/store/repos",
				},
				Tables: map[string]config.TableConfig{
					"orders": {
						PrimaryColumn: "id",
						Crud: &config.TableCrudConfig{
							Methods: map[string]*config.MethodConfig{
								"get":    {},
								"create": {Returning: "*"},
							},
						},
					},
					"shop.orders": {
						PrimaryColumn: "id",
						Crud: &config.TableCrudConfig{
							Methods: map[string]*config.MethodConfig{
								"get":    {},
								"create": {Returning: "*"},
							},
						},
					},
				},
			},
		},
	}

	orch := NewOrchestrator(logger.New(), cfg, configPath)
	_, err := orch.Generate(t.Context(), GenerateOpts{Targets: []string{"crud"}})
	require.NoError(t, err)

	// Public schema table — bare name paths
	publicPath := filepath.Join(tmp, "sql", "queries", "orders", "orders_gen.sql")
	assert.FileExists(t, publicPath)

	// Shop schema table — schema-prefixed paths
	shopPath := filepath.Join(tmp, "sql", "queries", "shop_orders", "shop_orders_gen.sql")
	assert.FileExists(t, shopPath)

	// Verify public schema SQL
	publicData, err := os.ReadFile(publicPath)
	require.NoError(t, err)
	publicSQL := string(publicData)
	assert.Contains(t, publicSQL, "SELECT * FROM orders")
	assert.Contains(t, publicSQL, "INSERT INTO orders")
	assert.Contains(t, publicSQL, "-- name: CreateOrder :one")
	assert.Contains(t, publicSQL, "-- name: GetOrder :one")

	// Verify shop schema SQL
	shopData, err := os.ReadFile(shopPath)
	require.NoError(t, err)
	shopSQL := string(shopData)
	assert.Contains(t, shopSQL, "SELECT * FROM shop.orders")
	assert.Contains(t, shopSQL, "INSERT INTO shop.orders")
	assert.Contains(t, shopSQL, "-- name: CreateShopOrder :one")
	assert.Contains(t, shopSQL, "-- name: GetShopOrder :one")
}

func TestDryRunMatchesGeneration(t *testing.T) {
	root, path := setupTestProject(t)
	cfg := newTestConfig(true)
	s := &cfg.Schemas[0]
	s.Models = &config.ModelsConfig{OutputDir: "internal/domain", PackageName: "domain", SqlPackage: "database/sql"}
	s.Sqlc.KeepGeneratedConfig = true
	s.Defaults.Crud.AutoClean = true
	o := NewOrchestrator(logger.New(), cfg, path)

	// A full preview needs the same module import as generation.
	_, err := o.Generate(t.Context(), GenerateOpts{DryRun: true})
	require.ErrorContains(t, err, "go.mod")
	require.NoError(t, os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.org/demo\n"), 0o600))
	preview := previewAndGenerate(t, root, o)
	files := projectTree(t, root)
	require.Contains(t, files[usersGo], "example.org/demo/internal/domain")
	require.Contains(t, files["internal/domain/models.go"], "type User struct")
	require.Contains(t, files, ".pgxgen/"+manifestName(o.configName))
	for _, r := range preview {
		require.Equal(t, ActionCreate, r.Action, r.Path)
	}
	delete(s.Tables["users"].Crud.Methods, "get")
	previewAndGenerate(t, root, o)
	for _, r := range previewAndGenerate(t, root, o) {
		require.Equal(t, ActionUnchanged, r.Action, r.Path)
	}
}

func previewAndGenerate(t *testing.T, root string, o *Orchestrator) []GenerationResult {
	t.Helper()
	untouched := unchangedProject(t, root)
	preview, err := o.Generate(t.Context(), GenerateOpts{DryRun: true})
	require.NoError(t, err)
	untouched()
	actual, err := o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	require.NotEmpty(t, actual)
	require.Len(t, preview, len(actual))
	for i, r := range actual {
		require.Equal(t, r.Path, preview[i].Path)
		require.Equal(t, r.Action, preview[i].Action, r.Path)
		require.Equal(t, r.Content, preview[i].Content, r.Path)
		require.Equal(t, r.Existing, preview[i].Existing, r.Path)
	}
	return preview
}

// TestGenerate_CrudOnlyTargetSkipsSqlc verifies the crud-only target
// writes CRUD files and does not invoke sqlc.
func TestGenerate_CrudOnlyTargetSkipsSqlc(t *testing.T) {
	tmp, configPath := setupTestProject(t)
	cfg := newTestConfig(true)

	orch := NewOrchestrator(logger.New(), cfg, configPath)
	_, err := orch.Generate(t.Context(), GenerateOpts{Targets: []string{"crud"}})
	require.NoError(t, err)

	assert.FileExists(t, filepath.Join(tmp, "sql", "queries", "users", "users_gen.sql"))
	assert.NoDirExists(t, filepath.Join(tmp, "internal"), "sqlc must not run when target is crud only")
	assert.NoFileExists(t, filepath.Join(tmp, ".pgxgen", "sqlc.yaml"))
}

// TestGenerate_SqlcConfigRemovedByDefault verifies that after a
// successful run the temporary sqlc config and its directory are
// cleaned up (keep_generated_config defaults to false).
func TestGenerate_SqlcConfigRemovedByDefault(t *testing.T) {
	tmp, configPath := setupTestProject(t)
	cfg := newTestConfig(true)

	orch := NewOrchestrator(logger.New(), cfg, configPath)
	_, err := orch.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)

	assert.NoFileExists(t, filepath.Join(tmp, ".pgxgen", "sqlc.yaml"), "sqlc.yaml must be removed after run")
	assert.NoDirExists(t, filepath.Join(tmp, ".pgxgen"), "empty .pgxgen dir must be removed after run")
}

// TestGenerate_SqlcConfigKeptWhenFlagSet verifies that setting
// keep_generated_config: true preserves a schema-specific snapshot.
func TestGenerate_SqlcConfigKeptWhenFlagSet(t *testing.T) {
	tmp, configPath := setupTestProject(t)
	cfg := newTestConfig(true)
	cfg.Schemas[0].Sqlc.KeepGeneratedConfig = true

	orch := NewOrchestrator(logger.New(), cfg, configPath)
	_, err := orch.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)

	matches, err := filepath.Glob(filepath.Join(tmp, ".pgxgen", "sqlc-main-*.yaml"))
	require.NoError(t, err)
	require.Len(t, matches, 1)
	data, err := os.ReadFile(matches[0])
	require.NoError(t, err)
	assert.NotEmpty(t, data, "kept sqlc.yaml must have content")
}

func TestConstantsDryRunAndConflict(t *testing.T) {
	tmp, configPath := setupTestProject(t)
	cfg := newTestConfig(true)
	schema := &cfg.Schemas[0]
	schema.Defaults.Constants = &config.ConstantsDefaultsConfig{IncludeColumnNames: true}
	schema.Sqlc.Overrides = &config.SqlcOverridesConfig{Rename: map[string]string{"email": "Address"}}
	gen := NewOrchestrator(logger.New(), cfg, configPath)
	opts := GenerateOpts{Targets: []string{"constants"}, DryRun: true}
	files, err := gen.Generate(t.Context(), opts)
	require.NoError(t, err)
	require.Len(t, files, 1)
	path := filepath.Join(tmp, "internal", "store", "repos", "users", "constants_gen.go")
	require.Equal(t, path, files[0].Path)
	require.NoFileExists(t, path)

	opts.DryRun = false
	_, err = gen.Generate(t.Context(), opts)
	require.NoError(t, err)
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(before), "ColumnUsersAddress")
	require.Contains(t, string(before), "ColumnUsersID")
	require.Contains(t, string(before), "UsersColumns()")
	files, err = gen.Generate(t.Context(), opts)
	require.NoError(t, err)
	require.Equal(t, ActionUnchanged, files[0].Action)

	schema.Sqlc.Overrides.Rename["name"] = "Address"
	_, err = gen.Generate(t.Context(), opts)
	require.ErrorContains(t, err, "ColumnUsersAddress")
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestQueryConflicts(t *testing.T) {
	for _, tc := range []struct{ name, ddl, first, second, want string }{
		{"same path", "CREATE SCHEMA shop; CREATE TABLE shop.orders (id int PRIMARY KEY); CREATE TABLE shop_orders (id int PRIMARY KEY);", "shop.orders", "shop_orders", "shop_orders_gen.sql"},
		{"same method", "CREATE TABLE people (id int PRIMARY KEY); CREATE TABLE person (id int PRIMARY KEY);", "people", "person", "Person"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp, path := setupTestProject(t)
			require.NoError(t, os.WriteFile(filepath.Join(tmp, "sql", "migrations", "001_init.sql"), []byte(tc.ddl), 0o644))
			cfg := newTestConfig(false)
			s := &cfg.Schemas[0]
			s.Engine = "postgresql"
			s.Defaults.QueriesDirPrefix = ""
			s.Defaults.QueriesDir = "queries"
			s.Tables = map[string]config.TableConfig{tc.first: s.Tables["users"], tc.second: s.Tables["users"]}
			gen := NewOrchestrator(logger.New(), cfg, path)
			_, err := gen.Generate(t.Context(), GenerateOpts{Targets: []string{"crud"}})
			require.ErrorContains(t, err, tc.want)
			require.NoDirExists(t, filepath.Join(tmp, "queries"))
		})
	}
}

func TestCustomQueryScope(t *testing.T) {
	tmp, path := setupTestProject(t)
	cfg := newTestConfig(false)
	s := &cfg.Schemas[0]
	s.CustomQueries = []config.CustomQueryConfig{{Name: "GetUser", OutputDir: "sql/queries/./users", SQL: "SELECT 1", Type: "one"}}
	gen := NewOrchestrator(logger.New(), cfg, path)
	opts := GenerateOpts{Targets: []string{"crud"}}
	_, err := gen.Generate(t.Context(), opts)
	require.ErrorContains(t, err, "GetUser")
	require.NoDirExists(t, filepath.Join(tmp, "sql", "queries"))
	s.CustomQueries[0].OutputDir = "sql/queries/other"
	_, err = gen.Generate(t.Context(), opts)
	require.NoError(t, err)
}

func TestCustomQueryTableDirectory(t *testing.T) {
	tmp, path := setupTestProject(t)
	cfg := newTestConfig(false)
	s := &cfg.Schemas[0]
	s.Tables["shop.orders"] = config.TableConfig{QueriesDir: "special"}
	s.CustomQueries = []config.CustomQueryConfig{
		{Name: "OrderCount", Table: "shop.orders", Type: "one", SQL: "SELECT 1"},
		{Name: "AccountCount", Table: "shop.accounts", Type: "one", SQL: "SELECT 1"},
		{Name: "Explicit", Table: "shop.orders", OutputDir: "reports", Type: "one", SQL: "SELECT 1"},
	}
	s.Engine = "postgresql"
	ddl := "CREATE SCHEMA shop; CREATE TABLE shop.orders (id int); CREATE TABLE shop.accounts (id int);"
	require.NoError(t, os.WriteFile(filepath.Join(tmp, "sql", "migrations", "001_init.sql"), []byte(ddl), 0o644))
	delete(s.Tables, "users")
	s.Tables["shop.accounts"] = config.TableConfig{}
	_, err := NewOrchestrator(logger.New(), cfg, path).Generate(t.Context(), GenerateOpts{Targets: []string{"crud"}})
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(tmp, "special", "custom_ordercount_gen.sql"))
	assert.FileExists(t, filepath.Join(tmp, "sql", "queries", "shop_accounts", "custom_accountcount_gen.sql"))
	assert.FileExists(t, filepath.Join(tmp, "reports", "custom_explicit_gen.sql"))
}

func TestIsolatedCustomTemplates(t *testing.T) {
	tmp, path := setupTestProject(t)
	dir := filepath.Join(tmp, "templates")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "sqlite"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sqlite", "get.sql.tmpl"), []byte("-- custom get\n"), 0o644))
	for _, tc := range []struct {
		name, dir string
		custom    bool
	}{
		{"relative", "templates", true},
		{"default after custom", "", false},
		{"absolute", dir, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := newTestConfig(false)
			if tc.dir != "" {
				cfg.Templates = &config.TemplatesConfig{CrudDir: tc.dir}
			}
			results, err := NewOrchestrator(logger.New(), cfg, path).Generate(t.Context(), GenerateOpts{Targets: []string{"crud"}, DryRun: true})
			require.NoError(t, err)
			require.Len(t, results, 1)
			sql := string(results[0].Content)
			require.Contains(t, sql, "DELETE FROM users")
			if tc.custom {
				require.Contains(t, sql, "-- custom get")
			} else {
				require.Contains(t, sql, "SELECT * FROM users")
			}
		})
	}
}

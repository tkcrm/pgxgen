package sqlc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
)

func TestBuildSqlcConfig_SameNamedTablesInDifferentSchemas(t *testing.T) {
	schema := &config.SchemaConfig{
		Engine:    "postgresql",
		SchemaDir: "sql/migrations",
		Defaults: &config.DefaultsConfig{
			QueriesDirPrefix: "sql/queries",
			OutputDirPrefix:  "internal/store/repos",
		},
		Tables: map[string]config.TableConfig{
			"orders": {
				PrimaryColumn: "id",
			},
			"shop.orders": {
				PrimaryColumn: "id",
			},
		},
	}

	cfg, err := buildSQLCConfig(t.TempDir(), schema)
	require.NoError(t, err)
	require.Len(t, cfg.SQL, 2)

	publicEntry, shopEntry := cfg.SQL[0], cfg.SQL[1]

	// Public schema table — bare name directories
	assert.Equal(t, queryPaths{"../sql/queries/orders"}, publicEntry.Queries)
	assert.Equal(t, "../internal/store/repos/orders", publicEntry.Gen.Go.Out)

	// Shop schema table — schema-prefixed directories
	assert.Equal(t, queryPaths{"../sql/queries/shop_orders"}, shopEntry.Queries)
	assert.Equal(t, "../internal/store/repos/shop_orders", shopEntry.Gen.Go.Out)

	// Both use the same schema dir
	assert.Equal(t, "../sql/migrations", publicEntry.Schema)
	assert.Equal(t, "../sql/migrations", shopEntry.Schema)
}

func TestBuildSqlcConfig_PlainTableUnchanged(t *testing.T) {
	schema := &config.SchemaConfig{
		Engine:    "postgresql",
		SchemaDir: "sql/migrations",
		Defaults: &config.DefaultsConfig{
			QueriesDirPrefix: "sql/queries",
			OutputDirPrefix:  "internal/store/repos",
		},
		Tables: map[string]config.TableConfig{
			"users": {
				PrimaryColumn: "id",
			},
		},
	}

	cfg, err := buildSQLCConfig(t.TempDir(), schema)
	require.NoError(t, err)
	require.Len(t, cfg.SQL, 1)

	entry := cfg.SQL[0]
	assert.Equal(t, queryPaths{"../sql/queries/users"}, entry.Queries)
	assert.Equal(t, "../internal/store/repos/users", entry.Gen.Go.Out)
}

func TestModelsImportPath(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.org/root\n"), 0o644))
	nested := filepath.Join(root, "store")
	require.NoError(t, os.Mkdir(nested, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(nested, "go.mod"), []byte("module example.org/store/v2\n"), 0o644))
	for _, tt := range []struct{ name, dir, explicit, want string }{
		{"explicit", "../store/models", "other.org/models", "other.org/models"},
		{"relative", "../internal/models", "", "example.org/root/internal/models"},
		{"nested module", "../store/models", "", "example.org/store/v2/models"},
		{"module root", nested, "", "example.org/store/v2"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := modelsImportPath(filepath.Join(root, "sql"), &config.ModelsConfig{OutputDir: tt.dir, PackagePath: tt.explicit})
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
	require.NoError(t, os.WriteFile(filepath.Join(nested, "go.mod"), []byte("go 1.27.0\n"), 0o644))
	_, err := modelsImportPath(root, &config.ModelsConfig{OutputDir: "store/models"})
	require.Error(t, err)
}

func TestExternalModelsConfig(t *testing.T) {
	dir := t.TempDir()
	schema := &config.SchemaConfig{
		Models: &config.ModelsConfig{OutputDir: "internal/models", CustomTypes: []string{"Key"}},
		Tables: map[string]config.TableConfig{"users": {}},
	}
	// With no queries the generator should still be a no-op outside a module.
	cfg, err := buildSQLCConfig(dir, schema)
	require.NoError(t, err)
	assert.Empty(t, cfg.SQL)
	schema.Defaults = &config.DefaultsConfig{QueriesDir: "sql", OutputDir: "internal/repos"}
	_, err = buildSQLCConfig(dir, schema)
	require.ErrorContains(t, err, "models.package_path")
	schema.Models.PackagePath = "example.org/internal/models"
	schema.Defaults.OutputDir = "internal/./models"
	_, err = buildSQLCConfig(dir, schema)
	require.Error(t, err)

	schema.Defaults.OutputDir = filepath.Join(dir, "internal", "models")
	_, err = buildSQLCConfig(dir, schema)
	require.Error(t, err)
	schema.Defaults.OutputDir = "internal/repos"
	custom := map[string]any{"type": "Key", "pointer": true}
	external := map[string]any{"type": "Key", "import": "example.org/another"}
	schema.Sqlc = &config.SqlcConfig{Overrides: &config.SqlcOverridesConfig{
		Types:   []config.SqlcTypeOverride{{DbType: "uuid", GoType: "Key"}},
		Columns: []config.SqlcColumnOverride{{Column: "users.id", GoType: custom}, {Column: "users.other", GoType: external}},
	}}
	cfg, err = buildSQLCConfig(dir, schema)
	require.NoError(t, err)
	require.Len(t, cfg.SQL, 1)
	opts := cfg.SQL[0].Gen.Go
	assert.Equal(t, schema.Models.PackagePath, opts.OutputModelsImport)
	require.NotNil(t, opts.OutputModelsEmit)
	assert.False(t, *opts.OutputModelsEmit)
	spec := cfg.Overrides.Go.Overrides
	require.Len(t, spec, 3)
	assert.Equal(t, map[string]any{"type": "models.Key"}, spec[0].(map[string]any)["go_type"])
	assert.Equal(t, map[string]any{"type": "models.Key", "pointer": true}, spec[1].(map[string]any)["go_type"])
	assert.Equal(t, external, spec[2].(map[string]any)["go_type"])
	assert.Equal(t, map[string]any{"type": "Key", "pointer": true}, custom)
}

func TestQueryGoType(t *testing.T) {
	models := &config.ModelsConfig{CustomTypes: []string{"Code"}}
	for _, tt := range []struct {
		name        string
		value, want any
	}{
		{"basic", "string", "string"},
		{"custom slice", map[string]any{"type": "[]*Code"}, map[string]any{"type": "[]*models.Code"}},
		{"custom pointer", "*Code", map[string]any{"type": "*models.Code"}},
		{"foreign", "example.org/other.Code", "example.org/other.Code"},
		{"reserved alias", "*example.org/other/models.Code", map[string]any{"import": "example.org/other/models", "type": "Code", "pointer": true, "package": "externalmodels"}},
		{"shared path", "example.org/domain.Code", map[string]any{"import": "example.org/domain", "type": "Code", "package": "models"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, queryGoType(tt.value, models, "example.org/domain"))
			assert.Equal(t, tt.value, queryGoType(tt.value, nil, ""))
		})
	}
}

func TestConflictingSQLCPackages(t *testing.T) {
	withLimit := func(n int) config.TableConfig {
		return config.TableConfig{Sqlc: &config.TableSqlcConfig{QueryParameterLimit: new(n)}}
	}
	for _, tc := range []struct {
		name          string
		first, second config.TableConfig
		want          []string
	}{
		{"different limits", withLimit(2), withLimit(3), []string{"query_parameter_limit", "store", "queries/a", "queries/b"}},
		{"implicit limit", config.TableConfig{}, withLimit(0), []string{"query_parameter_limit", "store"}},
		{"same source with different limits", config.TableConfig{QueriesDir: "queries"}, config.TableConfig{QueriesDir: "queries/.", Sqlc: &config.TableSqlcConfig{QueryParameterLimit: new(2)}}, []string{"query_parameter_limit", "store"}},
		{"same source with two destinations", config.TableConfig{QueriesDir: "queries"}, config.TableConfig{QueriesDir: "other/../queries", OutputDir: "otherstore"}, []string{"queries", "store", "otherstore"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			schema := &config.SchemaConfig{
				Defaults: &config.DefaultsConfig{QueriesDirPrefix: "queries", OutputDir: "store"},
				Tables:   map[string]config.TableConfig{"a": tc.first, "b": tc.second},
			}
			_, err := buildSQLCConfig(t.TempDir(), schema)
			require.ErrorContains(t, err, `"a"`)
			require.ErrorContains(t, err, `"b"`)
			for _, part := range tc.want {
				require.ErrorContains(t, err, filepath.FromSlash(part))
			}
		})
	}
}

func TestSharedPackageNormalizedSources(t *testing.T) {
	root := t.TempDir()
	schema := &config.SchemaConfig{
		Defaults: &config.DefaultsConfig{QueriesDirPrefix: "queries", OutputDir: "store"},
		Tables: map[string]config.TableConfig{
			"a": {},
			"b": {QueriesDir: filepath.Join(root, "queries", "a"), OutputDir: "out/../store", Sqlc: &config.TableSqlcConfig{QueryParameterLimit: new(1)}},
			"c": {QueriesDir: "queries/./c", OutputDir: filepath.Join(root, "store")},
			"d": {OutputDir: "other", Sqlc: &config.TableSqlcConfig{QueryParameterLimit: new(0)}},
		},
	}
	cfg, err := buildSQLCConfig(root, schema)
	require.NoError(t, err)
	require.Len(t, cfg.SQL, 2)
	require.Equal(t, queryPaths{"../queries/a", "../queries/c"}, cfg.SQL[0].Queries)
	require.Equal(t, new(1), cfg.SQL[0].Gen.Go.QueryParameterLimit)
	require.Equal(t, queryPaths{"../queries/d"}, cfg.SQL[1].Queries)
	require.Equal(t, new(0), cfg.SQL[1].Gen.Go.QueryParameterLimit)
}

func TestSymlinkedOutput(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "existing"), 0o755))
	if err := os.Symlink("existing", filepath.Join(root, "alias")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	schema := &config.SchemaConfig{
		Tables: map[string]config.TableConfig{
			"a": {QueriesDir: "qa", OutputDir: "existing/store"},
			"b": {QueriesDir: "qb", OutputDir: "alias/store"},
		},
	}
	check := func(t *testing.T) {
		cfg, err := buildSQLCConfig(root, schema)
		require.NoError(t, err)
		require.Len(t, cfg.SQL, 1)
		require.Equal(t, queryPaths{"../qa", "../qb"}, cfg.SQL[0].Queries)
		require.Equal(t, "../existing/store", cfg.SQL[0].Gen.Go.Out)
	}
	t.Run("missing leaf", check)
	require.NoDirExists(t, filepath.Join(root, "existing", "store"))
	require.NoError(t, os.Mkdir(filepath.Join(root, "existing", "store"), 0o755))
	t.Run("existing leaf", check)

	schema.Models = &config.ModelsConfig{OutputDir: "alias/store", PackagePath: "example.org/shop/store"}
	_, err := buildSQLCConfig(root, schema)
	require.ErrorContains(t, err, "models.output_dir")
}

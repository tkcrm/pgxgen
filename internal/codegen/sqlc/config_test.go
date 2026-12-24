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

	// Find entries by queries path (sorted alphabetically: "orders" before "shop.orders")
	var publicEntry, shopEntry sqlcSQLEntry
	for _, entry := range cfg.SQL {
		if entry.Queries == "../sql/queries/orders" {
			publicEntry = entry
		}
		if entry.Queries == "../sql/queries/shop_orders" {
			shopEntry = entry
		}
	}

	// Public schema table — bare name directories
	assert.Equal(t, "../sql/queries/orders", publicEntry.Queries)
	assert.Equal(t, "../internal/store/repos/orders", publicEntry.Gen.Go.Out)

	// Shop schema table — schema-prefixed directories
	assert.Equal(t, "../sql/queries/shop_orders", shopEntry.Queries)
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
	assert.Equal(t, "../sql/queries/users", entry.Queries)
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

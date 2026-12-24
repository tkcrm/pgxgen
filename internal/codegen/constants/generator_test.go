package constants

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

func TestGenerateSharedPackage(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "store")
	cat := &catalog.Catalog{Schemas: []*catalog.Schema{{
		Tables: []*catalog.Table{{Name: "users", Columns: []*catalog.Column{{Name: "id"}}}},
	}}}
	var g Generator
	require.NoError(t, g.AddSchema(root, &config.SchemaConfig{
		Defaults: &config.DefaultsConfig{OutputDir: "store", Constants: &config.ConstantsDefaultsConfig{IncludeColumnNames: true}},
		Tables: map[string]config.TableConfig{
			"users":     {},
			"countries": {Constants: &config.TableConstantsConfig{IncludeColumnNames: new(false)}},
		},
	}, cat))
	require.NoError(t, g.AddSchema(root, &config.SchemaConfig{
		Tables: map[string]config.TableConfig{
			"shop.orders": {OutputDir: dir, Constants: &config.TableConstantsConfig{}},
			"disabled":    {OutputDir: dir},
			"no_output":   {Constants: &config.TableConstantsConfig{}},
		},
	}, cat))
	files, err := g.Files()
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, filepath.Join(dir, "constants_gen.go"), files[0].Path)
	src := string(files[0].Content)
	require.Contains(t, src, "ColumnUsersID")
	require.Contains(t, src, "TableCountries")
	require.NotContains(t, src, "CountriesColumns")
	require.Contains(t, src, "TableShopOrders")
	require.Contains(t, src, `"shop.orders"`)
	require.NotContains(t, src, "TableDisabled")
}

func TestGeneratorErrors(t *testing.T) {
	root := t.TempDir()
	s := &config.SchemaConfig{Tables: map[string]config.TableConfig{
		"users": {OutputDir: "bad-name", Constants: &config.TableConstantsConfig{IncludeColumnNames: new(true)}},
	}}
	var g Generator
	require.ErrorContains(t, g.AddSchema(root, s, &catalog.Catalog{}), "users")
	s.Tables["users"] = config.TableConfig{OutputDir: "bad-name", Constants: &config.TableConstantsConfig{}}
	require.NoError(t, g.AddSchema(root, s, &catalog.Catalog{}))
	_, err := g.Files()
	require.ErrorContains(t, err, "invalid package name")
}

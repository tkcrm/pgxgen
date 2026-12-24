package models

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

func TestQualifiedOverrides(t *testing.T) {
	schemas := make([]*catalog.Schema, 0, 3)
	for _, name := range []string{"public", "shop", "logs"} {
		cols := []*catalog.Column{{Name: "id", Type: "int8", NotNull: true}}
		schemas = append(schemas, &catalog.Schema{
			Name:   name,
			Tables: []*catalog.Table{{Name: "users", Columns: cols}},
			Views:  []*catalog.View{{Name: "roster", Columns: cols}},
		})
	}
	cat := &catalog.Catalog{DefaultSchema: "public", Schemas: schemas}
	overrides := &config.SqlcOverridesConfig{Columns: []config.SqlcColumnOverride{
		{Column: "shop.users.id", GoType: "uint64", GoStructTag: `json:"shop_key"`},
		{Column: "shop.roster.id", GoType: "uint32", GoStructTag: `json:"view_key"`},
	}}
	cfg := &config.SchemaConfig{
		Engine: "postgresql", Models: &config.ModelsConfig{PackageName: "models", EmitJsonTags: true},
		Sqlc: &config.SqlcConfig{Overrides: overrides},
	}
	check := func(public, view string) {
		t.Helper()
		before := slices.Clone(overrides.Columns)
		out, err := Generate(cfg, cat)
		require.NoError(t, err)
		require.Equal(t, before, overrides.Columns)
		for model, field := range map[string]string{
			"User": public, "Roster": view,
			"ShopUser": "uint64 `json:\"shop_key\"`", "ShopRoster": "uint32 `json:\"view_key\"`",
			"LogsUser": "int64 `json:\"id\"`", "LogsRoster": "int64 `json:\"id\"`",
		} {
			require.Contains(t, string(out), "type "+model+" struct {\n\tID "+field+"\n}")
		}
	}
	check("int64 `json:\"id\"`", "int64 `json:\"id\"`")
	overrides.Columns = append(overrides.Columns,
		config.SqlcColumnOverride{Column: "users.id", GoType: "uint16", GoStructTag: `json:"public_key"`},
		config.SqlcColumnOverride{Column: "public.users.id", GoType: "int32"},
		config.SqlcColumnOverride{Column: "roster.id", GoType: "uint32", GoStructTag: `json:"fallback"`},
		config.SqlcColumnOverride{Column: "public.roster.id", GoStructTag: `json:"public_view"`},
	)
	for range 2 {
		check("int32 `json:\"public_key\"`", "uint32 `json:\"public_view\"`")
		slices.Reverse(overrides.Columns)
	}
}

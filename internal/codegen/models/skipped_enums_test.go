package models

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/sqlparser"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

func TestSkipQualifiedEnum(t *testing.T) {
	cat := postgresEnums(t, `
CREATE SCHEMA shop;
CREATE TYPE status AS ENUM ('on');
CREATE TYPE shop.status AS ENUM ('available');
CREATE TYPE shop."Status" AS ENUM ('pending');
CREATE TYPE shop."State.Type" AS ENUM ('valid');
CREATE TYPE shop.code AS ENUM ('new');
CREATE TABLE shop.orders (
	local shop.status NOT NULL, other shop."Status", history shop."State.Type"[],
	global status NOT NULL, codes shop.code[]
);`)
	cfg := &config.SchemaConfig{Engine: "postgresql", Models: &config.ModelsConfig{
		PackageName:   "models",
		SkipEnums:     []string{"shop.Status", "shop.State.Type", "shop.code"},
		TypeOverrides: []config.TypeOverrideConfig{{SqlType: "shop.code", GoType: "string"}},
	}, Sqlc: &config.SqlcConfig{Overrides: &config.SqlcOverridesConfig{Rename: map[string]string{"shop_Status": "PendingState"}}}}
	data, err := Generate(cfg, cat)
	require.NoError(t, err)
	require.Contains(t, string(data), "type ShopStatus string")
	require.NotContains(t, string(data), "type PendingState ")
	require.NotContains(t, string(data), "type NullPendingState ")
	require.NotContains(t, string(data), "type ShopCode ")
	buildModelPackage(t, data, map[string]string{
		"models/replacements.go": `package models
type PendingState string
type NullPendingState struct{ State PendingState; Valid bool }
type ShopStateType string
var _ ShopStatus = ShopOrder{}.Local
var _ NullPendingState = ShopOrder{}.Other
var _ []ShopStateType = ShopOrder{}.History
var _ Status = ShopOrder{}.Global
var _ []string = ShopOrder{}.Codes
`,
	})
}

func postgresEnums(t *testing.T, sql string) *catalog.Catalog {
	t.Helper()
	parser, err := sqlparser.NewParser("postgresql")
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "schema.sql")
	require.NoError(t, os.WriteFile(path, []byte(sql), 0o600))
	cat, err := parser.ParseSchema([]string{path})
	require.NoError(t, err)
	return cat
}

func TestSkipQuotedType(t *testing.T) {
	cat := postgresEnums(t, `
CREATE TABLE originals (normal text NOT NULL);
CREATE TYPE "Text" AS ENUM ('x');
CREATE TYPE public.text AS ENUM ('y');
CREATE TABLE items (kind "Text" NOT NULL, tags "Text"[], normal text NOT NULL, builtin pg_catalog.text NOT NULL, other public.text NOT NULL);
CREATE VIEW snapshots AS SELECT *, 'x'::"Text" AS sample FROM items;`)
	cfg := &config.SchemaConfig{Engine: "postgresql", Models: &config.ModelsConfig{
		PackageName: "models", SkipEnums: []string{"Text", "text"},
	}, Sqlc: &config.SqlcConfig{Overrides: &config.SqlcOverridesConfig{Rename: map[string]string{"Text": "Title", "text": "Other"}}}}
	data, err := Generate(cfg, cat)
	require.NoError(t, err)
	buildModelPackage(t, data, map[string]string{"models/types.go": `package models
type Title string
type Other string
var _ string = Original{}.Normal
var _ Title = Snapshot{}.Sample
var _ Title = Snapshot{}.Kind
var _ Title = Item{}.Kind
var _ []Title = Item{}.Tags
var _ string = Item{}.Normal
var _ string = Item{}.Builtin
var _ Other = Item{}.Other
`})
}

func TestSkipDottedEnum(t *testing.T) {
	cat := postgresEnums(t, `
CREATE TYPE public."shop.status" AS ENUM ('g');
CREATE SCHEMA shop;
CREATE TYPE shop.status AS ENUM ('s');
CREATE TABLE items (g "shop.status", s shop.status, swapped shop.status);
ALTER TABLE items ALTER COLUMN swapped TYPE "shop.status" USING swapped::text::"shop.status";`)
	cfg := &config.SchemaConfig{Engine: "postgresql", Models: &config.ModelsConfig{
		PackageName: "models", SkipEnums: []string{"shop.status"},
	}, Sqlc: &config.SqlcConfig{Overrides: &config.SqlcOverridesConfig{Rename: map[string]string{"shop.status": "GlobalState", "shop_status": "LocalState"}}}}
	_, err := Generate(cfg, cat)
	require.ErrorContains(t, err, "skip_enums")
	require.ErrorContains(t, err, "ambiguous")
	require.ErrorContains(t, err, "public.shop.status")
	cfg.Models.SkipEnums = []string{"public.shop.status"}
	data, err := Generate(cfg, cat)
	require.NoError(t, err)
	require.Contains(t, string(data), "type LocalState string")
	buildModelPackage(t, data, map[string]string{"models/types.go": `package models
type GlobalState string
type NullGlobalState struct{ State GlobalState; Valid bool }
var _ NullGlobalState = Item{}.G
var _ NullGlobalState = Item{}.Swapped
var _ NullLocalState = Item{}.S
`})
}

func TestSkipConflictingQualifiedEnums(t *testing.T) {
	cat := postgresEnums(t, `
CREATE SCHEMA "sales.region";
CREATE SCHEMA sales;
CREATE TYPE "sales.region".status AS ENUM ('new');
CREATE TYPE sales."region.status" AS ENUM ('shipped');`)
	cfg := &config.SchemaConfig{Engine: "postgresql", Models: &config.ModelsConfig{
		PackageName: "models", SkipEnums: []string{"sales.region.status"},
	}}
	_, err := Generate(cfg, cat)
	require.ErrorContains(t, err, "ambiguous")
	require.ErrorContains(t, err, `"region.status"`)
	require.ErrorContains(t, err, `"status"`)
}

func TestSkippedEnumNameConflicts(t *testing.T) {
	const item = "CREATE TYPE item AS ENUM ('one');"
	for _, tc := range []struct{ name, sql, want string }{
		{"scalar", "CREATE TABLE items (state item NOT NULL);", "Item"},
		{"array", "CREATE TABLE items (states item[]);", "Item"},
		{"nullable", "CREATE TABLE null_items (state item);", "NullItem"},
		{"enum constant", "CREATE TYPE i AS ENUM ('tem'); CREATE TABLE orders (state item NOT NULL);", "Item"},
		{"import", "CREATE TABLE orders (state item NOT NULL, stamp int);", "Item"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.SchemaConfig{Engine: "postgresql", Models: &config.ModelsConfig{
				PackageName: "models", SkipEnums: []string{"item"},
			}}
			switch tc.name {
			case "enum constant":
				cfg.Sqlc = &config.SqlcConfig{Overrides: &config.SqlcOverridesConfig{Rename: map[string]string{"i_tem": "Item"}}}
			case "import":
				cfg.Sqlc = &config.SqlcConfig{Overrides: &config.SqlcOverridesConfig{Columns: []config.SqlcColumnOverride{
					{Column: "orders.stamp", GoType: map[string]any{"type": "Time", "import": "time", "package": "Item"}},
				}}}
			}
			data, err := Generate(cfg, postgresEnums(t, item+tc.sql))
			require.ErrorContains(t, err, "conflicts", "%s", data)
			require.ErrorContains(t, err, tc.want)
			require.ErrorContains(t, err, "public.item")
		})
	}
}

func TestUnusedSkippedEnumNames(t *testing.T) {
	cat := postgresEnums(t, `
CREATE TYPE item AS ENUM ('one');
CREATE TABLE items (state item NOT NULL, other item, previous item);
CREATE TABLE hidden (states item[]);`)
	cfg := &config.SchemaConfig{Engine: "postgresql", Models: &config.ModelsConfig{
		PackageName: "models", SkipEnums: []string{"item"}, SkipTables: []string{"hidden"},
	}, Sqlc: &config.SqlcConfig{Overrides: &config.SqlcOverridesConfig{Columns: []config.SqlcColumnOverride{
		{Column: "items.state", GoType: "string"},
	}}}}
	data, err := Generate(cfg, cat)
	require.NoError(t, err)
	buildModelPackage(t, data, map[string]string{"models/types.go": `package models
type NullItem struct{ State string; Valid bool }
var _ string = Item{}.State
var _ NullItem = Item{}.Other
var _ NullItem = Item{}.Previous
`})
}

func TestSkipSerialEnum(t *testing.T) {
	for _, prefix := range []string{"", "CREATE SCHEMA shop;"} {
		cat := postgresEnums(t, prefix+`
CREATE TYPE public.serial AS ENUM ('v');
CREATE TYPE public."Serial" AS ENUM ('v');
CREATE TABLE users (id serial PRIMARY KEY, foo public.serial NOT NULL, bar "Serial" NOT NULL, other text NOT NULL);
ALTER TABLE users ADD COLUMN extra serial;
ALTER TABLE users ADD COLUMN optional serial;
ALTER TABLE users ALTER COLUMN optional DROP NOT NULL;
ALTER TABLE users ALTER COLUMN other TYPE serial USING other::serial;
CREATE VIEW states AS SELECT 'v'::serial AS value;`)
		cfg := &config.SchemaConfig{Engine: "postgresql", Models: &config.ModelsConfig{
			PackageName: "models", SqlPackage: "database/sql", SkipEnums: []string{"serial", "Serial"},
		}, Sqlc: &config.SqlcConfig{Overrides: &config.SqlcOverridesConfig{Rename: map[string]string{"Serial": "Quoted"}}}}
		data, err := Generate(cfg, cat)
		require.NoError(t, err)
		buildModelPackage(t, data, map[string]string{"models/types.go": `package models
import "database/sql"
type Serial string
type Quoted string
var _ int32 = User{}.ID
var _ int32 = User{}.Extra
var _ sql.NullInt32 = User{}.Optional
var _ Serial = User{}.Foo
var _ Quoted = User{}.Bar
var _ Serial = User{}.Other
var _ Serial = State{}.Value
`})
	}
}

func TestSkipInvalidEnumName(t *testing.T) {
	cat := postgresEnums(t, "CREATE TYPE status AS ENUM ('x'); CREATE TABLE users (state status NOT NULL);")
	for _, name := range []string{"_", "unexported", "type", "not-valid"} {
		cfg := &config.SchemaConfig{Engine: "postgresql", Models: &config.ModelsConfig{
			PackageName: "models", SkipEnums: []string{"status"},
		}, Sqlc: &config.SqlcConfig{Overrides: &config.SqlcOverridesConfig{Rename: map[string]string{"status": name}}}}
		_, err := Generate(cfg, cat)
		require.ErrorContains(t, err, name)
		require.ErrorContains(t, err, "public.status")
		cfg.Models.SkipTables = []string{"users"}
		_, err = Generate(cfg, cat)
		require.NoError(t, err)
	}
}

package models

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/sqlparser"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

func buildModelPackage(t *testing.T, data []byte, files map[string]string) {
	t.Helper()
	root := t.TempDir()
	files["models/models.go"] = string(data)
	if files["go.mod"] == "" {
		files["go.mod"] = "module example.org/shop\n\ngo 1.27.0\n"
	}
	for name, src := range files {
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(src), 0o600))
	}
	cmd := exec.CommandContext(t.Context(), "go", "build", "./...")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOSUMDB=off")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s\n%s", out, data)
}

func TestModelFieldImports(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "pgxgen.yaml")
	require.NoError(t, os.WriteFile(path, []byte(`version: "2"
schemas:
  - name: shop
    engine: postgresql
    schema_dir: schema.sql
    models:
      output_dir: models
      package_name: models
      sql_package: database/sql
      custom_types: [Local]
      skip_tables: [hidden]
      type_overrides:
        - {sql_type: numeric, go_type: decimal.Decimal, import: example.org/shop/decimal}
        - {sql_type: text, go_type: '[]*p.Price', import: example.org/shop/prices/v2}
        - {sql_type: uuid, go_type: UUID, import: example.org/shop/uid}
        - {sql_type: int2, go_type: money.Money, import: example.org/shop/unused}
    sqlc:
      overrides:
        types:
          - db_type: int2
            go_type: {type: Money, import: example.org/shop/currency, package: money, pointer: true, slice: true}
        columns:
          - {column: orders.custom, go_type: {type: Local, pointer: true}}
          - {column: orders.direct, go_type: '*example.org/shop/decimal.Decimal'}
          - {column: orders.times, go_type: {type: 'map[string]time.Time'}}
          - {column: orders.event, go_type: {type: Event, import: example.org/shop/wire, package: wire}}
          - {column: orders.source, go_type: fmt.Stringer}
          - {column: hidden.amount, go_type: example.org/ignored/decimal.Decimal}
`), 0o600))
	cfg, err := config.LoadV2Config(path)
	require.NoError(t, err)
	ddl := filepath.Join(root, "schema.sql")
	require.NoError(t, os.WriteFile(ddl, []byte(`
CREATE TABLE orders (total numeric NOT NULL, tax numeric, prices text, uid uuid, coins smallint NOT NULL, custom text, direct text, times text, event text, source text);
CREATE TABLE hidden (amount numeric);
`), 0o600))
	parser, err := sqlparser.NewParser("postgresql")
	require.NoError(t, err)
	cat, err := parser.ParseSchema([]string{ddl})
	require.NoError(t, err)
	generate := func() []byte {
		t.Helper()
		data, err := Generate(&cfg.Schemas[0], cat)
		require.NoError(t, err)
		return data
	}
	data := generate()
	require.Equal(t, string(data), string(generate()))
	buildModelPackage(t, data, map[string]string{
		"wire/event.go":  "package events\ntype Event string\n",
		"decimal/d.go":   "package decimal\ntype Decimal int64\n",
		"prices/v2/p.go": "package prices\ntype Price int64\n",
		"uid/u.go":       "package uid\ntype UUID string\n",
		"currency/c.go":  "package funds\ntype Money int64\n",
		"models/local.go": `package models
import (
 "example.org/shop/decimal"
 "example.org/shop/prices/v2"
 "example.org/shop/currency"
 "example.org/shop/uid"
 "example.org/shop/wire"
 "fmt"
 "time"
)
type Local string
var _ decimal.Decimal = Order{}.Total
var _ decimal.Decimal = Order{}.Tax
var _ [] *prices.Price = Order{}.Prices
var _ uid.UUID = Order{}.Uid
var _ [] *funds.Money = Order{}.Coins
var _ *Local = Order{}.Custom
var _ *decimal.Decimal = Order{}.Direct
var _ map[string]time.Time = Order{}.Times
var _ events.Event = Order{}.Event
var _ fmt.Stringer = Order{}.Source
`,
	})
	require.Equal(t, 1, strings.Count(string(data), `"example.org/shop/decimal"`))
	require.NotContains(t, string(data), "example.org/ignored")
	require.NotContains(t, string(data), "example.org/shop/unused")
}

func TestImportsIgnoreCommentsTagsAndLabels(t *testing.T) {
	models := &config.ModelsConfig{PackageName: "models", CustomTypes: []string{"NullState"}, CustomTags: []config.CustomTagConfig{{Name: "note", Format: "json.RawMessage, net.IP, sql.NullString"}}}
	cat := &catalog.Catalog{DefaultSchema: "public", Schemas: []*catalog.Schema{{
		Name:   "public",
		Enums:  []*catalog.Enum{{Name: "state", Values: []string{"pgtype.Numeric"}}},
		Tables: []*catalog.Table{{Name: "orders", Comment: "Time zone in local time. See decimal.Decimal.", Columns: []*catalog.Column{{Name: "id", Type: "int4", NotNull: true}}}},
	}}}
	schema := &config.SchemaConfig{Engine: "postgresql", Models: models, Sqlc: &config.SqlcConfig{Overrides: &config.SqlcOverridesConfig{
		Types: []config.SqlcTypeOverride{{DbType: "numeric", GoType: "example.org/other/decimal.Decimal"}},
	}}}
	data, err := Generate(schema, cat)
	require.NoError(t, err)
	buildModelPackage(t, data, map[string]string{})
	require.NotContains(t, string(data), "import (")
}

func TestModelImportConflicts(t *testing.T) {
	cat := &catalog.Catalog{Schemas: []*catalog.Schema{{Tables: []*catalog.Table{{
		Name: "orders", Columns: []*catalog.Column{{Name: "first", Type: "a"}, {Name: "second", Type: "b"}},
	}}}}}
	for _, tc := range []struct{ name, alias, path string }{
		{"qualifier", "amount", "example.org/other"},
		{"path", "price", "example.org/amount"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &config.SchemaConfig{Engine: "postgresql", Models: &config.ModelsConfig{PackageName: "models", TypeOverrides: []config.TypeOverrideConfig{
				{SqlType: "a", GoType: "amount.Decimal", Import: "example.org/amount"},
				{SqlType: "b", GoType: tc.alias + ".Price", Import: tc.path},
			}}}
			_, err := Generate(s, cat)
			require.ErrorContains(t, err, "example.org/amount")
			require.ErrorContains(t, err, tc.path)
			require.ErrorContains(t, err, tc.alias)
			require.ErrorContains(t, err, "orders.second")
		})
	}
}

func TestBuildModelPGTypeImports(t *testing.T) {
	for _, tc := range []struct{ driver, module, version, path string }{
		{"pgx/v4", "github.com/jackc/pgtype", "v1.0.0", "pgtype.go"},
		{"pgx/v5", "github.com/jackc/pgx/v5", "v5.0.0", "pgtype/pgtype.go"},
	} {
		t.Run(tc.driver, func(t *testing.T) {
			cat := &catalog.Catalog{Schemas: []*catalog.Schema{{Tables: []*catalog.Table{{Name: "orders", Columns: []*catalog.Column{{Name: "total", Type: "numeric"}}}}}}}
			data, err := Generate(&config.SchemaConfig{Engine: "postgresql", Models: &config.ModelsConfig{PackageName: "models", SqlPackage: tc.driver}}, cat)
			require.NoError(t, err)
			buildModelPackage(t, data, map[string]string{
				"go.mod":            "module example.org/shop\n\ngo 1.27.0\nrequire " + tc.module + " " + tc.version + "\nreplace " + tc.module + " => ./driver\n",
				"driver/go.mod":     "module " + tc.module + "\n\ngo 1.27.0\n",
				"driver/" + tc.path: "package pgtype\ntype Numeric struct{}\n",
				"models/check.go":   "package models\nvar _ = Order{}.Total\n",
			})
		})
	}
}

func TestModelImportExplicitQualifierMatchesPath(t *testing.T) {
	cfg := &config.SchemaConfig{Engine: "postgresql", Models: &config.ModelsConfig{
		PackageName: "models",
		TypeOverrides: []config.TypeOverrideConfig{{
			SqlType: "text", GoType: "wire.Event", Import: "example.org/shop/wire",
		}},
	}}
	cat := &catalog.Catalog{Schemas: []*catalog.Schema{{Tables: []*catalog.Table{{
		Name: "messages", Columns: []*catalog.Column{{Name: "event", Type: "text"}},
	}}}}}
	data, err := Generate(cfg, cat)
	require.NoError(t, err)
	buildModelPackage(t, data, map[string]string{
		"wire/event.go":   "package events\ntype Event string\n",
		"models/check.go": "package models\nimport \"example.org/shop/wire\"\nvar _ events.Event = Message{}.Event\n",
	})
}

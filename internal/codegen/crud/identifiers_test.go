package crud

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/codegen/naming"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

func TestCRUDIdentifiersSQLite(t *testing.T) {
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("sqlite3 is unavailable")
	}
	const ddl = `CREATE TABLE "order" ("key" INTEGER PRIMARY KEY, "select" TEXT, "CamelCase" TEXT, "end" TEXT, "has""quote" TEXT);`
	columns := []string{"key", "select", "CamelCase", "end", `has"quote`}
	method := func(name string, cfg *config.MethodConfig, soft bool) string {
		table := config.TableConfig{PrimaryColumn: "key", Crud: &config.TableCrudConfig{
			Methods: map[string]*config.MethodConfig{name: cfg},
		}}
		if soft {
			table.SoftDelete = &config.SoftDeleteConfig{Column: "end"}
		}
		return generateTable(t, "sqlite", "order", table, nil, columns)
	}
	create := method("create", &config.MethodConfig{SkipColumns: []string{"key", "end"}, ColumnValues: map[string]string{"select": "'old'", "CamelCase": "'name'", `has"quote`: "'last'"}, Returning: "key, select"}, false)
	get := method("get", nil, true)
	find := method("find", &config.MethodConfig{Where: map[string]config.WhereParamConfig{"order.select": {Value: "'old'"}}, Order: &config.OrderConfig{By: "CamelCase"}}, true)
	update := method("update", &config.MethodConfig{SkipColumns: []string{"key", "end", "CamelCase", `has"quote`}, ColumnValues: map[string]string{"select": "'new'"}, Returning: "*"}, false)
	softDelete := method("delete", nil, true)
	hardDelete := method("delete", nil, false)
	cmd := exec.CommandContext(t.Context(), sqlite, "-bail", ":memory:")
	cmd.Stdin = strings.NewReader(strings.Join([]string{ddl, ".parameter set ?1 1", create, get, find, update, softDelete, get, hardDelete, `SELECT count(*) FROM "order";`}, "\n"))
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
	require.Equal(t, "1|old\n1|old|name||last\n1|old|name||last\n1|new|name||last\n0\n", string(output))
	require.Contains(t, find, `WHERE "order"."select" = 'old' AND "end" IS NULL ORDER BY "CamelCase" DESC`)
}

func TestCRUDSQLExpressions(t *testing.T) {
	columns := []string{"id", "select", "Line.Item", `a"b`, "$9"}
	methods := map[string]*config.MethodConfig{
		"create":       {SkipColumns: []string{"id"}, ColumnValues: map[string]string{"select": "coalesce($1, 'x')"}, Returning: "select, Line.Item"},
		"get":          {},
		"find":         {Where: map[string]config.WhereParamConfig{`lower("select")`: {Operator: "LIKE", Value: "'A%'"}, "Sales.order.select": {}, "$9": {}}, WhereAdditional: []string{`"select" IS NOT NULL`}, Order: &config.OrderConfig{By: `coalesce("select", 'order')`}},
		"update":       {Returning: `coalesce("select", 'X,Y'), CURRENT_TIMESTAMP`},
		"batch_create": {},
	}
	table := config.TableConfig{PrimaryColumn: "$9", Crud: &config.TableCrudConfig{Methods: methods}}
	sql := generateTable(t, "postgresql", "Sales.order", table, nil, columns)
	for _, want := range []string{
		`INSERT INTO "Sales"."order" ("select", "Line.Item", "a""b", "$9")`,
		`VALUES (coalesce($1, 'x'), $2, $3, $4)`,
		`RETURNING "select", "Line.Item"`,
		`WHERE "$9"=$1 AND "Sales"."order"."select"=$2 AND lower("select") LIKE 'A%' AND ("select" IS NOT NULL)`,
		`ORDER BY coalesce("select", 'order') DESC`,
		`RETURNING coalesce("select", 'X,Y'), CURRENT_TIMESTAMP`,
		`INSERT INTO "Sales"."order" (id, "select", "Line.Item", "a""b", "$9")`,
	} {
		require.Contains(t, sql, want)
	}
}

func TestCRUDMySQLIdentifiers(t *testing.T) {
	table := config.TableConfig{PrimaryColumn: "key", Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{
		"update": {SkipColumns: []string{"key", "othername"}, ColumnValues: map[string]string{"mixedcase": "NOW()"}},
	}}}
	sql := generateTable(t, "mysql", "Shop.order", table, nil, []string{"key", "MixedCase", "a`b", "select", "OtherName"})
	require.Contains(t, sql, "UPDATE `Shop`.`order`\n\tSET `MixedCase`=NOW(), `a``b`=?, `select`=?\nWHERE `key`=?")
}

func TestTemplateIdentifierValues(t *testing.T) {
	gen := newTestGenerator(t, "postgresql")
	gen.templateDir = t.TempDir()
	dir := filepath.Join(gen.templateDir, "postgresql")
	require.NoError(t, os.Mkdir(dir, 0o755))
	const tmpl = `SELECT {{ .PrimaryColumn }} FROM {{ .TableName }} {{ .ReadWhere }} AND "manual" IS NOT NULL;`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "get.sql.tmpl"), []byte(tmpl), 0o600))
	table := config.TableConfig{PrimaryColumn: "select", SoftDelete: &config.SoftDeleteConfig{Column: "group"}, Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{"get": {}}}}
	sql, err := gen.GenerateTable("Sales.order", "sales_order", table, nil, []string{"select", "group"}, make(naming.Scope))
	require.NoError(t, err)
	require.Equal(t, `SELECT "select" FROM "Sales"."order" WHERE "select"=$1 AND "group" IS NULL AND "manual" IS NOT NULL;`+"\n", string(sql))
}

func TestReferenceOrExpression(t *testing.T) {
	id := identifiers{dialect: "postgresql", columns: []string{"id", "select", "unit.price"}}
	for _, tt := range []struct{ input, want string }{
		{"id", "id"},
		{"users.id", "users.id"},
		{" select ", ` "select" `},
		{"unit.price", `"unit.price"`},
		{"CURRENT_TIMESTAMP", "CURRENT_TIMESTAMP"},
		{"NULL", "NULL"},
		{`to_char("select", 'YYYY')`, `to_char("select", 'YYYY')`},
	} {
		require.Equal(t, tt.want, id.reference(tt.input))
	}
	require.Equal(t, `"Sales"."order".*, "select"`, id.projection("Sales.order.*, select"))
	require.Equal(t, "*", id.projection("*"))
}

func TestDuplicateMySQLFixedColumns(t *testing.T) {
	id := identifiers{dialect: "mysql", columns: []string{"Mixed"}}
	_, _, err := id.mysqlWriteOptions(nil, map[string]string{"mixed": "1", "Mixed": "2"})
	require.ErrorContains(t, err, "Mixed")
}

func TestValidateRawReturningNames(t *testing.T) {
	gen := newTestGenerator(t, "postgresql")
	table := config.TableConfig{Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{
		"create": {Returning: "select, Missing"},
	}}}
	err := gen.ValidateMethods("orders", "public", table, nil, []string{"id", "select"})
	require.ErrorContains(t, err, "Missing")
}

func TestQualifiedIdentifierSpelling(t *testing.T) {
	for _, tt := range []struct{ engine, key, table, placeholder string }{
		{"sqlite", "line-item", `"line-item"`, "?"},
		{"postgresql", `has"quote`, `"has""quote"`, "$1"},
		{"postgresql", "Sales.Region.order", `"Sales.Region"."order"`, "$1"},
		{"postgresql", "user", `"user"`, "$1"},
	} {
		t.Run(tt.key, func(t *testing.T) {
			columns := []string{"select", "other"}
			field := tt.key + ".select"
			method := &config.MethodConfig{Where: map[string]config.WhereParamConfig{field: {}}, Order: &config.OrderConfig{By: field}}
			methods := map[string]*config.MethodConfig{"find": method}
			if tt.engine == "postgresql" {
				methods["create"] = &config.MethodConfig{Returning: tt.key + ".*, select"}
			}
			table := config.TableConfig{Crud: &config.TableCrudConfig{Methods: methods}}
			schema := config.ParseTableKey(tt.key).Schema
			gen := newTestGenerator(t, tt.engine)
			require.NoError(t, gen.ValidateMethods(tt.key, schema, table, nil, columns))
			sql := generateTable(t, tt.engine, tt.key, table, nil, columns)
			require.Contains(t, sql, "FROM "+tt.table)
			require.Contains(t, sql, `WHERE `+tt.table+`."select"=`+tt.placeholder+` ORDER BY `+tt.table+`."select" DESC`)
			if tt.engine == "postgresql" {
				require.Contains(t, sql, `RETURNING `+tt.table+`.*, "select"`)
			}
			method.Order.By = field + " + 1"
			require.Contains(t, generateTable(t, tt.engine, tt.key, table, nil, columns), "ORDER BY "+field+" + 1 DESC")
			method.Order.By = tt.key + ".missing"
			require.ErrorContains(t, gen.ValidateMethods(tt.key, schema, table, nil, columns), "missing")
		})
	}
}

func TestMySQLPrimaryFilterSpelling(t *testing.T) {
	where := map[string]config.WhereParamConfig{"id": {}, "name": {Value: "'test'"}}
	table := config.TableConfig{PrimaryColumn: "ID", Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{"get": {Where: where}}}}
	sql := generateTable(t, "mysql", "users", table, nil, []string{"ID", "name"})
	require.Contains(t, sql, "WHERE `ID`=? AND name = 'test'")
	require.Equal(t, 1, strings.Count(sql, "?"))
	require.Len(t, where, 2)
}

func TestQualifiedFilterOnBareTable(t *testing.T) {
	gen := newTestGenerator(t, "postgresql").ForTable(nil, &catalog.Table{Schema: "public", Name: "line-item"})
	method := &config.MethodConfig{Where: map[string]config.WhereParamConfig{"public.line-item.select": {}}}
	table := config.TableConfig{Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{"find": method}}}
	sql, err := gen.GenerateTable("line-item", "line_item", table, nil, []string{"select"}, make(naming.Scope))
	require.NoError(t, err)
	require.Contains(t, string(sql), `FROM "line-item" WHERE public."line-item"."select"=$1`)
}

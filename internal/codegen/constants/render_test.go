package constants

import (
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRender(t *testing.T) {
	data, err := render("store", []table{
		{name: "orders", goName: "Orders", columns: []column{{"id", "ID"}, {"total", "Total"}}},
		{name: "shop.orders", goName: "ShopOrders", columns: []column{{"id", "ID"}, {"amount", "Amount"}}},
		{name: "countries", goName: "Countries"},
	})
	require.NoError(t, err)
	src := string(data)
	require.NotContains(t, src, "import")
	require.NotContains(t, src, "StructName")
	require.NotContains(t, src, "TableNameOrders")
	require.NotContains(t, src, "ColumnNameOrders")
	require.NotContains(t, src, "OrdersColumnNames")
	require.NotContains(t, src, "CountriesColumns")
	require.Contains(t, src, "func OrdersColumns() ColumnNames {\n\treturn ColumnNames{\n\t\tColumnOrdersID,\n\t\tColumnOrdersTotal,\n\t}")
	require.Contains(t, src, "func ShopOrdersColumns() ColumnNames {\n\treturn ColumnNames{\n\t\tColumnShopOrdersID,\n\t\tColumnShopOrdersAmount,\n\t}")

	files := token.NewFileSet()
	file, err := parser.ParseFile(files, "constants_gen.go", data, 0)
	require.NoError(t, err)
	pkg, err := new(types.Config).Check("store", files, []*ast.File{file}, nil)
	require.NoError(t, err)
	for name, value := range map[string]string{
		"TableOrders": "orders", "TableShopOrders": "shop.orders", "TableCountries": "countries",
		"ColumnOrdersID": "id", "ColumnShopOrdersID": "id", "ColumnShopOrdersAmount": "amount",
	} {
		obj, ok := pkg.Scope().Lookup(name).(*types.Const)
		require.True(t, ok, name)
		require.Equal(t, value, constant.StringVal(obj.Val()))
	}
}

func TestRenderTableOnly(t *testing.T) {
	data, err := render("store", []table{{name: "countries", goName: "Countries"}})
	require.NoError(t, err)
	require.Contains(t, string(data), `TableCountries TableName = "countries"`)
	require.NotContains(t, string(data), "import")
	require.NotContains(t, string(data), "Column")
}

func TestRenderInvalidNames(t *testing.T) {
	for _, tc := range []struct {
		name   string
		tables []table
		want   string
	}{
		{"empty table", []table{{name: "---"}}, "empty Go identifier"},
		{"empty column", []table{{"x", "X", []column{{"---", ""}}}}, "empty Go identifier"},
		{"invalid rename", []table{{name: "x", goName: "In-valid"}}, "invalid Go identifier"},
		{"reserved type", []table{{name: "name", goName: "Name"}}, "TableName"},
		{"schema prefix", []table{{name: "shop_orders", goName: "ShopOrders"}, {name: "shop.orders", goName: "ShopOrders"}}, "TableShopOrders"},
		{"across tables", []table{{"a", "A", []column{{"b_id", "BID"}}}, {"a_b", "AB", []column{{"id", "ID"}}}}, "ColumnABID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := render("store", tc.tables)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

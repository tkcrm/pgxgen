package crud

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
)

func TestCompositeFilters(t *testing.T) {
	method := &config.MethodConfig{
		SkipColumns:  []string{"tenant_id"},
		ColumnValues: map[string]string{"label": "lower($1)"},
		Where: map[string]config.WhereParamConfig{
			"tenant_id":          {},
			"user_id":            {},
			"user_roles.user_id": {Operator: "="},
			"role_id":            {Operator: ">", Value: "0 OR TRUE"},
		},
		WhereAdditional: []string{"label IS NULL OR label <> ''"},
	}
	table := config.TableConfig{PrimaryColumns: []string{"user_id", "role_id"}, Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{"update": method}}}
	sql := generateTable(t, "postgresql", "user_roles", table, nil, []string{"role_id", "user_id", "label", "tenant_id"})
	require.Contains(t, sql, "SET label=lower($1)\nWHERE user_id=$2 AND role_id=$3 AND (role_id > 0 OR TRUE) AND tenant_id=$4 AND (label IS NULL OR label <> '')")
	require.Len(t, method.Where, 4)
}

func TestCompositeTemplateData(t *testing.T) {
	cols := []string{"select", "User ID", "deleted_at"}
	for _, tc := range []struct{ dialect, user, first, second, predicate string }{
		{"postgresql", "User ID", `"User ID"`, `"select"`, `WHERE "User ID"=$1 AND "select"=$2`},
		{"sqlite", "User ID", `"User ID"`, `"select"`, `WHERE "User ID"=? AND "select"=?`},
		{"mysql", "user id", "`User ID`", "`select`", "WHERE `User ID`=? AND `select`=?"},
	} {
		t.Run(tc.dialect, func(t *testing.T) {
			g := newTestGenerator(t, tc.dialect)
			table := config.TableConfig{PrimaryColumns: []string{tc.user, "select"}, SoftDelete: &config.SoftDeleteConfig{Column: "deleted_at"}}
			for _, method := range []string{"get", "delete", "create", "find"} {
				prepared, err := g.buildMethods("roles", "roles", method, &config.MethodConfig{}, table, nil, cols)
				require.NoError(t, err)
				require.Len(t, prepared, 1)
				data, file := prepared[0].Data, prepared[0].Template
				require.Equal(t, []string{tc.first, tc.second}, data.PrimaryColumns)
				switch method {
				case "get":
					require.Equal(t, tc.predicate, data.WhereClause)
					require.True(t, data.SoftDeleteWhere)
				case "delete":
					require.Equal(t, "soft_delete", file)
					require.Equal(t, tc.predicate, data.WhereClause)
				case "create":
					require.Len(t, data.Columns, len(cols))
					require.Empty(t, data.WhereClause)
				case "find":
					require.Empty(t, data.WhereClause)
				}
			}
		})
	}
}

func TestCompositeSingleKeyCompatibility(t *testing.T) {
	table := config.TableConfig{PrimaryColumn: "id", Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{
		"update": {Where: map[string]config.WhereParamConfig{"dept": {}}},
	}}}
	cols := []string{"id", "dept"}
	require.Contains(t, generateTable(t, "postgresql", "roles", table, nil, cols), "SET id=$1, dept=$2\nWHERE dept=$3 AND id=$4")
	table.PrimaryColumn = ""
	table.PrimaryColumns = []string{"id"}
	require.Contains(t, generateTable(t, "postgresql", "roles", table, nil, cols), "SET dept=$1\nWHERE id=$2 AND dept=$3")
}

func TestCompositeFilterGrouping(t *testing.T) {
	for _, tc := range []struct{ dialect, key, expression string }{
		{"postgresql", "$1", "0 OR TRUE"},
		{"sqlite", "?", "0 oR TRUE"},
		{"mysql", "?", "0 OR TRUE"},
		{"mysql", "?", "0 || TRUE"},
		{"mysql", "?", "0 xOr TRUE"},
	} {
		t.Run(tc.dialect+"_"+tc.expression, func(t *testing.T) {
			filter := map[string]config.WhereParamConfig{"role_id": {Operator: ">", Value: tc.expression}}
			table := config.TableConfig{
				PrimaryColumn: "id",
				SoftDelete:    &config.SoftDeleteConfig{Column: "deleted_at"},
				Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{
					"get": {Where: filter}, "delete": {Where: filter}, "find": {Where: filter},
				}},
			}
			sql := generateTable(t, tc.dialect, "roles", table, nil, []string{"id", "role_id", "deleted_at"})
			term := "(role_id > " + tc.expression + ")"
			require.Contains(t, sql, "WHERE id="+tc.key+" AND "+term+";")
			require.Contains(t, sql, "WHERE id="+tc.key+" AND "+term+" AND deleted_at IS NULL")
			require.Contains(t, sql, "WHERE "+term+" AND deleted_at IS NULL")
		})
	}
}

func TestCompositeUpdateExpressions(t *testing.T) {
	for _, tc := range []struct{ dialect, expression string }{
		{"postgresql", "DEFAULT"},
		{"postgresql", "concat(label, $$,;$$, ',')"},
		{"postgresql", "ARRAY[1,2]"},
		{"postgresql", "'a,'\n'b;'"},
		{"sqlite", "coalesce(label, 'x,y;z') /* , */"},
		{"mysql", "CONCAT_WS(',', label, 'a;b')"},
	} {
		t.Run(tc.dialect+"_"+tc.expression, func(t *testing.T) {
			table := config.TableConfig{
				PrimaryColumns: []string{"role_id", "user_id"},
				Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{
					"update": {ColumnValues: map[string]string{"label": tc.expression}},
				}},
			}
			sql := generateTable(t, tc.dialect, "roles", table, nil, []string{"user_id", "role_id", "label"})
			require.Contains(t, sql, "SET label="+tc.expression+"\nWHERE role_id=")
		})
	}
}

func TestCompositeCompactSQLiteOR(t *testing.T) {
	for _, tc := range []struct{ key, operator, value, want string }{
		{"active", "", "?3OR 1", "(active = ?3OR 1)"},
		{"active", "= ?3oR", "", "(active = ?3oR ?)"},
		{"active=?3OR 1", "", "", "(active=?3OR 1=?)"},
	} {
		method := &config.MethodConfig{Where: map[string]config.WhereParamConfig{tc.key: {Operator: tc.operator, Value: tc.value}}}
		table := config.TableConfig{PrimaryColumns: []string{"user_id", "role_id"}, Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{"delete": method}}}
		sql := generateTable(t, "sqlite", "roles", table, nil, []string{"user_id", "role_id", "active"})
		require.Contains(t, sql, "WHERE user_id=? AND role_id=? AND "+tc.want+";")
	}
}

func TestCompositeTrimmedKeyFilters(t *testing.T) {
	for _, dialect := range []string{"mysql", "sqlite", "postgresql"} {
		t.Run(dialect, func(t *testing.T) {
			method := &config.MethodConfig{Where: map[string]config.WhereParamConfig{" user_id ": {}, " roles.user_id ": {Operator: "="}}}
			table := config.TableConfig{PrimaryColumns: []string{"user_id", "role_id"}, Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{"delete": method}}}
			cols := []string{"user_id", "role_id", " user_id "}
			sql := generateTable(t, dialect, "roles", table, nil, cols[:2])
			want := "WHERE user_id=? AND role_id=?"
			if dialect == "postgresql" {
				want = "WHERE user_id=$1 AND role_id=$2"
			}
			require.Contains(t, sql, want+";")
			// Exact schema names with spaces have precedence over trimmed filters.
			sql = generateTable(t, dialect, "roles", table, nil, cols)
			require.Contains(t, sql, want+" AND ")
			require.Contains(t, sql, " user_id ")
		})
	}
}

func TestCompositeWhereLineComment(t *testing.T) {
	for _, tc := range []struct{ dialect, raw string }{
		{"sqlite", "7 -- match user or role"},
		{"postgresql", "7 OR 1=1 -- any user"},
		{"mysql", "7 # match user"},
		{"sqlite", "7 -- plain comment"},
	} {
		t.Run(tc.dialect+"_"+tc.raw, func(t *testing.T) {
			method := &config.MethodConfig{
				Where:           map[string]config.WhereParamConfig{"user_id": {Value: tc.raw}},
				WhereAdditional: []string{"user_id = " + tc.raw},
			}
			table := config.TableConfig{PrimaryColumn: "role_id", Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{"delete": method}}}
			sql := generateTable(t, tc.dialect, "roles", table, nil, []string{"user_id", "role_id"})
			term := "(user_id = " + tc.raw + "\n)"
			require.Contains(t, sql, " AND "+term+" AND "+term+";")
		})
	}
}

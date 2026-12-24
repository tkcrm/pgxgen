package crud

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/codegen/naming"
	"github.com/tkcrm/pgxgen/internal/config"
)

func TestPostgreSQLStatementParameters(t *testing.T) {
	for _, tc := range []struct {
		name   string
		method string
		cfg    config.MethodConfig
		want   string
	}{
		{
			name:   "balance and key are independent",
			method: "update",
			cfg: config.MethodConfig{
				SkipColumns:  []string{"id", "name"},
				ColumnValues: map[string]string{"balance": "balance + $1"},
			},
			want: "SET balance=balance + $1\nWHERE id=$2;",
		},
		{
			name:   "later value reserves earlier parameter before insert",
			method: "create",
			cfg: config.MethodConfig{
				ColumnValues:    map[string]string{"balance": "$1 + $1"},
				Where:           map[string]config.WhereParamConfig{"name": {Value: "$2"}},
				WhereAdditional: []string{"id = $3"},
			},
			want: "VALUES ($2, $3, $1 + $1);",
		},
		{
			name:   "mixed filters and overwritten key",
			method: "update",
			cfg: config.MethodConfig{
				SkipColumns:  []string{"id"},
				ColumnValues: map[string]string{"balance": "balance + $2"},
				Where: map[string]config.WhereParamConfig{
					"id":      {Value: "$3"},
					"name":    {},
					"balance": {Operator: ">=", Value: "$1"},
				},
				WhereAdditional: []string{"balance <= $4"},
			},
			want: "SET name=$3, balance=balance + $2\nWHERE balance >= $1 AND id=$5 AND name=$6 AND (balance <= $4);",
		},
		{
			name:   "ignored columns and quoted text do not reserve numbers",
			method: "update",
			cfg: config.MethodConfig{
				SkipColumns: []string{"id"},
				ColumnValues: map[string]string{
					"id":      "$2",
					"missing": "$3",
					"name":    "'$2' || $$ $3 $$ || $tag$ $2 $tag$ /* $3 */ || -- $2\n $1",
				},
			},
			want: "balance=$2\nWHERE id=$3;",
		},
		{
			name:   "explicit parameters can be reused across clauses",
			method: "update",
			cfg: config.MethodConfig{
				SkipColumns:     []string{"id"},
				ColumnValues:    map[string]string{"balance": "balance + $2"},
				WhereAdditional: []string{"balance >= $2"},
				Returning:       "balance - $1",
			},
			want: "SET name=$3, balance=balance + $2\nWHERE id=$4 AND (balance >= $2)\n\tRETURNING balance - $1;",
		},
		{
			name:   "parameter in where key",
			method: "delete",
			cfg: config.MethodConfig{
				Where: map[string]config.WhereParamConfig{"coalesce(balance, $1)": {}},
			},
			want: "WHERE coalesce(balance, $1)=$2 AND id=$3;",
		},
		{
			name:   "implicit argument fills the gap",
			method: "update",
			cfg: config.MethodConfig{
				SkipColumns:  []string{"id", "name"},
				ColumnValues: map[string]string{"balance": "balance + $2"},
			},
			want: "SET balance=balance + $2\nWHERE id=$1;",
		},
		{
			name:   "range comparison",
			method: "delete",
			cfg: config.MethodConfig{
				Where: map[string]config.WhereParamConfig{"balance": {Operator: "BETWEEN $1 AND"}},
			},
			want: "WHERE balance BETWEEN $1 AND $2 AND id=$3;",
		},
		{
			name:   "copy omits fixed expressions and filters",
			method: "batch_create",
			cfg: config.MethodConfig{
				ColumnValues:    map[string]string{"balance": "$1"},
				WhereAdditional: []string{"id = $2"},
			},
			want: "VALUES ($1, $2);",
		},
		{
			name:   "read ignores column values and reserves order expression",
			method: "find",
			cfg: config.MethodConfig{
				ColumnValues: map[string]string{"balance": "$2"},
				Where:        map[string]config.WhereParamConfig{"name": {}},
				Order:        &config.OrderConfig{By: "balance + $1"},
				Limit:        true,
			},
			want: "WHERE name=$2 ORDER BY balance + $1 DESC LIMIT $3 OFFSET $4;",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			table := config.TableConfig{
				PrimaryColumn: "id",
				Crud:          &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{tc.method: &tc.cfg}},
			}
			sql := generateTable(t, "postgresql", "users", table, nil, []string{"id", "name", "balance"})
			require.Contains(t, sql, tc.want)
		})
	}
}

func TestQuestionMarkWriteParameters(t *testing.T) {
	for _, engine := range []string{"mysql", "sqlite"} {
		t.Run(engine, func(t *testing.T) {
			t.Parallel()
			table := config.TableConfig{
				PrimaryColumn: "id",
				Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{
					"create": {ColumnValues: map[string]string{"name": "'$1'"}},
					"update": {SkipColumns: []string{"id"}, ColumnValues: map[string]string{"balance": "balance + ?"}},
				}},
			}
			sql := generateTable(t, engine, "users", table, nil, []string{"id", "name", "balance"})
			require.Contains(t, sql, "VALUES (?, '$1', ?);")
			require.Contains(t, sql, "SET name=?, balance=balance + ?\nWHERE id=?;")
		})
	}
}

func TestPostgreSQLParameterScanError(t *testing.T) {
	const invalid = "$tag$unterminated"
	for _, tc := range []struct {
		field  string
		method string
		cfg    config.MethodConfig
	}{
		{"column_values.name", "update", config.MethodConfig{ColumnValues: map[string]string{"name": invalid}}},
		{"where key", "get", config.MethodConfig{Where: map[string]config.WhereParamConfig{invalid: {}}}},
		{"where.name.operator", "get", config.MethodConfig{Where: map[string]config.WhereParamConfig{"name": {Operator: invalid}}}},
		{"where.name.value", "get", config.MethodConfig{Where: map[string]config.WhereParamConfig{"name": {Value: invalid}}}},
		{"where_additional[0]", "delete", config.MethodConfig{WhereAdditional: []string{invalid}}},
		{"returning", "create", config.MethodConfig{Returning: invalid}},
		{"order", "find", config.MethodConfig{Order: &config.OrderConfig{By: invalid}}},
	} {
		t.Run(tc.field, func(t *testing.T) {
			t.Parallel()
			table := config.TableConfig{
				PrimaryColumn: "id",
				Crud:          &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{tc.method: &tc.cfg}},
			}
			gen := newTestGenerator(t, "postgresql")
			sql, err := gen.GenerateTable("users", "users", table, nil, testColumns, make(naming.Scope))
			require.ErrorContains(t, err, "users."+tc.method+": scan "+tc.field)
			require.Empty(t, sql)
		})
	}
}

func TestPostgreSQLInvalidParameterNumbers(t *testing.T) {
	for _, tc := range []struct {
		expression string
		want       string
	}{
		{"balance + $0", "column_values.balance: invalid parameter $0"},
		{"balance + $3", "missing parameter $2"},
		{"balance + $1 + $1 + $4", "missing parameter $3"},
		{"balance + $99999999", "missing parameter $2"},
	} {
		t.Run(tc.expression, func(t *testing.T) {
			t.Parallel()
			table := config.TableConfig{
				PrimaryColumn: "id",
				Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{
					"update": {SkipColumns: []string{"id"}, ColumnValues: map[string]string{"balance": tc.expression}},
				}},
			}
			gen := newTestGenerator(t, "postgresql")
			sql, err := gen.GenerateTable("users", "users", table, nil, []string{"id", "balance"}, make(naming.Scope))
			require.ErrorContains(t, err, "users.update")
			require.ErrorContains(t, err, tc.want)
			require.Empty(t, sql)
		})
	}
}

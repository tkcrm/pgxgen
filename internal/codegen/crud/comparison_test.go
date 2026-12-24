package crud

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/sqlfmt"
	"github.com/tkcrm/pgxgen/internal/sqlfmt/formatters"
	"github.com/tkcrm/pgxgen/internal/sqlfmt/lexer"
)

func deleteByName(t *testing.T, dialect, operator, value string) string {
	t.Helper()
	table := config.TableConfig{Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{
		"delete": {Where: map[string]config.WhereParamConfig{"name": {Operator: operator, Value: value}}},
	}}}
	return generateTable(t, dialect, "users", table, nil, []string{"id", "name"})
}

func TestLegacyComparisons(t *testing.T) {
	for _, tc := range []struct{ dialect, value, want string }{
		{"sqlite", "IS+1", "name IS+1"},
		{"sqlite", "glob.pattern", "name = glob.pattern"},
		{"sqlite", "gLoB 'a*'", "name gLoB 'a*'"},
		{"sqlite", "NOT GLOB 'a*'", "name NOT GLOB 'a*'"},
		{"sqlite", "REGEXP '^a'", "name REGEXP '^a'"},
		{"sqlite", "MATCH :term", "name MATCH :term"},
		{"sqlite", "ISNULL", "name ISNULL"},
		{"sqlite", "NOTNULL", "name NOTNULL"},
		{"sqlite", "glob('a*', name)", "name = glob('a*', name)"},
		{"sqlite", "like('a%', name)", "name = like('a%', name)"},
		{"sqlite", "GLOB (lower('a*'))", "name GLOB (lower('a*'))"},
		{"sqlite", "glob", "name = glob"},
		{"sqlite", "glob$pattern", "name = glob$pattern"},
		{"sqlite", "glob_pattern", "name = glob_pattern"},
		{"sqlite", "@needle", "name = @needle"},
		{"sqlite", "?1", "name = ?1"},
		{"sqlite", "~1", "name = ~1"},
		{"sqlite", "NOT active", "name = NOT active"},
		{"mysql", "LIKE'a%'", "name LIKE'a%'"},
		{"mysql", "LIKE@needle", "name LIKE@needle"},
		{"mysql", "LIKE?", "name LIKE?"},
		{"postgresql", "LIKE'a%'", "name LIKE'a%'"},
		{"postgresql", "NOT ILIKE'a%'", "name NOT ILIKE'a%'"},
		{"mysql", "RLIKE '^a'", "name RLIKE '^a'"},
		{"mysql", "NOT REGEXP '^a'", "name NOT REGEXP '^a'"},
		{"mysql", "@needle", "name = @needle"},
		{"mysql", "MATCH(name) AGAINST(?)", "name = MATCH(name) AGAINST(?)"},
		{"postgresql", "@> $1", "name @> $1"},
		{"postgresql", "&& ARRAY[1]", "name && ARRAY[1]"},
		{"postgresql", "? 'key'", "name ? 'key'"},
		{"postgresql", "NOT ILIKE 'a%'", "name NOT ILIKE 'a%'"},
		{"postgresql", "!~* $1", "name !~* $1"},
		{"postgresql", "IN($1, $2)", "name IN($1, $2)"},
		{"postgresql", "glob", "name = glob"},
		{"postgresql", "lower($1)", "name = lower($1)"},
	} {
		t.Run(tc.dialect+"/"+tc.value, func(t *testing.T) {
			require.Contains(t, deleteByName(t, tc.dialect, "", tc.value), "WHERE "+tc.want+";")
		})
	}
	require.Contains(t, deleteByName(t, "sqlite", "GLOB", "'a*'"), "WHERE name GLOB 'a*';")
	require.Contains(t, deleteByName(t, "sqlite", "=", "glob('a*', name)"), "WHERE name = glob('a*', name);")
}

// The sqlc CLI already linked by generator_test.go registers the ncruces
// sqlite3 driver. Keep database execution here so sqlfmt tests stay lightweight.
func TestSQLiteFilterExecution(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	_, err = db.ExecContext(ctx, "CREATE TABLE users(id INTEGER PRIMARY KEY, name TEXT NOT NULL); INSERT INTO users VALUES (1,'alice'), (2,'Bob'), (3,'ada');")
	require.NoError(t, err)
	for _, tc := range []struct {
		value, want string
		args        []any
	}{
		{"GLOB 'a*'", "Bob", nil},
		{"LIKE'a%'", "Bob", nil},
		{"LIKE?1", "Bob", []any{"a%"}},
		{"IS?1", "alice,ada", []any{"Bob"}},
		{"GLOB?1", "Bob", []any{"a*"}},
		{"NOT GLOB?1", "alice,ada", []any{"a*"}},
	} {
		t.Run(tc.value, func(t *testing.T) {
			tx, err := db.BeginTx(ctx, nil)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, tx.Rollback()) })
			_, err = tx.ExecContext(ctx, deleteByName(t, "sqlite", "", tc.value), tc.args...)
			require.NoError(t, err)
			var names string
			require.NoError(t, tx.QueryRowContext(ctx, "SELECT group_concat(name ORDER BY id) FROM users").Scan(&names))
			require.Equal(t, tc.want, names)
		})
	}
	for _, tc := range []struct {
		query, want string
		args        []any
	}{
		{"select :name || @Suffix;", "AB", []any{sql.Named("name", "A"), sql.Named("Suffix", "B")}},
		{"select :sElEcT||@Suffix||$item::key(a;b)||:sElEcT;", "ABCA", []any{sql.Named("sElEcT", "A"), sql.Named("Suffix", "B"), sql.Named("item::key(a;b)", "C")}},
	} {
		t.Run(tc.query, func(t *testing.T) {
			opts := formatters.DefaultOptions()
			opts.Dialect = lexer.DialectSQLite
			src := []byte(tc.query)
			first, err := sqlfmt.FormatFileStrict(src, opts)
			require.NoError(t, err)
			second, err := sqlfmt.FormatFileStrict(first, opts)
			require.NoError(t, err)
			require.Equal(t, first, second)
			for _, statement := range [][]byte{src, first, second} {
				var result string
				err := db.QueryRowContext(ctx, string(statement), tc.args...).Scan(&result)
				require.NoError(t, err, "%s", statement)
				require.Equal(t, tc.want, result)
			}
		})
	}
}

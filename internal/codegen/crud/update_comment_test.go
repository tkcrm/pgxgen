package crud

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
)

func TestUpdateValueLineComment(t *testing.T) {
	for _, tc := range []struct{ engine, comment, want string }{
		{"sqlite", "-- normalize", "visits=?, score=?"},
		{"postgresql", "-- normalize", "visits=$1, score=$2"},
		{"mysql", "-- normalize", "visits=?, score=?"},
		{"mysql", "# normalize", "visits=?, score=?"},
	} {
		t.Run(tc.engine+tc.comment, func(t *testing.T) {
			table := config.TableConfig{PrimaryColumn: "id", Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{
				"update": {SkipColumns: []string{"id"}, ColumnValues: map[string]string{"name": "upper(name) " + tc.comment}},
			}}}
			query := generateTable(t, tc.engine, "users", table, nil, []string{"id", "name", "visits", "score"})
			if tc.engine == "sqlite" {
				// The existing sqlc CLI tests register the ncruces sqlite3 driver.
				db, err := sql.Open("sqlite3", ":memory:")
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, db.Close()) })
				ctx := t.Context()
				_, err = db.ExecContext(ctx, "CREATE TABLE users(id INTEGER PRIMARY KEY, name TEXT, visits INTEGER, score INTEGER); INSERT INTO users VALUES(1,'ada',0,0),(2,'bob',0,0);")
				require.NoError(t, err)
				_, err = db.ExecContext(ctx, query, 7, 42, 1)
				require.NoError(t, err)
				var rows string
				require.NoError(t, db.QueryRowContext(ctx, "SELECT group_concat(name || ':' || visits || ':' || score ORDER BY id) FROM users").Scan(&rows))
				require.Equal(t, "ADA:7:42,bob:0:0", rows)
			}
			require.Contains(t, query, "upper(name) "+tc.comment+"\n, "+tc.want)
		})
	}
}

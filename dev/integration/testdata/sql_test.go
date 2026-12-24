package integration

import (
	"testing"

	"example.org/pgxgen/integration/base/internal/store/repos/users"
	"github.com/stretchr/testify/require"
)

func open(t *testing.T) (users.DBTX, func(string), func(string) int) {
	db := OpenSQL(t)
	return db, func(query string) {
			t.Helper()
			_, err := db.ExecContext(t.Context(), query)
			require.NoError(t, err, query)
		}, func(query string) int {
			t.Helper()
			var n int
			require.NoError(t, db.QueryRowContext(t.Context(), query).Scan(&n), query)
			return n
		}
}

func create(t *testing.T, q *users.Queries, email string) {
	t.Helper()
	require.NoError(t, q.Create(t.Context(), email))
}

func update(t *testing.T, q *users.Queries, args users.UpdateParams) {
	t.Helper()
	require.NoError(t, q.Update(t.Context(), args))
}

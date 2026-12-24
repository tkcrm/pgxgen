package integration

import (
	"testing"

	"example.org/pgxgen/integration/base/internal/store/repos/users"
	"github.com/stretchr/testify/require"
)

func open(t *testing.T) (users.DBTX, func(string), func(string) int) {
	db := OpenPostgres(t)
	return db, func(query string) {
			t.Helper()
			_, err := db.Exec(t.Context(), query)
			require.NoError(t, err, query)
		}, func(query string) int {
			t.Helper()
			var n int
			require.NoError(t, db.QueryRow(t.Context(), query).Scan(&n), query)
			return n
		}
}

func create(t *testing.T, q *users.Queries, email string) {
	t.Helper()
	row, err := q.Create(t.Context(), email)
	require.NoError(t, err)
	require.Equal(t, email, row.Email)
	require.True(t, row.CreatedAt.Valid)
}

func update(t *testing.T, q *users.Queries, args users.UpdateParams) {
	t.Helper()
	row, err := q.Update(t.Context(), args)
	require.NoError(t, err)
	require.Equal(t, args.ID, row.ID)
	require.Equal(t, args.Email, row.Email)
}

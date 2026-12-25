package store

import (
	"database/sql"
	"os"
	"testing"

	_ "github.com/ncruces/go-sqlite3/driver"
	"github.com/stretchr/testify/require"
)

func TestTextKeys(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite3", "file::memory:?_timefmt=sqlite")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	ddl, err := os.ReadFile("../schema.sql")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, string(ddl))
	require.NoError(t, err)

	// These pairs collapse to the same Go value with time.Time, bool or int64.
	for _, pair := range [][2]string{{"2020-01-01 00:00:00.000", "2020-01-01 00:00:00"}, {"true", "1"}, {"01", "1"}} {
		_, err = db.ExecContext(ctx, "INSERT INTO users VALUES (?, 'first'), (?, 'second')", pair[0], pair[1])
		require.NoError(t, err)
		q := New(db)
		row, err := q.GetUser(ctx, pair[0])
		require.NoError(t, err)
		require.Equal(t, "first", row.Name)
		require.NoError(t, q.DeleteUser(ctx, row.ID))
		_, err = q.GetUser(ctx, pair[0])
		require.ErrorIs(t, err, sql.ErrNoRows)
		other, err := q.GetUser(ctx, pair[1])
		require.NoError(t, err)
		require.Equal(t, "second", other.Name)
		require.NoError(t, q.DeleteUser(ctx, other.ID))
	}
}

package store

import (
	"database/sql"
	"os"
	"testing"

	_ "github.com/ncruces/go-sqlite3/driver"
	"github.com/stretchr/testify/require"
)

func TestIntegerKeys(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	ddl, err := os.ReadFile("../schema.sql")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, string(ddl))
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, "INSERT INTO users VALUES (42, 1), (9007199254740995, 2), (9007199254740996, 3)")
	require.NoError(t, err)

	q := New(db)
	first, err := q.FindUsers(ctx, 1)
	require.NoError(t, err)
	require.Len(t, first, 1)
	require.Equal(t, int64(9007199254740996), first[0].ID)
	second, err := q.FindUsersAfter(ctx, FindUsersAfterParams{ID: first[0].ID, Limit: 1})
	require.NoError(t, err)
	require.Len(t, second, 1)
	require.Equal(t, int64(9007199254740995), second[0].ID)
	third, err := q.FindUsersAfter(ctx, FindUsersAfterParams{ID: second[0].ID, Limit: 1})
	require.NoError(t, err)
	require.Len(t, third, 1)
	require.Equal(t, int64(42), third[0].ID)
	require.NoError(t, q.DeleteUser(ctx, second[0].ID))
	remaining, err := q.FindUsers(ctx, 3)
	require.NoError(t, err)
	require.Len(t, remaining, 2)
	require.Equal(t, int64(9007199254740996), remaining[0].ID)
	require.Equal(t, int64(42), remaining[1].ID)
}

package integration

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	"example.org/pgxgen/integration/base/internal/store/repos/users"
	soft "example.org/pgxgen/integration/internal/store/repos/users"
	"github.com/stretchr/testify/require"
)

func TestCRUD(t *testing.T) {
	ctx := t.Context()
	db, exec, count := open(t)
	migration := func(name string) string {
		t.Helper()
		data, err := os.ReadFile("../sql/migrations/" + os.Getenv("PGXGEN_TEST_ENGINE") + "/" + name)
		require.NoError(t, err)
		return string(data)
	}
	ddl := migration("001_users.sql")
	require.True(t, strings.HasPrefix(ddl, "CREATE TABLE users ("))
	exec(strings.Replace(ddl, "CREATE TABLE", "CREATE TEMPORARY TABLE", 1))

	q := users.New(db)
	// Keep insertion order different from both timestamp orderings.
	for _, email := range []string{"first@example.org", "third@example.org", "second@example.org"} {
		create(t, q, email)
	}
	// Avoid relying on clock precision or the order of ties.
	exec("UPDATE users SET created_at='2002-01-01 00:00:00' WHERE email='first@example.org'")
	exec("UPDATE users SET created_at='2001-01-01 00:00:00' WHERE email='second@example.org'")
	exec("UPDATE users SET created_at='2000-01-01 00:00:00' WHERE email='third@example.org'")
	total, err := q.Total(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 3, total)
	rows, err := q.Find(ctx, users.FindParams{Limit: 3})
	require.NoError(t, err)
	require.Len(t, rows, 3)
	first, second, third := rows[0], rows[1], rows[2]
	require.Equal(t, "first@example.org", first.Email)
	require.Equal(t, "second@example.org", second.Email)
	require.Equal(t, "third@example.org", third.Email)
	require.False(t, second.UpdatedAt.Valid)
	page, err := q.Find(ctx, users.FindParams{Limit: 1, Offset: 1})
	require.NoError(t, err)
	require.Len(t, page, 1)
	require.Equal(t, second, page[0])

	update(t, q, users.UpdateParams{ID: first.ID, Email: "updated@example.org"})
	row, err := q.GetByID(ctx, first.ID)
	require.NoError(t, err)
	require.Equal(t, "updated@example.org", row.Email)
	require.True(t, row.UpdatedAt.Valid)
	other, err := q.GetByID(ctx, second.ID)
	require.NoError(t, err)
	require.Equal(t, second, other)
	for email, want := range map[string]bool{first.Email: false, row.Email: true} {
		found, err := q.Exists(ctx, email)
		require.NoError(t, err)
		require.Equal(t, want, found, email)
	}
	require.NoError(t, q.Delete(ctx, first.ID))
	require.Equal(t, 2, count("SELECT COUNT(*) FROM users"))
	_, err = q.GetByID(ctx, first.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	t.Log("migrate existing rows and switch to the regenerated client")
	exec(migration("002_soft_delete.sql"))
	next := soft.New(db)
	before, err := next.GetByID(ctx, second.ID)
	require.NoError(t, err)
	require.Equal(t, second.Email, before.Email)
	require.False(t, before.DeletedAt.Valid)
	require.NoError(t, next.Delete(ctx, second.ID))
	require.Equal(t, 2, count("SELECT COUNT(*) FROM users"))
	require.Equal(t, 1, count("SELECT COUNT(*) FROM users WHERE email='second@example.org' AND deleted_at IS NOT NULL"))
	_, err = next.GetByID(ctx, second.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)
	found, err := next.Exists(ctx, second.Email)
	require.NoError(t, err)
	require.False(t, found)
	total, err = next.Total(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	remaining, err := next.Find(ctx, soft.FindParams{Limit: 3})
	require.NoError(t, err)
	require.Len(t, remaining, 1)
	require.Equal(t, third.ID, remaining[0].ID)
	require.Equal(t, third.Email, remaining[0].Email)
	require.False(t, remaining[0].DeletedAt.Valid)
}

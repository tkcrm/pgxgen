package store

import (
	"database/sql"
	"os"
	"testing"

	_ "github.com/ncruces/go-sqlite3/driver"
	"github.com/stretchr/testify/require"
)

func TestNullableKey(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	ddl, err := os.ReadFile("../schema.sql")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, string(ddl))
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, "INSERT INTO users VALUES (NULL, 'first'), ('', 'second')")
	require.NoError(t, err)
	users, err := New(db).FindUsers(ctx)
	require.NoError(t, err)
	require.Len(t, users, 2)
	for _, user := range users {
		valid := user.Note == "second"
		if os.Getenv("MODEL_MODE") == "pointers" {
			var want *string
			if valid {
				want = new(string)
			}
			require.Equal(t, want, user.ID)
		} else {
			require.Equal(t, sql.NullString{Valid: valid}, user.ID)
		}
	}
}

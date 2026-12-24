package store

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

type balanceDB struct {
	DBTX
	query string
	args  []any
}

func (db *balanceDB) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	db.query, db.args = query, args
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func TestUpdateArguments(t *testing.T) {
	db := &balanceDB{}
	err := New(db).UpdateUser(t.Context(), UpdateUserParams{Balance: 7, ID: 42})
	require.NoError(t, err)
	require.Contains(t, strings.Join(strings.Fields(db.query), " "), "SET balance=balance + $1 WHERE id=$2")
	require.Equal(t, []any{int64(7), int64(42)}, db.args)
}

func TestUpdateOnPostgreSQL(t *testing.T) {
	dsn := os.Getenv("PGXGEN_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set PGXGEN_TEST_POSTGRES_DSN to run against PostgreSQL")
	}
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, dsn)
	require.NoError(t, err)
	defer conn.Close(ctx)

	tx, err := conn.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, "SET LOCAL search_path TO pg_temp")
	require.NoError(t, err)

	_, err = tx.Exec(ctx, "CREATE TEMP TABLE users (id bigint PRIMARY KEY, balance bigint NOT NULL)")
	require.NoError(t, err)
	_, err = tx.Exec(ctx, "INSERT INTO pg_temp.users VALUES (7, 50), (42, 100)")
	require.NoError(t, err)
	require.NoError(t, New(tx).UpdateUser(ctx, UpdateUserParams{Balance: 7, ID: 42}))

	var target, other int64
	err = tx.QueryRow(ctx, "SELECT a.balance, b.balance FROM pg_temp.users a, pg_temp.users b WHERE a.id=42 AND b.id=7").Scan(&target, &other)
	require.NoError(t, err)
	require.Equal(t, int64(107), target)
	require.Equal(t, int64(50), other)
}

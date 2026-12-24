// Package integration opens one session per generated client test. A temporary
// table belongs to that session and disappears on disconnect, including failures.
package integration

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	_ "github.com/ncruces/go-sqlite3/driver"
	"github.com/stretchr/testify/require"
)

func OpenPostgres(t *testing.T) *pgx.Conn {
	t.Helper()
	dsn := os.Getenv("PGXGEN_TEST_POSTGRES_DSN")
	require.NotEmpty(t, dsn)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.NoError(t, conn.Close(ctx))
	})
	_, err = conn.Exec(ctx, "SET search_path TO pg_temp")
	require.NoError(t, err)
	return conn
}

func OpenSQL(t *testing.T) *sql.Conn {
	t.Helper()
	driver, dsn := "sqlite3", "file::memory:?_timefmt=sqlite"
	if os.Getenv("PGXGEN_TEST_ENGINE") == "mysql" {
		raw := os.Getenv("PGXGEN_TEST_MYSQL_DSN")
		require.NotEmpty(t, raw)
		cfg, err := mysql.ParseDSN(raw)
		require.NoError(t, err)
		cfg.ParseTime = true
		cfg.Timeout = 10 * time.Second
		driver, dsn = "mysql", cfg.FormatDSN()
	}
	db, err := sql.Open(driver, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	return conn
}

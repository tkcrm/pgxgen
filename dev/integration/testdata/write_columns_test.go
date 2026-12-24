package integration

import (
	"os"
	"strings"
	"testing"

	"example.org/pgxgen/integration/writes/store"
	"github.com/stretchr/testify/require"
)

func TestInferredWrites(t *testing.T) {
	ctx := t.Context()
	db, exec, count := open(t)
	ddl, err := os.ReadFile("../writes/writes.sql")
	require.NoError(t, err)
	for statement := range strings.SplitSeq(string(ddl), ";") {
		statement = strings.TrimSpace(statement)
		if statement == "" {
			continue
		}
		require.True(t, strings.HasPrefix(statement, "CREATE TABLE "))
		exec(strings.Replace(statement, "CREATE TABLE", "CREATE TEMPORARY TABLE", 1))
	}

	q := store.New(db)
	require.NoError(t, q.CreateBill(ctx, 7))
	require.Equal(t, 1, count("SELECT COUNT(*) FROM bills WHERE id = 1 AND cost = 7 AND gross = 14 AND fee = 1"))
	require.NoError(t, q.UpdateBill(ctx, store.UpdateBillParams{Cost: 9, Fee: 3, ID: 1}))
	require.Equal(t, 1, count("SELECT COUNT(*) FROM bills WHERE id = 1 AND cost = 9 AND gross = 18 AND fee = 3"))
	require.NoError(t, q.CreateTicket(ctx))
	require.Equal(t, 1, count("SELECT COUNT(*) FROM tickets WHERE id = 1"))
}

package integration

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	"example.org/pgxgen/integration/roles/hard"
	"example.org/pgxgen/integration/roles/soft"
	"github.com/stretchr/testify/require"
)

func TestCompositeKeys(t *testing.T) {
	ctx := t.Context()
	db, exec, count := open(t)
	ddl, err := os.ReadFile("../roles/roles.sql")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(string(ddl), "CREATE TABLE user_roles ("))
	exec(strings.Replace(string(ddl), "CREATE TABLE", "CREATE TEMPORARY TABLE", 1))
	exec("INSERT INTO user_roles (user_id, role_id, tenant_id, label) VALUES (7, 1, 3, 'b'), (7, 2, 3, 'a'), (8, 2, 3, 'b')")
	q := hard.New(db)
	key := hard.GetParams{UserID: 7, RoleID: 2, TenantID: 3}
	row, err := q.Get(ctx, key)
	require.NoError(t, err)
	require.Equal(t, "a", row.Label)
	update := hard.UpdateParams{Label: "selected", UserID: 7, RoleID: 2, TenantID: 4}
	require.NoError(t, q.Update(ctx, update))
	require.Equal(t, 0, count("SELECT COUNT(*) FROM user_roles WHERE label='selected'"))
	update.TenantID = 3
	require.NoError(t, q.Update(ctx, update))
	row, err = q.Get(ctx, key)
	require.NoError(t, err)
	require.Equal(t, "selected", row.Label)
	require.Equal(t, 2, count("SELECT COUNT(*) FROM user_roles WHERE label='b'"))

	require.NoError(t, q.Delete(ctx, hard.DeleteParams{UserID: 7, RoleID: 2, TenantID: 4}))
	require.Equal(t, 3, count("SELECT COUNT(*) FROM user_roles"))

	next := soft.New(db)
	require.NoError(t, next.Delete(ctx, soft.DeleteParams{UserID: 7, RoleID: 2}))
	_, err = next.Get(ctx, soft.GetParams{UserID: 7, RoleID: 2})
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.Equal(t, 1, count("SELECT COUNT(*) FROM user_roles WHERE deleted_at IS NOT NULL"))
	_, err = next.Get(ctx, soft.GetParams{UserID: 7, RoleID: 1})
	require.NoError(t, err)

	require.NoError(t, q.Delete(ctx, hard.DeleteParams{UserID: 7, RoleID: 2, TenantID: 3}))
	_, err = q.Get(ctx, key)
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.Equal(t, 2, count("SELECT COUNT(*) FROM user_roles"))
	require.Equal(t, 1, count("SELECT COUNT(*) FROM user_roles WHERE user_id=8 AND role_id=2"))
}

package sqlparser

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMySQLPrimaryColumns(t *testing.T) {
	for _, tc := range []struct {
		name, sql              string
		columns, key           []string
		unsigned, stillNotNull []string
	}{
		{
			name: "inline", sql: "CREATE TABLE users(id BIGINT PRIMARY KEY, name TEXT);",
			columns: []string{"id", "name"}, key: []string{"id"},
		},
		{
			name: "table", sql: "CREATE TABLE users(id BIGINT, name TEXT, PRIMARY KEY(id));",
			columns: []string{"id", "name"}, key: []string{"id"},
		},
		{
			name:    "composite",
			sql:     "CREATE TABLE users(`UserID` BIGINT UNSIGNED, name VARCHAR(20) UNIQUE, tenant INT, PRIMARY KEY(tenant,`userid`));",
			columns: []string{"userid", "name", "tenant"}, key: []string{"tenant", "userid"}, unsigned: []string{"userid"},
		},
		{
			name: "alter", sql: `
CREATE TABLE users(id BIGINT UNSIGNED, name TEXT);
ALTER TABLE users ADD COLUMN tenant INT, ADD PRIMARY KEY(tenant,id);
ALTER TABLE users RENAME COLUMN tenant TO tenant_id;
ALTER TABLE users CHANGE COLUMN id user_id BIGINT UNSIGNED;
ALTER TABLE users MODIFY COLUMN tenant_id BIGINT UNSIGNED;`,
			columns: []string{"user_id", "name", "tenant_id"}, key: []string{"tenant_id", "user_id"}, unsigned: []string{"user_id", "tenant_id"},
		},
		{
			name: "drop primary keeps not null", sql: `
CREATE TABLE users(id BIGINT, name VARCHAR(20), PRIMARY KEY(id));
ALTER TABLE users DROP PRIMARY KEY, ADD PRIMARY KEY(name);`,
			columns: []string{"id", "name"}, key: []string{"name"}, stillNotNull: []string{"id"},
		},
		{
			name:    "drop index primary",
			sql:     "CREATE TABLE users(id BIGINT, name VARCHAR(20), PRIMARY KEY(id)); DROP INDEX `PRIMARY` ON users;",
			columns: []string{"id", "name"}, stillNotNull: []string{"id"},
		},
		{
			name: "explicit nullable after drop", sql: `
CREATE TABLE users(id BIGINT, name VARCHAR(20), PRIMARY KEY(id));
ALTER TABLE users DROP PRIMARY KEY, MODIFY id BIGINT NULL;`,
			columns: []string{"id", "name"},
		},
		{
			name: "drop member", sql: `
CREATE TABLE users(id BIGINT UNSIGNED, tenant INT, note INT, PRIMARY KEY(tenant,id));
ALTER TABLE users DROP COLUMN tenant;`,
			columns: []string{"id", "note"}, key: []string{"id"}, unsigned: []string{"id"},
		},
		{
			name: "unique only", sql: "CREATE TABLE users(id BIGINT UNSIGNED, name VARCHAR(20), UNIQUE KEY uq_users(id,name));",
			columns: []string{"id", "name"}, unsigned: []string{"id"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cat, err := newMysqlParser().ParseSchema([]string{writeTemp(t, tc.sql)})
			require.NoError(t, err)
			table := cat.FindTable("users")
			require.NotNil(t, table)
			if tc.key == nil {
				require.Nil(t, table.PrimaryKey)
			} else {
				require.NotNil(t, table.PrimaryKey)
				require.Equal(t, tc.key, table.PrimaryKey.Columns)
			}
			require.Len(t, table.Columns, len(tc.columns))
			for i, col := range table.Columns {
				require.Equal(t, tc.columns[i], col.Name)
				primary := slices.Contains(tc.key, col.Name)
				require.Equal(t, primary, col.IsPrimary, "%s.IsPrimary", col.Name)
				require.Equal(t, primary || slices.Contains(tc.stillNotNull, col.Name), col.NotNull, "%s.NotNull", col.Name)
				require.Equal(t, slices.Contains(tc.unsigned, col.Name), col.IsUnsigned, "%s.IsUnsigned", col.Name)
			}
		})
	}
}

package sqlparser

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMySQLRenameColumn(t *testing.T) {
	initial := writeTemp(t, `
CREATE TABLE accounts(
	id BIGINT UNSIGNED NOT NULL PRIMARY KEY,
	status VARCHAR(40) NULL DEFAULT 'active' COMMENT 'external status',
	points INT UNSIGNED NULL,
	UNIQUE KEY by_account(status, id),
	KEY by_status(status)
);
CREATE INDEX by_points ON accounts(points, status);
CREATE TABLE posts(
	author BIGINT UNSIGNED NOT NULL,
	status VARCHAR(40),
	CONSTRAINT posts_accounts FOREIGN KEY (author) REFERENCES accounts(id) ON DELETE CASCADE
);`)
	rename := writeTemp(t, "ALTER TABLE `accounts` RENAME COLUMN `Status` TO `State`;"+
		"ALTER TABLE accounts RENAME COLUMN id TO account_id;"+
		"ALTER TABLE accounts RENAME COLUMN points TO score;"+
		"ALTER TABLE posts RENAME COLUMN author TO account_id;")
	before, err := newMysqlParser().ParseSchema([]string{initial})
	require.NoError(t, err)
	expected := *before.FindTable("accounts").Columns[1]
	expected.Name = "state"
	expected.OriginalName = "State"
	cat, err := newMysqlParser().ParseSchema([]string{initial, rename})
	require.NoError(t, err)
	table := cat.FindTable("accounts")
	require.Len(t, table.Columns, 3)
	require.Equal(t, "state", table.Columns[1].Name)
	status := table.Columns[1]
	require.False(t, status.NotNull)
	require.Equal(t, "varchar", status.Type)
	require.Equal(t, 40, *status.Length)
	require.Equal(t, "external status", status.Comment)
	require.Contains(t, status.Default, "'active'")
	require.Equal(t, expected, *status)
	require.True(t, table.Columns[0].IsUnsigned)
	require.True(t, table.Columns[0].NotNull)
	require.Equal(t, "score", table.Columns[2].Name)
	require.True(t, table.Columns[2].IsUnsigned)
	require.False(t, table.Columns[2].NotNull)
	require.NotNil(t, table.PrimaryKey)
	require.Equal(t, []string{"account_id"}, table.PrimaryKey.Columns)
	require.Len(t, table.Uniques, 1)
	require.Equal(t, []string{"state", "account_id"}, table.Uniques[0].Columns)
	require.Len(t, table.Indexes, 2)
	require.Equal(t, []string{"state"}, table.Indexes[0].Columns)
	require.Equal(t, []string{"score", "state"}, table.Indexes[1].Columns)
	posts := cat.FindTable("posts")
	require.Equal(t, "status", posts.Columns[1].Name)
	require.Len(t, posts.ForeignKeys, 1)
	require.Equal(t, []string{"account_id"}, posts.ForeignKeys[0].Columns)
	require.Equal(t, []string{"account_id"}, posts.ForeignKeys[0].RefColumns)
	require.Equal(t, "CASCADE", posts.ForeignKeys[0].OnDelete)
}

func TestMySQLRenameChangeModify(t *testing.T) {
	sql := "CREATE TABLE db.users (id INT PRIMARY KEY, `old name` VARCHAR(12));" +
		"ALTER TABLE db.users ADD KEY by_name (`old name`);" +
		"ALTER TABLE db.users RENAME COLUMN `old name` TO `new``name`;" +
		"ALTER TABLE db.users CHANGE COLUMN `new``name` title VARCHAR(28) NOT NULL;" +
		"ALTER TABLE db.users MODIFY COLUMN title VARCHAR(36) NULL;"
	cat, err := newMysqlParser().ParseSchema([]string{writeTemp(t, sql)})
	require.NoError(t, err)
	table := cat.FindTable("db.users")
	require.Equal(t, "title", table.Columns[1].Name)
	require.Equal(t, 36, *table.Columns[1].Length)
	require.False(t, table.Columns[1].NotNull)
	require.Len(t, table.Indexes, 1)
	require.Equal(t, []string{"title"}, table.Indexes[0].Columns)
}

func TestMySQLRenameErrors(t *testing.T) {
	for _, tc := range []struct{ stmt, want string }{
		{"ALTER TABLE other RENAME COLUMN id TO n;", "table \"other\" not found"},
		{"ALTER TABLE users RENAME COLUMN gone TO n;", "column \"gone\" not found"},
		{"ALTER TABLE users RENAME COLUMN id TO name;", "already has column \"name\""},
		{"ALTER TABLE users RENAME COLUMN name TO NAME;", "case-only"},
		{"ALTER TABLE users RENAME COLUMN id TO n, RENAME COLUMN name TO title;", "separate ALTER TABLE"},
		{"ALTER TABLE users ADD COLUMN x INT, RENAME COLUMN id TO n;", "separate ALTER TABLE"},
	} {
		t.Run(tc.stmt, func(t *testing.T) {
			path := writeTemp(t, "CREATE TABLE users(id INT, name VARCHAR(10));"+tc.stmt)
			_, err := newMysqlParser().ParseSchema([]string{path})
			require.ErrorContains(t, err, tc.want)
			require.ErrorContains(t, err, path)
		})
	}
}

func TestMySQLRenameConstraintLifecycle(t *testing.T) {
	sql := writeTemp(t, `
CREATE TABLE ledger.accounts (user_id BIGINT, code INT, PRIMARY KEY (user_id, code), KEY by_user(user_id));
CREATE TABLE backup.accounts (user_id BIGINT, code INT, PRIMARY KEY (user_id, code));
CREATE TABLE backup.links (
    id BIGINT, code INT, UNIQUE KEY obsolete(id),
    CONSTRAINT local_accounts FOREIGN KEY (id,code) REFERENCES accounts(user_id,code)
);
ALTER TABLE backup.links ADD CONSTRAINT external_accounts FOREIGN KEY (id,code) REFERENCES ledger.accounts(user_id,code);
ALTER TABLE backup.links RENAME INDEX obsolete TO remove_me;
ALTER TABLE backup.links DROP INDEX remove_me;
ALTER TABLE ledger.accounts RENAME TO ledger.members;
ALTER TABLE ledger.members RENAME COLUMN user_id TO owner_id, ALGORITHM=INPLACE;
DROP INDEX by_user ON ledger.members;
ALTER TABLE backup.links RENAME COLUMN id TO owner;
`)
	cat, err := newMysqlParser().ParseSchema([]string{sql})
	require.NoError(t, err)
	members := cat.FindTable("ledger.members")
	require.NotNil(t, members)
	require.Equal(t, []string{"owner_id", "code"}, members.PrimaryKey.Columns)
	require.Empty(t, members.Indexes)
	links := cat.FindTable("backup.links")
	require.Empty(t, links.Uniques)
	require.Len(t, links.ForeignKeys, 2)
	require.Equal(t, []string{"user_id", "code"}, links.ForeignKeys[0].RefColumns)
	require.Equal(t, "members", links.ForeignKeys[1].RefTable)
	require.Equal(t, []string{"owner_id", "code"}, links.ForeignKeys[1].RefColumns)
	require.Equal(t, []string{"owner", "code"}, links.ForeignKeys[1].Columns)
}

func TestMySQLRenameReusedColumn(t *testing.T) {
	sql := writeTemp(t, `
CREATE TABLE users (id INT, state INT, title VARCHAR(60), PRIMARY KEY (id, state), KEY by_state(state), UNIQUE KEY by_title(state, title));
ALTER TABLE users DROP COLUMN state;
ALTER TABLE users ADD COLUMN state VARCHAR(10);
RENAME TABLE users TO members;
ALTER TABLE members RENAME COLUMN state TO AccountState;
ALTER TABLE members ALTER COLUMN AccountState SET DEFAULT 'active';
`)
	cat, err := newMysqlParser().ParseSchema([]string{sql})
	require.NoError(t, err)
	members := cat.FindTable("members")
	require.NotNil(t, members)
	require.Equal(t, []string{"id"}, members.PrimaryKey.Columns)
	require.Empty(t, members.Indexes)
	require.Equal(t, []string{"title"}, members.Uniques[0].Columns)
	require.Equal(t, "AccountState", members.Columns[2].OriginalName)
	require.Contains(t, members.Columns[2].Default, "'active'")
}

func TestMySQLRenameChangedKeys(t *testing.T) {
	sql := writeTemp(t, `
CREATE TABLE t(a INT, v INT);
ALTER TABLE t CHANGE COLUMN a b INT NOT NULL PRIMARY KEY;
ALTER TABLE t RENAME COLUMN b TO c;
ALTER TABLE t MODIFY COLUMN v INT UNIQUE;
ALTER TABLE t RENAME COLUMN v TO val;
`)
	cat, err := newMysqlParser().ParseSchema([]string{sql})
	require.NoError(t, err)
	table := cat.FindTable("t")
	require.NotNil(t, table.PrimaryKey)
	require.Equal(t, []string{"c"}, table.PrimaryKey.Columns)
	require.True(t, table.Columns[0].IsPrimary)
	require.Len(t, table.Uniques, 1)
	require.Equal(t, []string{"val"}, table.Uniques[0].Columns)
}

func TestMySQLRenameImplicitKeyNames(t *testing.T) {
	sql := writeTemp(t, `
CREATE TABLE tasks(status INT, id INT, KEY(status), UNIQUE(status,id), UNIQUE(id));
ALTER TABLE tasks DROP INDEX status;
ALTER TABLE tasks RENAME COLUMN status TO state;
ALTER TABLE tasks DROP INDEX id;
`)
	cat, err := newMysqlParser().ParseSchema([]string{sql})
	require.NoError(t, err)
	table := cat.FindTable("tasks")
	require.Empty(t, table.Indexes)
	require.Len(t, table.Uniques, 1)
	require.Equal(t, "status_2", table.Uniques[0].Name)
	require.Equal(t, []string{"state", "id"}, table.Uniques[0].Columns)
}

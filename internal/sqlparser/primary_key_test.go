package sqlparser

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

func keyCatalog(t *testing.T, dialect, ddl string) *catalog.Catalog {
	t.Helper()
	parser, err := NewParser(dialect)
	require.NoError(t, err)
	cat, err := parser.ParseSchema([]string{writeTemp(t, ddl)})
	require.NoError(t, err)
	return cat
}

func TestPostgresDroppedPrimaryKey(t *testing.T) {
	for _, tc := range []struct{ name, ddl string }{
		{"unnamed", "CREATE TABLE users (id int PRIMARY KEY); ALTER TABLE users DROP CONSTRAINT users_pkey;"},
		{"renamed table", "CREATE TABLE people(id int, PRIMARY KEY(id)); ALTER TABLE people RENAME TO users; ALTER TABLE users DROP CONSTRAINT people_pkey;"},
		{"renamed constraint", "CREATE TABLE users (id int CONSTRAINT aa PRIMARY KEY); ALTER TABLE users RENAME CONSTRAINT aa TO bb; ALTER TABLE users DROP CONSTRAINT bb;"},
		{"renamed index", "CREATE TABLE users(id int PRIMARY KEY); ALTER INDEX users_pkey RENAME TO bb; ALTER TABLE users DROP CONSTRAINT bb;"},
		{"added inline", "CREATE TABLE users(note text); ALTER TABLE users ADD COLUMN id int PRIMARY KEY; ALTER TABLE users DROP CONSTRAINT users_pkey;"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			table := keyCatalog(t, "postgresql", tc.ddl).FindTable("users")
			require.Nil(t, table.PrimaryKey)
			for _, col := range table.Columns {
				require.False(t, col.IsPrimary)
			}
		})
	}
}

func TestPostgresPrimaryKeyUsingIndex(t *testing.T) {
	cat := keyCatalog(t, "postgresql", `
CREATE SCHEMA shop;
CREATE TABLE shop.members(id int, tenant int);
CREATE UNIQUE INDEX by_tenant ON shop.members(tenant,id);
ALTER TABLE shop.members ADD CONSTRAINT pk PRIMARY KEY USING INDEX by_tenant;
ALTER TABLE shop.members RENAME COLUMN id TO user_id;`)
	table := cat.FindTable("shop.members")
	require.NotNil(t, table.PrimaryKey)
	require.Equal(t, []string{"tenant", "user_id"}, table.PrimaryKey.Columns)
	require.Equal(t, "pk", table.PrimaryKey.Name)
	require.Empty(t, table.Indexes)
	for _, col := range table.Columns {
		require.True(t, col.IsPrimary)
		require.True(t, col.NotNull)
	}
}

func TestSQLitePrimaryKeySpelling(t *testing.T) {
	cat := keyCatalog(t, "sqlite", `CREATE TABLE members("RoleID" int, tenant int, PRIMARY KEY("TENANT",roleid));`)
	require.Equal(t, []string{"tenant", "RoleID"}, cat.FindTable("members").PrimaryKey.Columns)
}

func TestCatalogPrimaryKeyColumns(t *testing.T) {
	for _, tc := range []struct {
		dialect, ddl, name string
		want               []string
	}{
		{"postgresql", "CREATE TABLE users_log(id int PRIMARY KEY); CREATE TABLE users(id int PRIMARY KEY); ALTER INDEX users_pkey RENAME TO pk;", "users_log", []string{"id"}},
		{"postgresql", "CREATE TABLE members(id int, role int); CREATE UNIQUE INDEX first_name ON members(role,id); ALTER INDEX first_name RENAME TO idx; ALTER TABLE members ADD PRIMARY KEY USING INDEX idx;", "members", []string{"role", "id"}},
		{"postgresql", "CREATE TABLE members(id int PRIMARY KEY);", "members", []string{"id"}},
		{"postgresql", "CREATE SCHEMA shop; CREATE TABLE shop.members(id int PRIMARY KEY, role int); ALTER TABLE shop.members DROP CONSTRAINT members_pkey, ADD PRIMARY KEY(role,id); ALTER TABLE shop.members RENAME id TO uid;", "shop.members", []string{"role", "uid"}},
		{"mysql", "CREATE TABLE users(id int PRIMARY KEY, code int); ALTER TABLE users DROP CONSTRAINT `PRIMARY`, ADD PRIMARY KEY(code);", "users", []string{"code"}},
		{"mysql", "CREATE TABLE shop.members(id int, role int, PRIMARY KEY(role,id)); ALTER TABLE shop.members CHANGE id UserID int;", "shop.members", []string{"role", "UserID"}},
		{"sqlite", `CREATE TABLE members("RoleID" int, tenant int, PRIMARY KEY("TENANT",roleid)); ALTER TABLE members RENAME COLUMN tenant TO account;`, "main.members", []string{"account", "RoleID"}},
	} {
		t.Run(tc.dialect+"_"+tc.name, func(t *testing.T) {
			cat := keyCatalog(t, tc.dialect, tc.ddl)
			got, err := cat.PrimaryKeyColumns(tc.name)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
			got[0] = "changed"
			again, err := cat.FindTable(tc.name).PrimaryKeyColumns()
			require.NoError(t, err)
			require.Equal(t, tc.want, again)
		})
	}
}

func TestCatalogRejectsUnreliableKeys(t *testing.T) {
	for _, tc := range []struct{ dialect, ddl, want string }{
		{"postgresql", "CREATE TABLE users(id int PRIMARY KEY); CREATE FOREIGN TABLE legacy() INHERITS (users) SERVER server1;", "INHERIT"},
		{"postgresql", "CREATE SCHEMA archive; CREATE TABLE users(id int PRIMARY KEY); CREATE TABLE legacy() INHERITS (users); ALTER TABLE legacy SET SCHEMA archive; CREATE TABLE legacy(id int); DROP TABLE legacy;", "INHERIT"},
		{"postgresql", "CREATE TABLE users(id int PRIMARY KEY); CREATE TABLE legacy AS SELECT * FROM users; ALTER TABLE legacy ALTER COLUMN id SET NOT NULL; ALTER TABLE legacy INHERIT users;", "INHERIT"},
		{"postgresql", "CREATE TABLE users_pkey(id int); CREATE TABLE users(id int PRIMARY KEY); ALTER TABLE users DROP CONSTRAINT users_pkey1;", "implicit"},
		{"postgresql", "CREATE TABLE users(id int); CREATE UNIQUE INDEX partial ON users(id) WHERE id>1; ALTER TABLE users ADD PRIMARY KEY USING INDEX partial;", "partial"},
		{"postgresql", "CREATE TABLE users(id int UNIQUE);", "no declared"},
		{"postgresql", "CREATE TABLE users(id int PRIMARY KEY); ALTER TABLE users DROP CONSTRAINT users_pkey;", "no declared"},
		{"postgresql", "CREATE TABLE users(id int PRIMARY KEY, other int PRIMARY KEY);", "multiple"},
		{"postgresql", "CREATE TABLE users(id int); ALTER TABLE users ADD PRIMARY KEY USING INDEX missing;", "missing"},
		{"postgresql", "CREATE TABLE users(id int, PRIMARY KEY(id,id));", "duplicate"},
		{"postgresql", "CREATE TABLE users(id int, PRIMARY KEY(missing));", "missing"},
		{"postgresql", "CREATE SCHEMA shop; CREATE TABLE users(id int PRIMARY KEY); CREATE TABLE shop.users(code text PRIMARY KEY);", "schema-qualified"},
		{"mysql", "CREATE TABLE users(id int UNIQUE);", "no declared"},
		{"mysql", "CREATE TABLE users(id int PRIMARY KEY, other int PRIMARY KEY);", "multiple"},
		{"mysql", "CREATE TABLE users(id int PRIMARY KEY); ALTER TABLE users DROP PRIMARY KEY;", "no declared"},
		{"sqlite", "CREATE TABLE users(id TEXT COLLATE NOCASE, PRIMARY KEY(id COLLATE BINARY));", "COLLATE"},
		{"sqlite", "CREATE TABLE users(id TEXT COLLATE NOCASE, PRIMARY KEY((id COLLATE BINARY)));", "COLLATE"},
		{"sqlite", "CREATE TABLE users(id integer);", "no declared"},
		{"sqlite", "CREATE TABLE users(id int PRIMARY KEY, other int PRIMARY KEY);", "multiple"},
		{"sqlite", "CREATE TABLE users(id int PRIMARY KEY, other int, PRIMARY KEY(other));", "multiple"},
		{"sqlite", "CREATE TABLE users(id int PRIMARY KEY, other int); ALTER TABLE users DROP COLUMN id; ALTER TABLE users ADD COLUMN id int;", "unresolved"},
	} {
		t.Run(tc.dialect+"_"+tc.want, func(t *testing.T) {
			cat := keyCatalog(t, tc.dialect, tc.ddl)
			keys, err := cat.PrimaryKeyColumns("users")
			require.Nil(t, keys)
			if tc.want == "no declared" {
				require.ErrorIs(t, err, catalog.ErrNoPrimaryKey)
			} else {
				require.NotErrorIs(t, err, catalog.ErrNoPrimaryKey)
			}
			require.ErrorContains(t, err, tc.want)
			require.ErrorContains(t, err, "users")
		})
	}
}

func TestPostgresKeyScope(t *testing.T) {
	const parent = "CREATE SCHEMA shop; CREATE TABLE shop.users(id int PRIMARY KEY); "
	for _, ddl := range []string{
		"CREATE SCHEMA shop_archive; CREATE TABLE users(id int PRIMARY KEY); ALTER TABLE users SET SCHEMA shop_archive;",
		"CREATE SCHEMA archive; DROP SCHEMA archive CASCADE;",
		"CREATE TABLE legacy(id int); CREATE TABLE IF NOT EXISTS legacy() INHERITS (shop.users);",
		"CREATE TABLE legacy() INHERITS (shop.users); ALTER TABLE legacy NO INHERIT shop.users;",
		"CREATE TABLE legacy() INHERITS (shop.users); DROP TABLE legacy;",
	} {
		cat := keyCatalog(t, "postgresql", parent+ddl)
		key, err := cat.PrimaryKeyColumns("shop.users")
		require.NoError(t, err)
		require.Equal(t, []string{"id"}, key)
	}
	sales := keyCatalog(t, "postgresql", "CREATE TABLE sales(id int PRIMARY KEY) PARTITION BY LIST(id); CREATE TABLE p PARTITION OF sales DEFAULT;")
	key, err := sales.PrimaryKeyColumns("sales")
	require.NoError(t, err)
	require.Equal(t, []string{"id"}, key)
	cat := keyCatalog(t, "postgresql", parent+"CREATE TABLE legacy() INHERITS (shop.users); ALTER TABLE shop.users RENAME TO people; ALTER TABLE shop.people DROP CONSTRAINT users_pkey, ADD PRIMARY KEY(id);")
	_, err = cat.PrimaryKeyColumns("shop.people")
	require.ErrorContains(t, err, "INHERIT")
}

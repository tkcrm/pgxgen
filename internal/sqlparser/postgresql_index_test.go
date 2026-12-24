package sqlparser

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPostgresIndexSchema(t *testing.T) {
	cat := keyCatalog(t, "postgresql", `
CREATE SCHEMA shop;
CREATE TABLE users(id int);
CREATE UNIQUE INDEX user_key ON users(id);
CREATE TABLE shop.users(tenant int, id int);
CREATE TABLE shop.orders(id int);
CREATE UNIQUE INDEX IF NOT EXISTS user_key ON shop.users(id);
CREATE UNIQUE INDEX IF NOT EXISTS user_key ON shop.users(id);
DROP INDEX shop.user_key;
CREATE UNIQUE INDEX user_key ON shop.users(tenant, id);
CREATE UNIQUE INDEX IF NOT EXISTS user_key ON shop.users(id);
CREATE UNIQUE INDEX IF NOT EXISTS user_key ON shop.orders(id);
ALTER TABLE shop.users ADD PRIMARY KEY USING INDEX user_key;
ALTER TABLE users ADD PRIMARY KEY USING INDEX user_key;`)
	keys, err := cat.PrimaryKeyColumns("shop.users")
	require.NoError(t, err)
	require.Equal(t, []string{"tenant", "id"}, keys)
	keys, err = cat.PrimaryKeyColumns("public.users")
	require.NoError(t, err)
	require.Equal(t, []string{"id"}, keys)
	for _, table := range []string{"shop.users", "shop.orders", "public.users"} {
		require.Empty(t, cat.FindTable(table).Indexes, table)
	}
}

func TestPostgresIndexAmbiguity(t *testing.T) {
	for _, ddl := range []string{
		"CREATE UNIQUE INDEX user_key ON users(tenant,id);",
		"CREATE INDEX user_key ON orders(id);",
		"CREATE UNIQUE INDEX other ON orders(id); ALTER INDEX other RENAME TO user_key;",
	} {
		t.Run(ddl, func(t *testing.T) {
			cat := keyCatalog(t, "postgresql", `
CREATE TABLE users(tenant int, id int);
CREATE TABLE orders(id int);
CREATE UNIQUE INDEX user_key ON users(id);
`+ddl+`
ALTER TABLE users ADD PRIMARY KEY USING INDEX user_key;`)
			keys, err := cat.PrimaryKeyColumns("users")
			require.ErrorContains(t, err, "ambiguous")
			require.ErrorContains(t, err, "user_key")
			require.Nil(t, keys)
		})
	}
}

func TestPostgresIndexReuse(t *testing.T) {
	for _, tc := range []struct{ name, ddl string }{
		{"matching conditional create", "CREATE UNIQUE INDEX IF NOT EXISTS user_key ON users(tenant,id);"},
		{"primary index", `
ALTER TABLE orders ADD CONSTRAINT user_key PRIMARY KEY(id);
CREATE UNIQUE INDEX IF NOT EXISTS user_key ON users(id);
ALTER TABLE orders DROP CONSTRAINT user_key;`},
		{"unique index", `
ALTER TABLE orders ADD CONSTRAINT user_key UNIQUE(id);
CREATE UNIQUE INDEX IF NOT EXISTS user_key ON users(id);
ALTER TABLE orders RENAME CONSTRAINT user_key TO order_key;`},
		{"rename unique index", `
ALTER TABLE orders ADD CONSTRAINT user_key UNIQUE(id);
CREATE UNIQUE INDEX IF NOT EXISTS user_key ON users(id);
ALTER INDEX user_key RENAME TO order_key;`},
		{"view name", `
CREATE VIEW user_key AS SELECT id FROM orders;
CREATE UNIQUE INDEX IF NOT EXISTS user_key ON users(id);
DROP VIEW user_key;`},
		{"dropped included column", `
ALTER TABLE users ADD COLUMN label text;
CREATE UNIQUE INDEX user_key ON users(id) INCLUDE (label);
ALTER TABLE users RENAME COLUMN label TO title;
ALTER TABLE users DROP COLUMN title;`},
		{"unique adoption", `
CREATE UNIQUE INDEX user_key ON orders(id);
ALTER TABLE orders ADD CONSTRAINT order_key UNIQUE USING INDEX user_key;`},
		{"sequence", `
CREATE SEQUENCE user_key;
CREATE UNIQUE INDEX IF NOT EXISTS user_key ON users(id);
DROP SEQUENCE user_key;`},
		{"renamed sequence", `
CREATE SEQUENCE user_key;
CREATE UNIQUE INDEX IF NOT EXISTS user_key ON users(id);
ALTER SEQUENCE user_key RENAME TO old_seq;`},
		{"materialized view", `
CREATE MATERIALIZED VIEW user_key AS SELECT id FROM orders;
CREATE UNIQUE INDEX IF NOT EXISTS user_key ON users(id);
DROP MATERIALIZED VIEW user_key;`},
		{"table name", `
CREATE TABLE user_key(id int);
CREATE UNIQUE INDEX IF NOT EXISTS user_key ON users(id);
DROP TABLE user_key;`},
		{"drop ambiguous index", `
CREATE UNIQUE INDEX user_key ON users(id);
CREATE UNIQUE INDEX user_key ON users(tenant);
DROP INDEX user_key;`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cat := keyCatalog(t, "postgresql", `
CREATE TABLE users(tenant int, id int);
CREATE TABLE orders(id int);
`+tc.ddl+`
CREATE UNIQUE INDEX IF NOT EXISTS user_key ON users(tenant,id);
ALTER TABLE users ADD PRIMARY KEY USING INDEX user_key;`)
			keys, err := cat.PrimaryKeyColumns("users")
			require.NoError(t, err)
			require.Equal(t, []string{"tenant", "id"}, keys)
			require.Empty(t, cat.FindTable("users").Indexes)
		})
	}
}

func TestPostgresIndexImplicitUnique(t *testing.T) {
	for _, tc := range []struct{ name, ddl string }{
		{"inline", "CREATE TABLE users(tenant int, id int UNIQUE);"},
		{"renamed table and column", `
CREATE TABLE users(tenant int, id int, UNIQUE(id));
ALTER TABLE users RENAME TO orders;
ALTER TABLE orders RENAME COLUMN id TO code;
CREATE TABLE users(tenant int, id int);`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cat := keyCatalog(t, "postgresql", tc.ddl+`
CREATE UNIQUE INDEX IF NOT EXISTS users_id_key ON users(id);
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_id_key;
ALTER TABLE IF EXISTS orders DROP CONSTRAINT users_id_key;
CREATE UNIQUE INDEX IF NOT EXISTS users_id_key ON users(tenant, id);
ALTER TABLE users ADD PRIMARY KEY USING INDEX users_id_key;`)
			keys, err := cat.PrimaryKeyColumns("users")
			require.NoError(t, err)
			require.Equal(t, []string{"tenant", "id"}, keys)
		})
	}
}

func TestPostgresIndexAmbiguousImplicitName(t *testing.T) {
	for _, tc := range []struct{ name, ddl string }{
		{"unnamed index", `
CREATE UNIQUE INDEX ON users(tenant,id);
CREATE UNIQUE INDEX IF NOT EXISTS users_tenant_id_idx ON users(id);
ALTER TABLE users ADD PRIMARY KEY USING INDEX users_tenant_id_idx;`},
		{"unnamed index with included column", `
ALTER TABLE users ADD COLUMN label text;
CREATE UNIQUE INDEX ON users(tenant,id) INCLUDE (label);
CREATE UNIQUE INDEX IF NOT EXISTS users_tenant_id_label_idx ON users(id);
ALTER TABLE users ADD PRIMARY KEY USING INDEX users_tenant_id_label_idx;`},
		{"numbered unique", `
CREATE TABLE users_id_key(id int);
ALTER TABLE users ADD UNIQUE(id);
CREATE UNIQUE INDEX IF NOT EXISTS users_id_key1 ON users(id);
ALTER TABLE users DROP CONSTRAINT users_id_key1;
CREATE UNIQUE INDEX IF NOT EXISTS users_id_key1 ON users(tenant, id);
ALTER TABLE users ADD PRIMARY KEY USING INDEX users_id_key1;`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cat := keyCatalog(t, "postgresql", "CREATE TABLE users(tenant int, id int);"+tc.ddl)
			keys, err := cat.PrimaryKeyColumns("users")
			require.ErrorContains(t, err, "ambiguous")
			require.Nil(t, keys)
		})
	}
}

func TestPostgresIndexDropIncludedAfterAdoption(t *testing.T) {
	cat := keyCatalog(t, "postgresql", `
CREATE TABLE users(tenant int, id int, label text);
CREATE UNIQUE INDEX user_key ON users(id) INCLUDE (label);
ALTER TABLE users ADD PRIMARY KEY USING INDEX user_key;
ALTER TABLE users RENAME COLUMN label TO title;
ALTER TABLE users DROP COLUMN title;`)
	require.Nil(t, cat.FindTable("users").PrimaryKey)
}

func TestPostgresIndexConditionalConflict(t *testing.T) {
	for _, tc := range []struct{ name, ddl string }{
		{"serial column", `
ALTER TABLE users ADD COLUMN n serial;
CREATE UNIQUE INDEX IF NOT EXISTS users_n_seq ON users(id);
ALTER TABLE users DROP COLUMN n;`},
		{"serial owner", `
CREATE TABLE users_n(id serial);
ALTER SEQUENCE users_n_id_seq RENAME TO users_n_seq;
CREATE UNIQUE INDEX IF NOT EXISTS users_n_seq ON users(id);
DROP TABLE users_n;`},
		{"sequence moved", `
CREATE SCHEMA archive;
CREATE SEQUENCE users_n_seq;
CREATE UNIQUE INDEX IF NOT EXISTS users_n_seq ON users(id);
ALTER SEQUENCE users_n_seq SET SCHEMA archive;`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cat := keyCatalog(t, "postgresql", "CREATE TABLE users(tenant int, id int);"+tc.ddl+`
CREATE UNIQUE INDEX IF NOT EXISTS users_n_seq ON users(tenant,id);
ALTER TABLE users ADD PRIMARY KEY USING INDEX users_n_seq;`)
			keys, err := cat.PrimaryKeyColumns("users")
			require.ErrorContains(t, err, "ambiguous")
			require.Nil(t, keys)
		})
	}
}

func TestPostgresIndexForwardInclude(t *testing.T) {
	cat := keyCatalog(t, "postgresql", `
CREATE TABLE users(tenant int NOT NULL, id int NOT NULL, PRIMARY KEY(id) INCLUDE(label), label text);
ALTER TABLE users DROP COLUMN label;`)
	require.Nil(t, cat.FindTable("users").PrimaryKey)
}

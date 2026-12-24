package sqlparser

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/ddlgen"
)

const postgresRenameSchema = `
CREATE TABLE users (
    id integer PRIMARY KEY, email text UNIQUE CHECK (length(email) > 0),
    parent integer REFERENCES users (id), "Email" text DEFAULT 'email',
    CONSTRAINT different CHECK (users.email <> 'email' AND "Email" <> email)
);
COMMENT ON COLUMN users.email IS 'email and users.email stay here';
CREATE INDEX email_idx ON users (email);
CREATE UNIQUE INDEX email_lower ON users (lower(email), "Email") WHERE email <> 'email';
CREATE TABLE posts (user_id int REFERENCES users(id), email text);
ALTER TABLE posts ADD COLUMN author text REFERENCES users(email);
`

const postgresRenameChanges = `
ALTER TABLE users RENAME TO people;
ALTER TABLE people RENAME COLUMN email TO contact;
ALTER TABLE people RENAME contact TO "Contact Address";
ALTER TABLE people RENAME id TO person_id;
ALTER TABLE people RENAME parent TO manager_id;
ALTER TABLE posts RENAME author TO editor;
`

func TestPostgresRenamedColumnDDL(t *testing.T) {
	p := newPostgresParser()
	cat, err := p.ParseSchema([]string{writeTemp(t, postgresRenameSchema), writeTemp(t, postgresRenameChanges)})
	require.NoError(t, err)
	people := cat.FindTable("people")
	require.NotNil(t, people)
	require.Equal(t, []string{"Contact Address"}, people.Indexes[0].Columns)
	require.Equal(t, []string{"person_id"}, people.PrimaryKey.Columns)
	require.Len(t, people.Uniques, 1)
	require.Equal(t, []string{"Contact Address"}, people.Uniques[0].Columns)
	require.Len(t, people.Checks, 2)
	require.Equal(t, []string{"manager_id"}, people.ForeignKeys[0].Columns)
	require.Equal(t, []string{"person_id"}, people.ForeignKeys[0].RefColumns)
	require.Equal(t, "people", people.ForeignKeys[0].RefTable)
	posts := cat.FindTable("posts")
	require.Len(t, posts.ForeignKeys, 2)
	require.Equal(t, []string{"person_id"}, posts.ForeignKeys[0].RefColumns)
	require.Equal(t, []string{"editor"}, posts.ForeignKeys[1].Columns)
	require.Equal(t, []string{"Contact Address"}, posts.ForeignKeys[1].RefColumns)
	require.Equal(t, "email", posts.Columns[1].Name)

	gen, err := ddlgen.New("postgresql")
	require.NoError(t, err)
	ddl, err := gen.Generate(cat)
	require.NoError(t, err)
	for _, fragment := range []string{
		`"email_idx" ON "people" ("Contact Address")`,
		`lower("Contact Address")`, `length("Contact Address")`,
		`people."Contact Address"`, `"Email" <> "Contact Address"`,
		`WHERE "Contact Address" <> 'email'`, `DEFAULT 'email'`,
		`"people"."Contact Address" IS 'email and users.email stay here'`,
	} {
		require.Contains(t, ddl, fragment)
	}
	restored, err := p.ParseSchema([]string{writeTemp(t, ddl)})
	require.NoError(t, err)
	again, err := gen.Generate(restored)
	require.NoError(t, err)
	require.Equal(t, ddl, again)
	t.Run("postgres", func(t *testing.T) { replayPostgresRename(t, ddl) })
}

func TestPostgresRenamedCompositeColumns(t *testing.T) {
	const sql = `
CREATE TABLE users (tenant int, id int, email text, PRIMARY KEY(tenant,id), UNIQUE(tenant,email));
CREATE TABLE posts (tenant int, user_id int, FOREIGN KEY(tenant,user_id) REFERENCES users(tenant,id));
CREATE SCHEMA shop;
CREATE TABLE shop.users (tenant int, id int, PRIMARY KEY(tenant,id));
CREATE TABLE shop.posts (tenant int, user_id int,
  FOREIGN KEY(tenant,user_id) REFERENCES public.users(tenant,id),
  FOREIGN KEY(tenant,user_id) REFERENCES shop.users(tenant,id));
CREATE INDEX users_tenant_id ON users (tenant,id);
CREATE INDEX shop_tenant_id ON shop.users (tenant,id);
ALTER TABLE public.users RENAME tenant TO org;
ALTER TABLE public.users RENAME id TO uid;
ALTER TABLE posts RENAME tenant TO account;
`
	cat, err := newPostgresParser().ParseSchema([]string{writeTemp(t, sql)})
	require.NoError(t, err)
	users := cat.FindTable("public.users")
	pk := []string{"org", "uid"}
	require.Equal(t, pk, users.PrimaryKey.Columns)
	require.Equal(t, pk, users.Indexes[0].Columns)
	require.Equal(t, []string{"org", "email"}, users.Uniques[0].Columns)
	posts := cat.FindTable("public.posts")
	require.Equal(t, pk, posts.ForeignKeys[0].RefColumns)
	require.Equal(t, []string{"account", "user_id"}, posts.ForeignKeys[0].Columns)
	shop := cat.FindTable("shop.users")
	require.Equal(t, []string{"tenant", "id"}, shop.PrimaryKey.Columns)
	require.Equal(t, shop.PrimaryKey.Columns, shop.Indexes[0].Columns)
	other := cat.FindTable("shop.posts")
	require.Equal(t, pk, other.ForeignKeys[0].RefColumns)
	require.Equal(t, shop.PrimaryKey.Columns, other.ForeignKeys[1].RefColumns)
}

func replayPostgresRename(t *testing.T, ddl string) {
	t.Helper()
	dsn := os.Getenv("PGXGEN_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set PGXGEN_TEST_POSTGRES_DSN for a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	schema := fmt.Sprintf("pgxgen_rename_%d", time.Now().UnixNano())
	cmd := exec.CommandContext(ctx, "psql", "-X", "-w", "-q", "-v", "ON_ERROR_STOP=1", "-d", dsn)
	cmd.Stdin = strings.NewReader("BEGIN; CREATE SCHEMA " + schema + "; SET LOCAL search_path TO " + schema + ";\n" + ddl + `
INSERT INTO people(person_id, "Contact Address") VALUES (1, 'test');
INSERT INTO posts(user_id, editor) VALUES (1, 'test');
ROLLBACK;`)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", strings.ReplaceAll(string(out), dsn, "<dsn>"))
}

func TestPostgresRenameUnqualifiedReference(t *testing.T) {
	const sql = `
CREATE TABLE users(id int PRIMARY KEY);
CREATE SCHEMA shop;
CREATE TABLE shop.users(id int PRIMARY KEY);
CREATE TABLE shop.orders(owner_id int REFERENCES users(id));
ALTER TABLE users RENAME COLUMN id TO uid;`
	cat, err := newPostgresParser().ParseSchema([]string{writeTemp(t, sql)})
	require.NoError(t, err)
	require.Equal(t, []string{"uid"}, cat.FindTable("shop.orders").ForeignKeys[0].RefColumns)
}

func TestPostgresRenameFunctionAndLiteral(t *testing.T) {
	const sql = `
CREATE TABLE users(id int CONSTRAINT users_pk PRIMARY KEY, lower text);
CREATE INDEX ON users (lower(lower)) WHERE lower <> 'lower';
ALTER TABLE users RENAME COLUMN lower TO "first.name";`
	cat, err := newPostgresParser().ParseSchema([]string{writeTemp(t, sql)})
	require.NoError(t, err)
	gen, err := ddlgen.New("postgresql")
	require.NoError(t, err)
	ddl, err := gen.Generate(cat)
	require.NoError(t, err)
	require.Contains(t, ddl, `CREATE INDEX ON "users"`)
	require.Contains(t, ddl, `lower("first.name")`)
	require.Contains(t, ddl, `WHERE "first.name" <> 'lower'`)
	require.Contains(t, ddl, `CONSTRAINT "users_pk" PRIMARY KEY`)
}

func TestPostgresRenameErrors(t *testing.T) {
	for _, tc := range []struct{ statement, want string }{
		{"ALTER TABLE users RENAME missing TO renamed;", "missing"},
		{"ALTER TABLE users ADD CHECK(row_to_json(users) IS NOT NULL); ALTER TABLE users RENAME TO email;", "whole-row"},
		{"ALTER TABLE users ADD CHECK(row_to_json(users) IS NOT NULL); ALTER TABLE users RENAME id TO users;", "whole-row"},
		{"ALTER TABLE users RENAME email TO id;", "already has column"},
		{"CREATE INDEX bad ON users(email) WHERE other.email IS NOT NULL; ALTER TABLE users RENAME email TO address;", "cannot safely rename"},
	} {
		_, err := newPostgresParser().ParseSchema([]string{writeTemp(t, "CREATE TABLE users(id int, email text); "+tc.statement)})
		require.ErrorContains(t, err, tc.want)
	}
}

func TestPostgresDropRenamedColumn(t *testing.T) {
	const sql = `
CREATE TABLE users(id int, email text UNIQUE CHECK (email <> 'email'), data text, PRIMARY KEY(id,email), UNIQUE(id,email), CHECK(data <> 'contact'));
CREATE TABLE notes(id int, email text, FOREIGN KEY(id,email) REFERENCES users(id,email));
CREATE INDEX idx_email ON users(email);
CREATE INDEX idx_lower ON users(lower(email));
CREATE INDEX idx_partial ON users(id) WHERE email IS NOT NULL;
CREATE INDEX idx_keep ON users(id) WHERE data <> 'contact';
ALTER TABLE users RENAME email TO contact;
ALTER TABLE users DROP COLUMN contact CASCADE;`
	cat, err := newPostgresParser().ParseSchema([]string{writeTemp(t, sql)})
	require.NoError(t, err)
	users := cat.FindTable("users")
	require.Empty(t, users.Uniques)
	require.Nil(t, users.PrimaryKey)
	require.False(t, users.Columns[0].IsPrimary)
	require.Empty(t, cat.FindTable("notes").ForeignKeys)
	require.Len(t, users.Checks, 1)
	require.Contains(t, users.Checks[0].Expression, "'contact'")
	require.Len(t, users.Indexes, 1)
	require.Equal(t, "idx_keep", users.Indexes[0].Name)
}

func TestPostgresRenamedPrimaryKey(t *testing.T) {
	const sql = `
CREATE TABLE users(id int CONSTRAINT oldkey PRIMARY KEY, name text NOT NULL);
ALTER TABLE users DROP CONSTRAINT oldkey;
ALTER TABLE users ADD CONSTRAINT newkey PRIMARY KEY(name);
ALTER TABLE users RENAME name TO label;
CREATE TABLE people(CONSTRAINT people_pk PRIMARY KEY(id), id int, name text);
CREATE TABLE children(parent_id int REFERENCES people(id));
ALTER TABLE people RENAME id TO uid;`
	cat, err := newPostgresParser().ParseSchema([]string{writeTemp(t, sql)})
	require.NoError(t, err)
	gen, err := ddlgen.New("postgresql")
	require.NoError(t, err)
	ddl, err := gen.Generate(cat)
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(ddl, `CONSTRAINT "newkey" PRIMARY KEY`), ddl)
	require.Contains(t, ddl, `"uid" int NOT NULL CONSTRAINT "people_pk" PRIMARY KEY`)
	require.Contains(t, ddl, `REFERENCES "people" ("uid")`)
	require.False(t, cat.FindTable("users").Columns[0].IsPrimary)
	require.True(t, cat.FindTable("people").Columns[0].IsPrimary)
}

func TestPostgresRenameWholeRowCheck(t *testing.T) {
	for _, tc := range []struct{ cols, want string }{
		{"id int", "row_to_json(customers)"},
		{"tasks details", "row_to_json(tasks)"},
	} {
		sql := "CREATE TABLE details(id int); CREATE TABLE tasks(" + tc.cols + ", CHECK(row_to_json(tasks) IS NOT NULL)); ALTER TABLE tasks RENAME TO customers;"
		cat, err := newPostgresParser().ParseSchema([]string{writeTemp(t, sql)})
		require.NoError(t, err)
		require.Contains(t, cat.FindTable("customers").Checks[0].Expression, tc.want)
	}
}

package sqlparser

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/ddlgen"
)

func TestSQLiteRenameColumn(t *testing.T) {
	const initial = `
CREATE TABLE users (
    id INTEGER NOT NULL PRIMARY KEY,
    "name" TEXT NOT NULL DEFAULT 'name',
    manager INTEGER REFERENCES users(id),
    UNIQUE ("name", id),
    CHECK (length("name") > 0 AND "name" <> 'name!')
);
CREATE TABLE posts (author INTEGER REFERENCES users(id), name TEXT);
CREATE INDEX user_names ON users ("name", id);
CREATE INDEX by_lower ON users (lower("name")) WHERE "name" IS NOT NULL;`
	const rename = `
ALTER TABLE "main"."users" RENAME COLUMN "name" TO "display_name";
ALTER TABLE users RENAME id TO user_id;
ALTER TABLE users RENAME COLUMN manager TO manager_id;
ALTER TABLE posts RENAME COLUMN author TO user_id;`
	cat, err := newSqliteParser().ParseSchema([]string{writeTemp(t, initial), writeTemp(t, rename)})
	require.NoError(t, err)
	users := cat.FindTable("users")
	require.NotNil(t, users)
	require.Equal(t, "display_name", users.Columns[1].Name)
	require.Equal(t, `'name'`, users.Columns[1].Default)
	require.Equal(t, []string{"user_id"}, users.PrimaryKey.Columns)
	require.Equal(t, []string{"display_name", "user_id"}, users.Uniques[0].Columns)
	require.Equal(t, users.Uniques[0].Columns, users.Indexes[0].Columns)
	require.Equal(t, []string{"manager_id"}, users.ForeignKeys[0].Columns)
	require.Equal(t, []string{"user_id"}, users.ForeignKeys[0].RefColumns)
	posts := cat.FindTable("posts")
	require.Equal(t, "name", posts.Columns[1].Name)
	require.Equal(t, []string{"user_id"}, posts.ForeignKeys[0].Columns)
	require.Equal(t, []string{"user_id"}, posts.ForeignKeys[0].RefColumns)
	gen, err := ddlgen.New("sqlite")
	require.NoError(t, err)
	ddl, err := gen.Generate(cat)
	require.NoError(t, err)
	require.Contains(t, ddl, `length("display_name") > 0 AND "display_name" <> 'name!'`)
	require.Contains(t, ddl, `lower("display_name")) WHERE "display_name" IS NOT NULL`)

	t.Run("replay", func(t *testing.T) {
		sqlite, err := exec.LookPath("sqlite3")
		if err != nil {
			t.Skip("sqlite3 CLI not installed")
		}
		schema := func(sql string) string {
			t.Helper()
			cmd := exec.CommandContext(t.Context(), sqlite, "-batch", "-bail", ":memory:")
			cmd.Stdin = strings.NewReader(sql + `
PRAGMA table_info(users);
PRAGMA table_info(posts);
PRAGMA foreign_key_list(users);
PRAGMA foreign_key_list(posts);
PRAGMA index_list(users);
PRAGMA index_info(user_names);
PRAGMA index_info(sqlite_autoindex_users_1);
PRAGMA index_info(by_lower);`)
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s\n%s", sql, out)
			return string(out)
		}
		require.Equal(t, schema(initial+rename), schema(ddl))
	})
}

func TestSQLiteQuotedRenameColumn(t *testing.T) {
	const sql = "CREATE TABLE old_table ([Key] TEXT PRIMARY KEY, `Old Name` TEXT);\n" +
		"ALTER TABLE old_table RENAME TO users;\n" +
		"ALTER TABLE users RENAME [key] TO `new key`;\n" +
		"ALTER TABLE users RENAME COLUMN [OLD NAME] TO \"new\"\"name\";\n" +
		"ALTER TABLE users RENAME COLUMN \"new\"\"name\" TO [Display Name];"
	cat, err := newSqliteParser().ParseSchema([]string{writeTemp(t, sql)})
	require.NoError(t, err)
	require.Nil(t, cat.FindTable("old_table"))
	users := cat.FindTable("users")
	require.NotNil(t, users)
	require.Equal(t, "new key", users.Columns[0].Name)
	require.Equal(t, []string{"new key"}, users.PrimaryKey.Columns)
	require.Equal(t, "Display Name", users.Columns[1].Name)
}

func TestSQLiteRenameColumnAfterTableRename(t *testing.T) {
	path := writeTemp(t, `
        CREATE TABLE old_users (id INTEGER PRIMARY KEY, parent INTEGER REFERENCES old_users(id));
        CREATE TABLE posts (id INTEGER PRIMARY KEY, author INTEGER REFERENCES old_users(id));
        ALTER TABLE old_users RENAME TO users;
        ALTER TABLE users RENAME COLUMN id TO user_id;
    `)
	cat, err := newSqliteParser().ParseSchema([]string{path})
	require.NoError(t, err)
	for _, name := range []string{"users", "posts"} {
		fk := cat.FindTable(name).ForeignKeys[0]
		require.Equal(t, "users", fk.RefTable)
		require.Equal(t, []string{"user_id"}, fk.RefColumns)
	}
}

func TestSQLiteRenameColumnErrors(t *testing.T) {
	for _, tc := range []struct{ stmt, want string }{
		{"ALTER TABLE missing RENAME id TO value;", `table "missing" not found`},
		{"ALTER TABLE users RENAME missing TO value;", `column "missing" not found`},
		{"ALTER TABLE users RENAME id TO name;", `already has column "name"`},
	} {
		t.Run(tc.stmt, func(t *testing.T) {
			path := writeTemp(t, "CREATE TABLE users(id INTEGER, name TEXT);"+tc.stmt)
			_, err := newSqliteParser().ParseSchema([]string{path})
			require.ErrorContains(t, err, tc.want)
			require.ErrorContains(t, err, path)
		})
	}
}

func TestSQLiteRenamePreservesDistinctQuotedNames(t *testing.T) {
	path := writeTemp(t, `
        CREATE TABLE names ("É" TEXT, "é" TEXT, CHECK ("É" /* É */ <> "é"));
        CREATE INDEX names_idx ON names ("É", "é");
        ALTER TABLE names RENAME "É" TO n;
    `)
	cat, err := newSqliteParser().ParseSchema([]string{path})
	require.NoError(t, err)
	names := cat.FindTable("names")
	require.Equal(t, "n", names.Columns[0].Name)
	require.Equal(t, "é", names.Columns[1].Name)
	require.Equal(t, []string{"n", "é"}, names.Indexes[0].Columns)
	require.Equal(t, `"n" /* É */ <> "é"`, names.Checks[0].Expression)
}

func TestSQLiteRenameColumnConstraints(t *testing.T) {
	const migrations = `
CREATE TABLE users ("true" INT CHECK(true > 0), "false" INT CHECK(false > 0));
ALTER TABLE users ADD COLUMN name TEXT CHECK(length(name)>0);
CREATE UNIQUE INDEX u ON users(name COLLATE NOCASE DESC);
ALTER TABLE users RENAME COLUMN "true" TO checked;
ALTER TABLE users RENAME COLUMN "false" TO unchecked;
ALTER TABLE users RENAME COLUMN name TO displayName;`
	cat, err := newSqliteParser().ParseSchema([]string{writeTemp(t, migrations)})
	require.NoError(t, err)
	gen, err := ddlgen.New("sqlite")
	require.NoError(t, err)
	ddl, err := gen.Generate(cat)
	require.NoError(t, err)
	require.Contains(t, ddl, `CHECK ("checked" > 0)`)
	require.Contains(t, ddl, `CHECK ("unchecked" > 0)`)
	require.Contains(t, ddl, `CHECK (length("displayName")>0)`)
	require.Contains(t, ddl, `"displayName" COLLATE NOCASE DESC`)
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("sqlite3 CLI not installed")
	}
	probe := func(sql string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), sqlite, "-batch", "-bail", ":memory:", sql+`
PRAGMA table_info(users);
PRAGMA index_xinfo(u);
INSERT OR IGNORE INTO users VALUES(-1, 1, 'a'), (1, -1, 'b'), (1, 1, ''), (1,1,'ok'), (2,2,'OK');
SELECT * FROM users;`).CombinedOutput()
		require.NoError(t, err, "%s", out)
		return string(out)
	}
	require.Equal(t, probe(migrations), probe(ddl))
}

func TestSQLiteRenameTableQualifiedCheck(t *testing.T) {
	path := writeTemp(t, `
        CREATE TABLE x(name TEXT CHECK(x.name <> ''));
        ALTER TABLE x RENAME TO users;
        ALTER TABLE users RENAME name TO display_name;
    `)
	cat, err := newSqliteParser().ParseSchema([]string{path})
	require.NoError(t, err)
	require.Equal(t, `"users"."display_name" <> ''`, cat.FindTable("users").Checks[0].Expression)
}

func TestSQLiteRenameViews(t *testing.T) {
	const migrations = `
CREATE TABLE users(name TEXT);
CREATE VIEW roster AS SELECT name FROM users;
CREATE VIEW details AS SELECT u.name AS title FROM users AS u WHERE u.name <> 'name';
CREATE VIEW copy AS SELECT * FROM users;
CREATE VIEW unrelated AS SELECT 'name' AS name;
CREATE VIEW named(title) AS SELECT name FROM users;
ALTER TABLE users RENAME name TO display_name;`
	cat, err := newSqliteParser().ParseSchema([]string{writeTemp(t, migrations)})
	require.NoError(t, err)
	views := cat.Schemas[0].Views
	require.Equal(t, "display_name", views[0].Columns[0].Name)
	require.Equal(t, "title", views[1].Columns[0].Name)
	require.Equal(t, "display_name", views[2].Columns[0].Name)
	require.Equal(t, "name", views[3].Columns[0].Name)
	require.Equal(t, "title", views[4].Columns[0].Name)
	gen, err := ddlgen.New("sqlite")
	require.NoError(t, err)
	ddl, err := gen.Generate(cat)
	require.NoError(t, err)
	require.Contains(t, ddl, `SELECT "display_name" FROM users`)
	require.Contains(t, ddl, `u."display_name" AS title FROM users AS u WHERE u."display_name" <> 'name'`)
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("sqlite3 CLI not installed")
	}
	probe := func(sql string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), sqlite, "-batch", "-bail", ":memory:", sql+`
INSERT INTO users VALUES ('name'), ('Ada');
SELECT display_name FROM roster;
SELECT title FROM details;
SELECT display_name FROM copy;
SELECT title FROM named;`).CombinedOutput()
		require.NoError(t, err, "%s", out)
		return string(out)
	}
	require.Equal(t, probe(migrations), probe(ddl))
}

func TestSQLiteRenameAmbiguousView(t *testing.T) {
	path := writeTemp(t, `
CREATE TABLE users(name TEXT);
CREATE TABLE posts(name TEXT);
CREATE VIEW roster AS SELECT users.name FROM users JOIN posts USING (name);
ALTER TABLE users RENAME name TO display_name;`)
	_, err := newSqliteParser().ParseSchema([]string{path})
	require.ErrorContains(t, err, `view "roster"`)
}

func TestSQLiteRenameTableInViews(t *testing.T) {
	path := writeTemp(t, `
        CREATE TABLE x(name TEXT);
        CREATE VIEW roster AS SELECT x.name FROM x;
        CREATE VIEW identical_alias AS SELECT x.name FROM x AS x;
        ALTER TABLE x RENAME TO users;
        ALTER TABLE users RENAME name TO title;
    `)
	cat, err := newSqliteParser().ParseSchema([]string{path})
	require.NoError(t, err)
	require.Equal(t, `SELECT "users"."title" FROM "users"`, cat.Schemas[0].Views[0].Query)
	require.Equal(t, `SELECT x."title" FROM "users" AS x`, cat.Schemas[0].Views[1].Query)
}

func TestSQLiteRenameDependentViewChain(t *testing.T) {
	path := writeTemp(t, `
        CREATE TABLE users(name TEXT);
        CREATE VIEW roster AS SELECT * FROM users;
        CREATE VIEW display AS SELECT name FROM roster;
        ALTER TABLE users RENAME name TO title;
    `)
	_, err := newSqliteParser().ParseSchema([]string{path})
	require.ErrorContains(t, err, `view "roster"`)
}

func TestSQLiteRenameQuotedDotView(t *testing.T) {
	path := writeTemp(t, `
        CREATE TABLE users(name TEXT);
        CREATE VIEW roster AS SELECT name FROM users;
        ALTER TABLE users RENAME name TO "new.title";
    `)
	cat, err := newSqliteParser().ParseSchema([]string{path})
	require.NoError(t, err)
	col := cat.Schemas[0].Views[0].Columns[0]
	require.Equal(t, "new.title", col.Name)
	require.Equal(t, "TEXT", col.Type)
}

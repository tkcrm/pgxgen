package sqlparser

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/ddlgen"
)

func TestSQLiteAutoIncrement(t *testing.T) {
	const schema = `
CREATE TABLE "New Users" ("old id" INTEGER PRIMARY KEY AUTOINCREMENT, note TEXT DEFAULT 'initial');
ALTER TABLE "New Users" RENAME COLUMN "old id" TO "user id";
CREATE TABLE normal (id INTEGER PRIMARY KEY, note TEXT DEFAULT 'initial');
CREATE TABLE composite (a INTEGER, b INTEGER, PRIMARY KEY (a,b));
CREATE TABLE quoted (id "integer" PRIMARY KEY ASC autoincrement);
CREATE TABLE scoped ("ID" INTEGER, PRIMARY KEY ("ID" DESC AUTOINCREMENT));
`
	gen, err := ddlgen.New("sqlite")
	require.NoError(t, err)
	roundTrip := func(input string) string {
		t.Helper()
		cat, err := newSqliteParser().ParseSchema([]string{writeTemp(t, input)})
		require.NoError(t, err)
		ddl, err := gen.Generate(cat)
		require.NoError(t, err)
		return ddl
	}
	ddl := roundTrip(schema)
	require.Equal(t, ddl, roundTrip(ddl))
	t.Run("behavior", func(t *testing.T) {
		sqlite, err := exec.LookPath("sqlite3")
		if err != nil {
			t.Skip("sqlite3 CLI not installed")
		}
		run := func(input string) string {
			t.Helper()
			cmd := exec.CommandContext(t.Context(), sqlite, "-batch", "-bail", "-init", os.DevNull, ":memory:")
			cmd.Stdin = strings.NewReader(input + `
INSERT INTO "New Users" DEFAULT VALUES;
INSERT INTO "New Users" DEFAULT VALUES;
DELETE FROM "New Users" WHERE "user id"=2;
INSERT INTO "New Users" DEFAULT VALUES;
SELECT "user id",note FROM "New Users" ORDER BY "user id";
INSERT INTO normal DEFAULT VALUES;
INSERT INTO normal DEFAULT VALUES;
DELETE FROM normal WHERE id=2;
INSERT INTO normal DEFAULT VALUES;
SELECT id,note FROM normal ORDER BY id;
INSERT INTO scoped DEFAULT VALUES;
DELETE FROM scoped;
INSERT INTO scoped DEFAULT VALUES;
SELECT id FROM scoped;
`)
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", out)
			return string(out)
		}
		want := run(schema)
		require.Equal(t, "1|initial\n3|initial\n1|initial\n2|initial\n2\n", want)
		require.Equal(t, want, run(ddl))
	})
	require.Equal(t, 3, strings.Count(ddl, "AUTOINCREMENT"))
	require.Contains(t, ddl, `"user id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT`)
	require.Contains(t, ddl, `PRIMARY KEY ("a", "b")`)
}

func TestSQLiteAutoIncrementErrors(t *testing.T) {
	for _, sql := range []string{
		"CREATE TABLE t (id INT PRIMARY KEY AUTOINCREMENT);",
		"CREATE TABLE t (id INT, PRIMARY KEY(id AUTOINCREMENT));",
		"CREATE TABLE t (id INTEGER, name TEXT, PRIMARY KEY(id,name AUTOINCREMENT));",
		"CREATE TABLE t (id INTEGER, PRIMARY KEY(id AUTOINCREMENT)) WITHOUT ROWID;",
		"CREATE TABLE t (note TEXT); ALTER TABLE t ADD COLUMN id INTEGER PRIMARY KEY AUTOINCREMENT;",
		"CREATE TABLE t (id INTEGER(8) PRIMARY KEY AUTOINCREMENT);",
		"CREATE TABLE t (id INTEGER PRIMARY KEY DESC AUTOINCREMENT);",
		"CREATE TABLE t (id INTEGER PRIMARY KEY AUTOINCREMENT) WITHOUT ROWID;",
	} {
		_, err := newSqliteParser().ParseSchema([]string{writeTemp(t, sql)})
		require.ErrorContains(t, err, "AUTOINCREMENT", sql)
	}
}

func TestSQLiteAutoIncrementParenthesized(t *testing.T) {
	for _, key := range []string{"(id)", `(("ID"))`, "(('id'))", "(id COLLATE NOCASE)", "((id)) COLLATE NOCASE"} {
		t.Run(key, func(t *testing.T) {
			sql := "CREATE TABLE t(id INTEGER, PRIMARY KEY(" + key + " AUTOINCREMENT));"
			cat, err := newSqliteParser().ParseSchema([]string{writeTemp(t, sql)})
			require.NoError(t, err)
			table := cat.FindTable("t")
			require.True(t, table.Columns[0].AutoIncrement)
			gen, err := ddlgen.New("sqlite")
			require.NoError(t, err)
			ddl, err := gen.Generate(cat)
			require.NoError(t, err)
			require.Contains(t, ddl, `"id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT`)
		})
	}
}

func TestSQLiteAutoIncrementInvalidDeclarations(t *testing.T) {
	for _, definition := range []string{
		"id TEXT PRIMARY KEY AUTOINCREMENT, b INTEGER, PRIMARY KEY(b)",
		"id INTEGER, PRIMARY KEY(id AUTOINCREMENT), PRIMARY KEY(id)",
		"id INTEGER PRIMARY KEY PRIMARY KEY AUTOINCREMENT",
		"id INT EGER PRIMARY KEY AUTOINCREMENT",
		"id INT /* split */ EGER, PRIMARY KEY(id AUTOINCREMENT)",
	} {
		t.Run(definition, func(t *testing.T) {
			_, err := newSqliteParser().ParseSchema([]string{writeTemp(t, "CREATE TABLE t("+definition+");")})
			require.ErrorContains(t, err, "AUTOINCREMENT")
		})
	}
}

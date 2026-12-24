package codegen

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/ddlgen"
	"github.com/tkcrm/pgxgen/internal/sqlparser"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

func sqliteDropCatalog(t *testing.T, src string) *catalog.Catalog {
	t.Helper()
	path := filepath.Join(t.TempDir(), "migration.sql")
	require.NoError(t, os.WriteFile(path, []byte(src), 0o600))
	parser, err := sqlparser.NewParser("sqlite")
	require.NoError(t, err)
	cat, err := parser.ParseSchema([]string{path})
	require.NoError(t, err)
	return cat
}

// The embedded sqlc compiler registers the sqlite3 driver in this package.
func sqliteDropDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return db
}

func TestSQLiteDropInlineConstraints(t *testing.T) {
	const base = `
CREATE TABLE parents (id INTEGER PRIMARY KEY);
CREATE TABLE users (
  id INTEGER PRIMARY KEY,
  parent INTEGER REFERENCES parents(id),
  score INT CONSTRAINT initial CHECK (id < 10) REFERENCES parents(id),
  CONSTRAINT independent CHECK(id > 0)
);
ALTER TABLE users RENAME COLUMN score TO "Old Score";
ALTER TABLE users RENAME TO members;
ALTER TABLE members DROP COLUMN [OLD SCORE];
ALTER TABLE members ADD COLUMN score INT CHECK(score >= 0) CONSTRAINT added REFERENCES parents(id);
ALTER TABLE members DROP COLUMN score;`
	for _, tc := range []struct{ name, extra, insert string }{
		{"drop", "", "INSERT INTO members(id) VALUES(11)"},
		{"reuse", "ALTER TABLE members ADD COLUMN score INT;", "INSERT INTO members(id,score) VALUES(11,-5)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := base + tc.extra
			cat := sqliteDropCatalog(t, src)
			gen, err := ddlgen.New("sqlite")
			require.NoError(t, err)
			ddl, err := gen.Generate(cat)
			require.NoError(t, err)
			for _, text := range []string{src, ddl} {
				db := sqliteDropDB(t)
				exec := func(stmt string) error {
					t.Helper()
					_, err := db.ExecContext(t.Context(), stmt)
					return err
				}
				require.NoError(t, exec("PRAGMA foreign_keys=ON;"+text), text)
				require.NoError(t, exec(tc.insert), text)
				require.Error(t, exec("INSERT INTO members(id) VALUES(-1)"), text)
				require.Error(t, exec("INSERT INTO members(id,parent) VALUES(2,999)"), text)
			}
			table := cat.FindTable("members")
			require.Len(t, table.ForeignKeys, 1)
			require.Equal(t, []string{"parent"}, table.ForeignKeys[0].Columns)
			require.Len(t, table.Checks, 1)
			require.Equal(t, "independent", table.Checks[0].Name)
		})
	}
}

func TestSQLiteDropAfterConsolidation(t *testing.T) {
	cat := sqliteDropCatalog(t, `
CREATE TABLE users(id INTEGER PRIMARY KEY);
ALTER TABLE users ADD COLUMN score INT CONSTRAINT positive CHECK(score >= 0) CONSTRAINT parent REFERENCES users(id);`)
	gen, err := ddlgen.New("sqlite")
	require.NoError(t, err)
	ddl, err := gen.Generate(cat)
	require.NoError(t, err)
	require.Contains(t, ddl, `CONSTRAINT "positive" CHECK (score >= 0)`)
	require.Contains(t, ddl, `CONSTRAINT "parent" REFERENCES "users"("id")`)
	db := sqliteDropDB(t)
	_, err = db.ExecContext(t.Context(), ddl+"ALTER TABLE users DROP COLUMN score;")
	require.NoError(t, err, ddl)
}

package sqlparser

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/ddlgen"
	"github.com/tkcrm/pgxgen/internal/sqlfmt/lexer"
)

func TestGooseForward(t *testing.T) {
	for _, engine := range []string{"postgresql", "mysql", "sqlite"} {
		t.Run(engine, func(t *testing.T) {
			p, err := NewParser(engine)
			require.NoError(t, err)
			path := filepath.Join(t.TempDir(), "001_users.sql")
			parse := func(sql string) error {
				t.Helper()
				require.NoError(t, os.WriteFile(path, []byte(sql), 0o600))
				cat, err := p.ParseSchema([]string{path})
				if err == nil {
					require.NotNil(t, cat.FindTable("users"))
				}
				return err
			}
			const up = "-- +goose Up\n"
			const down = "-- +goose Down\n"
			const create = "CREATE TABLE users (id INTEGER PRIMARY KEY);\n"
			const drop = "DROP TABLE users;\n"
			for _, sql := range []string{
				up + create + down + drop,
				up + create,
				"-- goose Down\nCREATE TABLE users(id INTEGER DEFAULT +1);",
				"-- initial comment\n-- +goose NO TRANSACTION\r\n  -- +goose Up\r\n" + create + "\t-- +goose Down\r\n" + drop,
				"/*\n-- +goose Down\n*/\n" + create,
				up + "-- +goose StatementBegin\n" + create + "-- +goose StatementEnd\n" + down + "-- +goose StatementBegin\n" + drop + "-- +goose StatementEnd\n",
			} {
				require.NoError(t, parse(sql), sql)
			}
			for _, tc := range []struct{ sql, line string }{
				{down + create, "1"},
				{create + up + create, "2"},
				{up + create + up, "3"},
				{up + create + down + down, "4"},
				{up + create + "-- +goose Down extra\n" + drop, "3"},
				{up + create + "--- +goose Down\n" + drop, "3"},
				{up + create + "-- ++goose Down\n" + drop, "3"},
				{up + create + "-- + +goose Down\n" + drop, "3"},
				{up + create + "-- goose Down\n" + drop, "3"},
				{up + create + "-- +goose down\n" + drop, "3"},
				{up + create + "--+goose Down\n" + drop, "3"},
				{up + create + "-- + goose Down\n" + drop, "3"},
				{up + create + "-- +goose ENVSUB ON\n", "3"},
				{up + create + "-- +goose StatementBegin\n" + down, "4"},
				{up + create + "-- +goose StatementEnd\n", "3"},
				{up + create + "-- +goose StatementBegin\n", "3"},
				{up + create + "-- +goose StatementBegin\n-- +goose StatementBegin\n", "4"},
				{up + "-- заметка\n-- another\nCREATE TABLE users(id INTEGER PRIMARY KEY, );\n" + down + drop, "4"},
			} {
				err := parse(tc.sql)
				require.ErrorContains(t, err, path)
				require.ErrorContains(t, err, "line "+tc.line, tc.sql)
			}
		})
	}
}

func TestGooseSchema(t *testing.T) {
	const value = "start\n-- +goose Down\nend"
	for _, engine := range []string{"sqlite", "postgresql"} {
		t.Run(engine, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "users.sql")
			sql := "-- +goose Up\nCREATE TABLE users (name TEXT DEFAULT '" + value + "');\n-- +goose Down\nDROP TABLE users;"
			require.NoError(t, os.WriteFile(path, []byte(sql), 0o600))
			parser, err := NewParser(engine)
			require.NoError(t, err)
			cat, err := parser.ParseSchema([]string{path})
			require.NoError(t, err)
			gen, err := ddlgen.New(engine)
			require.NoError(t, err)
			ddl, err := gen.Generate(cat)
			require.NoError(t, err)
			require.Contains(t, ddl, "CREATE TABLE")
			require.NotContains(t, ddl, "DROP TABLE")
			require.Contains(t, ddl, value)
			restore := filepath.Join(filepath.Dir(path), "restore.sql")
			require.NoError(t, os.WriteFile(restore, []byte(ddl), 0o600))
			copyCat, err := parser.ParseSchema([]string{restore})
			require.NoError(t, err)
			require.Equal(t, cat.FindTable("users").Columns[0].Default, copyCat.FindTable("users").Columns[0].Default)
		})
	}
}

func TestGooseProtectedTokens(t *testing.T) {
	for _, tc := range []struct{ engine, body string }{
		{"postgresql", "/* a /* nested */\n-- +goose Down\n*/\nDO $body$ BEGIN\n-- +goose Down\nPERFORM 1; END; $body$;"},
		{"postgresql", "SELECT E'one\\'word\n-- +goose Down\nend';"},
		{"mysql", "SELECT 'one\\'word\n-- +goose Down\nend';"},
		{"sqlite", "SELECT [x\n-- +goose Down\nend];"},
		{"sqlite", "SELECT 'one''word\n-- +goose Down\nend';"},
	} {
		start := "-- +goose Up\n-- +goose StatementBegin\n" + tc.body + "\n-- +goose StatementEnd\n"
		sql, goose, err := gooseUp(start+"-- +goose Down\nDROP TABLE users;", lexer.Dialect(tc.engine))
		require.NoError(t, err)
		require.True(t, goose)
		require.Equal(t, start, sql)
	}
}

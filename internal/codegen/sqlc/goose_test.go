package sqlc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	pg "github.com/sqlc-dev/oliphant"
	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/sqlfmt/lexer"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func TestGooseSQLC(t *testing.T) {
	for _, engine := range []string{"postgresql", "mysql", "sqlite"} {
		t.Run(engine, func(t *testing.T) {
			root, s := sqlcProject(t, "id")
			s.Engine = engine
			s.Sqlc.KeepGeneratedConfig = true
			path := filepath.Join(root, "schema.sql")
			prefix := "-- +goose Up\n/* note\n-- +goose Down\n*/\n"
			if engine == "postgresql" {
				prefix += `-- +goose StatementBegin
CREATE FUNCTION f() RETURNS integer AS $body$
BEGIN
-- +goose Down
PERFORM 'it''s a test';
RETURN 1;
END;
$body$ LANGUAGE plpgsql;
-- +goose StatementEnd
SELECT E'one\'two
-- +goose Down
end';
`
			}
			table := "CREATE TABLE users(id INTEGER PRIMARY KEY);"
			if engine == "postgresql" {
				table = "CREATE TABLE users(id INTEGER PRIMARY KEY, note TEXT DEFAULT 'a\\t\n-- +goose Down\nb'\n'c''d\\\\e');"
			}
			sql := prefix + table + "\n  -- +goose Down\nDROP TABLE users;"
			require.NoError(t, os.WriteFile(path, []byte(sql), 0o600))
			g := NewGenerator(logger.New(), root)
			require.NoError(t, g.Run(s))
			src, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, sql, string(src))
			gen, err := os.ReadFile(filepath.Join(root, "store", "list.sql.go"))
			require.NoError(t, err)
			require.Contains(t, string(gen), " ListUsers(")
			files, err := os.ReadDir(filepath.Join(root, ".pgxgen"))
			require.NoError(t, err)
			require.Len(t, files, 1)
			snapshot, err := os.ReadFile(filepath.Join(root, ".pgxgen", files[0].Name()))
			require.NoError(t, err)
			require.Contains(t, string(snapshot), "../schema.sql")
			require.NotContains(t, string(snapshot), "stage-")
		})
	}
}

func TestGooseUnsupportedLiteral(t *testing.T) {
	for _, tc := range []struct{ engine, sql string }{
		{"postgresql", "CREATE TYPE status AS ENUM ('a\n-- +goose Down\nb');"},
		{"mysql", "CREATE TABLE users (id INT, val ENUM('a\n-- +goose Down\nb'));"},
		{"sqlite", "CREATE TABLE users (id INT, \"col\n-- +goose Down\nname\" TEXT);"},
	} {
		root, s := sqlcProject(t, "id")
		s.Engine = tc.engine
		path := filepath.Join(root, "schema.sql")
		require.NoError(t, os.WriteFile(path, []byte("-- +goose Up\n"+tc.sql), 0o600))
		err := NewGenerator(logger.New(), root).Run(s)
		require.ErrorContains(t, err, path+": line 3")
		require.ErrorContains(t, err, "+goose Down")
		require.NoDirExists(t, filepath.Join(root, "store"))
		require.NoDirExists(t, filepath.Join(root, ".pgxgen"))
	}
}

func TestGoosePostgresAdjacentLiterals(t *testing.T) {
	for _, literal := range []string{
		`'a
-- +goose Down
b'
'c'`,
		`'it''s a\name
-- +goose Down
b' -- continued
'c\tab''end'`,
		`'a\\b'
'c''d
-- +goose Down
e\t'`,
		`E'one\\two
-- +goose Down
three'
'four\\five'`,
	} {
		sql := "CREATE TABLE users (id INTEGER PRIMARY KEY, note text DEFAULT " + literal + ");"
		value := func(src string) string {
			t.Helper()
			tree, err := pg.Parse(src)
			require.NoError(t, err, src)
			def := tree.Stmts[0].Stmt.GetCreateStmt().TableElts[1].GetColumnDef().Constraints[0].GetConstraint().RawExpr
			result := def.GetAConst().GetSval().GetSval()
			require.NotEmpty(t, result)
			return result
		}
		want := value(sql)
		staged, err := compilerInput(sql, lexer.DialectPostgreSQL)
		require.NoError(t, err)
		require.Equal(t, strings.Count(sql, "\n"), strings.Count(staged, "\n"))
		require.Equal(t, want, value(staged))
	}
}

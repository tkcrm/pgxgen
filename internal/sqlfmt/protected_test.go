package sqlfmt_test

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/sqlfmt"
	"github.com/tkcrm/pgxgen/internal/sqlfmt/formatters"
	"github.com/tkcrm/pgxgen/internal/sqlfmt/lexer"
)

func formatTwice(t *testing.T, src string, dialect lexer.Dialect) string {
	t.Helper()
	opts := formatters.DefaultOptions()
	opts.Dialect = dialect
	got, err := sqlfmt.FormatFile([]byte(src), opts)
	require.NoError(t, err)
	again, err := sqlfmt.FormatFile(got, opts)
	require.NoError(t, err)
	require.Equal(t, string(got), string(again))
	return string(got)
}

func TestFormatFileProtectedTokens(t *testing.T) {
	for _, tt := range []struct {
		name    string
		dialect lexer.Dialect
		query   string
	}{
		{"postgresql", lexer.DialectPostgreSQL, `'it''s; here' AS "a"";  b"`},
		{"mysql", lexer.DialectMySQL, "'it\\'s; here' AS `a``;  b`"},
		{"mysql double quote", lexer.DialectMySQL, `"a\"; b"`},
		{"sqlite", lexer.DialectSQLite, "'a; b' AS [a;  b]"},
		{"sqlite backticks", lexer.DialectSQLite, "1 AS `a``;  b`"},
		{"sqlite exponent", lexer.DialectSQLite, "1e-2 AS [x;y]"},
		{"mysql exponent", lexer.DialectMySQL, "1.5E-2 AS `x;y`"},
		{"postgresql exponent", lexer.DialectPostgreSQL, `.5e-2 AS "x;y"`},
		{"sqlite positive exponent", lexer.DialectSQLite, "1e+2 AS [x;y]"},
		{"mysql positive exponent", lexer.DialectMySQL, "1.5E+2 AS `x;y`"},
		{"postgresql positive exponent", lexer.DialectPostgreSQL, `.5e+2 AS "x;y"`},
		{"postgresql escape", lexer.DialectPostgreSQL, `E'it\'s; here'`},
		{"postgresql dollar", lexer.DialectPostgreSQL, `$tag$'a'; /* b */; $$ $tag$`},
		{"postgresql unicode tag", lexer.DialectPostgreSQL, `$тэг$'a'; -- b$тэг$`},
		{"postgresql unicode identifier", lexer.DialectPostgreSQL, `1 AS U&"a;  b"`},
		{"postgresql complete dollar", lexer.DialectPostgreSQL, `$$$a; b$$`},
		{"postgresql large token", lexer.DialectPostgreSQL, `1 AS "` + strings.Repeat("a;", 4096) + `б"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			src := "select " + tt.query + ";select 2;"
			require.Equal(t, "SELECT\n  "+tt.query+";\n\nSELECT\n  2;\n", formatTwice(t, src, tt.dialect))
		})
	}
}

func TestFormatSQLiteLabels(t *testing.T) {
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("sqlite3 CLI is unavailable")
	}
	labels := func(t *testing.T, query string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), sqlite, "-csv", "-header", ":memory:", query).CombinedOutput()
		require.NoError(t, err, "%s", out)
		return string(out)
	}
	for _, tt := range []struct{ name, query, want string }{
		{"quoted aliases", "select 1 as \"key;name\", 2 as \"a\"\"; b\", 3 as [c; d], 4 as `e; f`;", "key;name"},
		{"exponent sign", "select 1e-2 as [x;y], 1.e-2 as [a;b], 2E+1 as [p;q];", "0.01"},
		{"carriage return", "select 1 -- keep\r +2;select 4;", "1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before := labels(t, tt.query)
			require.Contains(t, before, tt.want)
			require.Equal(t, before, labels(t, formatTwice(t, tt.query, lexer.DialectSQLite)))
		})
	}
}

func TestFormatFilePreservesUnsafeInput(t *testing.T) {
	for _, tt := range []struct {
		name    string
		dialect lexer.Dialect
		sql     string
	}{
		{"identifier", lexer.DialectPostgreSQL, `select 1;select "a; b`},
		{"backtick", lexer.DialectMySQL, "select 1;select `a; b"},
		{"bracket", lexer.DialectSQLite, "select 1;select [a; b"},
		{"string", lexer.DialectSQLite, "select 1;select 'a; b"},
		{"dollar", lexer.DialectPostgreSQL, "select 1;select $body$a; b"},
		{"block", lexer.DialectPostgreSQL, "select 1; /* a; b"},
		{"line comment swallowed delimiter", lexer.DialectPostgreSQL, "select 1 -- keep;\n;select 2;"},
		{"postgresql newline literal concatenation", lexer.DialectPostgreSQL, "select 'key;'\n'name';"},
		{"mysql dangling escape", lexer.DialectMySQL, "select 'name\\"},
		{"invalid utf8", lexer.DialectPostgreSQL, "select 1 as \"bad\xff; name\";"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.sql, formatTwice(t, tt.sql, tt.dialect))
		})
	}
}

func FuzzFormatFileQuotedIdentifier(f *testing.F) {
	f.Add("key", "name")
	f.Add("что\"`'", "/* x; */ -- ;\n'  to")
	f.Add("$$", ";")
	f.Fuzz(func(t *testing.T, left, right string) {
		for _, d := range []lexer.Dialect{lexer.DialectSQLite, lexer.DialectMySQL, lexer.DialectPostgreSQL} {
			q := "\""
			if d == lexer.DialectMySQL {
				q = "`"
			}
			alias := q + strings.ReplaceAll(left+";"+right, q, q+q) + q
			sql := "select 1 as " + alias + ";select 2;"
			got := formatTwice(t, sql, d)
			require.Contains(t, got, alias+";")
		}
	})
}

func TestFormatFileAdjacentProtectedTokens(t *testing.T) {
	for _, tt := range []struct {
		name       string
		dialect    lexer.Dialect
		sql, token string
	}{
		{"hash comment", lexer.DialectMySQL, "select 1;# here; 'x'\nselect 2;", "# here; 'x'"},
		{"line comment", lexer.DialectPostgreSQL, "select 1;-- name: GetUser :one ; 'x'\nselect 2;", "-- name: GetUser :one ; 'x'"},
		{"inline comment", lexer.DialectSQLite, "select 1/* x; 'x' */;select 2;", "/* x; 'x' */"},
		{"nested comment", lexer.DialectPostgreSQL, "select 1/* x; /* inner */ end; ok */;select 2;", "/* x; /* inner */ end; ok */"},
		{"dollar after operator", lexer.DialectPostgreSQL, "select 'x'||$$a; b$$;select 2;", "$$a; b$$"},
		{"unicode string after operator", lexer.DialectPostgreSQL, `select 'x'||U&'ab;cd';select 2;`, "U&'ab;cd'"},
		{"unicode name after operator", lexer.DialectPostgreSQL, `select 'x'||u&"a; b";select 2;`, `u&"a; b"`},
		{"escape string after operator", lexer.DialectPostgreSQL, "select 'x'||E'it\\'s; here';select 2;", "E'it\\'s; here'"},
		{"qualified identifier", lexer.DialectPostgreSQL, `select t."a; b" from t;select 2;`, `"a; b"`},
		{"dollar in identifier", lexer.DialectPostgreSQL, "select foo$bar$;select 2;", "foo$bar$"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := formatTwice(t, tt.sql, tt.dialect)
			require.Contains(t, got, tt.token)
			require.True(t, strings.HasSuffix(got, "SELECT\n  2;\n"), "%q", got)
		})
	}
}

func TestFormatPreservesDelimiters(t *testing.T) {
	formatted, err := sqlfmt.Format("select 1 as \"key;name\";", nil)
	require.NoError(t, err)
	require.Equal(t, "SELECT\n  1 AS \"key;name\";", formatted)
	_, err = sqlfmt.Format("select 'unfinished;", nil)
	require.Error(t, err)
	_, err = sqlfmt.Format("select 1 -- keep\n;", nil)
	require.Error(t, err)

	opts := formatters.DefaultOptions()
	opts.Padding = "  "
	_, err = sqlfmt.Format("select 1 AS \"key;\nname\"", opts)
	require.Error(t, err)
}

func TestFormatFileFallback(t *testing.T) {
	for _, src := range []string{" \t\n", "-- name: GetUser :one\n", "select 1;;select 2;", "select 1 -- x\n;select 2;"} {
		got, err := sqlfmt.FormatFile([]byte(src), nil)
		require.NoError(t, err)
		require.Equal(t, src, string(got))
	}
}

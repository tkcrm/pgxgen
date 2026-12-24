package sqlfmt_test

import (
	"testing"

	pg "github.com/sqlc-dev/oliphant"
	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/sqlfmt/lexer"
)

func TestFormatFileSQLAfterBlockComment(t *testing.T) {
	for _, tc := range []struct {
		name      string
		dialect   lexer.Dialect
		src, want string
	}{
		{
			"closing line", lexer.DialectPostgreSQL,
			"/* doc\n */ SELECT 1; SELECT 2;",
			"/* doc\n */\nSELECT\n  1;\n\nSELECT\n  2;\n",
		},
		{
			"adjacent statements", lexer.DialectSQLite,
			"select 1;/* a;\n b *//* c */select 2;/* tail */",
			"SELECT\n  1;\n\n/* a;\n b */\n/* c */\nSELECT\n  2;\n\n/* tail */\n",
		},
		{
			"sqlc annotations", lexer.DialectPostgreSQL,
			"-- name: First :one\n/* doc\n */select 1;-- first result\n-- name: Second :one\nselect 2;-- tail",
			"-- name: First :one\n/* doc\n */\nSELECT\n  1;\n\n-- first result\n-- name: Second :one\nSELECT\n  2;\n\n-- tail\n",
		},
		{
			"nested", lexer.DialectPostgreSQL,
			"/* a\n /* b */ c; */select 1;select 2;",
			"/* a\n /* b */ c; */\nSELECT\n  1;\n\nSELECT\n  2;\n",
		},
		{
			"comment with its own delimiter", lexer.DialectMySQL,
			"/* doc */ /* note */;select 1;select 2;/* tail */ /* end */",
			"/* doc */ /* note */;\n\nSELECT\n  1;\n\nSELECT\n  2;\n\n/* tail */ /* end */\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := formatTwice(t, tc.src, tc.dialect)
			require.Equal(t, tc.want, got)
			// Check the parsed statements independently of the formatter's lexer.
			tree, err := pg.Parse(got)
			require.NoError(t, err)
			require.Len(t, tree.Stmts, 2)
			for i, stmt := range tree.Stmts {
				fields := stmt.Stmt.GetSelectStmt().GetTargetList()
				require.Len(t, fields, 1)
				value := fields[0].GetResTarget().GetVal().GetAConst().GetIval()
				require.Equal(t, int32(i+1), value.GetIval())
			}
		})
	}
}

func TestFormatFileCommentOnlySpans(t *testing.T) {
	for _, tc := range []struct {
		name    string
		dialect lexer.Dialect
		src     string
	}{
		{"annotation", lexer.DialectPostgreSQL, "-- name: Standalone :exec\n"},
		{"multiple comments", lexer.DialectSQLite, "/* first */   /* second */ -- ending\n"},
		{"hash comment", lexer.DialectMySQL, "/* first */   # ending;\n"},
		{"unterminated nested comment", lexer.DialectPostgreSQL, "select 1; /* one\n /* nested */ select 2;"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.src, formatTwice(t, tc.src, tc.dialect))
		})
	}
}

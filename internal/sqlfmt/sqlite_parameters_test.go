package sqlfmt_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/sqlfmt/lexer"
)

func TestFormatSQLiteParameters(t *testing.T) {
	for _, parameter := range []string{":name", ":sElEcT", ":Имя", "@Suffix", "$Where", ":user$id", "$item::key(a;b)"} {
		t.Run(parameter, func(t *testing.T) {
			tokens, err := lexer.Tokenize(parameter, lexer.DialectSQLite)
			require.NoError(t, err)
			require.Equal(t, []lexer.Token{{Type: lexer.IDENT, Value: parameter}, {Type: lexer.EOF, Value: "EOF"}}, tokens)
			require.Equal(t, "SELECT\n  "+parameter+";\n", formatTwice(t, "select "+parameter+";", lexer.DialectSQLite))
		})
	}
}

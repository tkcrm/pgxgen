package lexer

import (
	"bufio"
	"fmt"
	"strings"
)

// Walk visits raw token boundaries, including comments and excluding whitespace.
// Use byte offsets instead of Token.Value because scan normalizes some tokens.
// Unlike TokenizeFile, Walk accepts adjacent PostgreSQL string literals.
func Walk(sql string, dialect Dialect, visit func(kind TokenType, start, end int) error) error {
	src := strings.NewReader(sql)
	t := tokenizer{r: bufio.NewReader(src), dialect: dialect}
	start := 0
	for {
		tok, err := t.scan()
		if err != nil {
			return fmt.Errorf("line %d: %w", 1+strings.Count(sql[:start], "\n"), err)
		}
		end := len(sql) - src.Len() - t.r.Buffered()
		switch tok.Type {
		case EOF:
			return nil
		case WHITESPACE, NEWLINE, TAB:
		default:
			if err := visit(tok.Type, start, end); err != nil {
				return err
			}
		}
		start = end
	}
}

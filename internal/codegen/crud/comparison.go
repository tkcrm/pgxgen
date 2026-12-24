package crud

import (
	"regexp"
	"slices"
	"strings"

	"github.com/tkcrm/pgxgen/internal/sqlfmt/lexer"
)

var postgresComparison = regexp.MustCompile(`^(?:!?~|@[>@?]|\?|&&|\^@)`)

// Older configurations can supply a comparison as the entire value.
// Match complete words so identifiers such as glob_pattern remain values.
func (id identifiers) isComparison(value string) bool {
	// The formatting lexer splits some PostgreSQL operators, e.g. @>.
	if id.dialect == "postgresql" && postgresComparison.MatchString(strings.TrimSpace(value)) {
		return true
	}
	tokens, err := lexer.Tokenize(value, lexer.Dialect(id.dialect))
	if err != nil {
		return false
	}
	tokens = slices.DeleteFunc(tokens, func(t lexer.Token) bool { return t.Type == lexer.COMMENT || t.Type == lexer.EOF })
	if len(tokens) == 0 {
		return false
	}
	first := tokens[0].Value
	if strings.ContainsAny(first[:1], "=<>") || strings.HasPrefix(first, "!=") {
		return true
	}
	if strings.EqualFold(first, "ISNULL") || strings.EqualFold(first, "NOTNULL") {
		return id.dialect != "mysql"
	}
	if strings.EqualFold(first, "NOT") {
		tokens = tokens[1:]
		if id.dialect == "sqlite" && len(tokens) > 0 && strings.EqualFold(tokens[0].Value, "NULL") {
			return true
		}
	}
	// Formatting can keep placeholders and unary operators attached to a
	// word (LIKE?1, IS+1). Split them here only for comparison detection.
	if len(tokens) > 0 {
		word := tokens[0].Value
		if i := strings.IndexAny(word, "?+~!@"); i > 0 {
			tokens[0].Value = word[:i]
			tokens = slices.Insert(tokens, 1, lexer.Token{Type: lexer.IDENT, Value: word[i:]})
		}
	}
	if len(tokens) < 2 {
		return false
	}
	switch strings.ToUpper(tokens[0].Value) {
	case "IS", "IN", "BETWEEN":
		return true
	case "LIKE":
		return id.dialect != "sqlite" || !sqliteFunctionArgs(tokens[1:])
	case "GLOB", "MATCH", "REGEXP":
		return id.dialect == "sqlite" && !sqliteFunctionArgs(tokens[1:]) ||
			id.dialect == "mysql" && strings.EqualFold(tokens[0].Value, "REGEXP")
	case "RLIKE":
		return id.dialect == "mysql"
	case "SOUNDS":
		return id.dialect == "mysql" && strings.EqualFold(tokens[1].Value, "LIKE")
	case "MEMBER":
		return id.dialect == "mysql" && strings.EqualFold(tokens[1].Value, "OF")
	case "ILIKE", "OPERATOR":
		return id.dialect == "postgresql"
	case "SIMILAR":
		return id.dialect == "postgresql" && strings.EqualFold(tokens[1].Value, "TO")
	}
	return false
}

// SQLite allows both name GLOB ('a*') and glob('a*', name). A comma
// separating function arguments distinguishes the latter from a comparison.
func sqliteFunctionArgs(tokens []lexer.Token) bool {
	if tokens[0].Type != lexer.STARTPARENTHESIS {
		return false
	}
	depth := 0
	for _, token := range tokens {
		switch token.Type {
		case lexer.STARTPARENTHESIS:
			depth++
		case lexer.ENDPARENTHESIS:
			depth--
			if depth == 0 {
				return false
			}
		case lexer.COMMA:
			if depth == 1 {
				return true
			}
		}
	}
	return false
}

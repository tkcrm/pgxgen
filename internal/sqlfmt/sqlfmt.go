package sqlfmt

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tkcrm/pgxgen/internal/sqlfmt/formatters"
	"github.com/tkcrm/pgxgen/internal/sqlfmt/lexer"
	"github.com/tkcrm/pgxgen/internal/sqlfmt/parser"
)

// Format formats a single SQL statement using the given options.
func Format(sql string, options *formatters.Options) (string, error) {
	if options == nil {
		options = formatters.DefaultOptions()
	}

	// Tokenize SQL query string
	tokens, errTokenize := lexer.Tokenize(sql, options.Dialect)
	if errTokenize != nil {
		return "", fmt.Errorf("tokenization error: %w", errTokenize)
	}

	// Format the delimiter separately to keep it attached to the last clause.
	parseTokens := tokens
	terminated := len(tokens) > 1 && tokens[len(tokens)-2].Type == lexer.SEMICOLON
	if terminated {
		parseTokens = slices.Delete(slices.Clone(tokens), len(tokens)-2, len(tokens)-1)
	}

	// Parse tokens and group them into a sequence of query segments
	tokensParsed, errParse := parser.Parse(parseTokens, options)
	if errParse != nil {
		return "", fmt.Errorf("parse error: %w", errParse)
	}

	// Format parsed tokens into prettified and uniformly formatted SQL string
	var buf bytes.Buffer
	for i, tokenParsed := range tokensParsed {
		if err := tokenParsed.Format(&buf, tokensParsed, i); err != nil {
			return "", err
		}
	}

	// Get formatted SQL string
	sqlFormatted := strings.Trim(buf.String(), "\n")

	// Add left spacing if desired
	if options.Padding != "" {
		sqlFormatted = addPadding(sqlFormatted, options.Padding)
	}

	if terminated {
		sqlFormatted += ";"
	}
	if !sameTokens(tokens, sqlFormatted, options.Dialect) {
		return "", errors.New("formatted result does not match input semantically")
	}

	return sqlFormatted, nil
}

// FormatFile formats a SQL file containing multiple statements separated by semicolons.
// It preserves comments between statements and returns the formatted file content.
func FormatFile(src []byte, options *formatters.Options) ([]byte, error) {
	if options == nil {
		options = formatters.DefaultOptions()
	}

	content := string(src)
	tokens, separators, err := lexer.TokenizeFile(content, options.Dialect)
	if err != nil || len(tokens) == 1 {
		return src, nil //nolint:nilerr // Preserve the original bytes when statement boundaries are ambiguous.
	}

	var buf bytes.Buffer
	start := 0
	for _, end := range append(separators, len(content)) {
		stmt := strings.TrimSpace(content[start:end])
		start = end + 1
		if stmt == "" {
			continue
		}
		if buf.Len() != 0 {
			buf.WriteString("\n\n")
		}
		if isCommentOnly(stmt) {
			buf.WriteString(stmt)
			continue
		}
		formatted, err := Format(stmt, options)
		if err != nil {
			// Unsupported syntax such as a PL/pgSQL block.
			formatted = stmt
		}
		buf.WriteString(formatted)
		if end < len(content) {
			buf.WriteByte(';')
		}
	}
	buf.WriteByte('\n')

	// Recheck the assembled file: a semicolon can disappear into a line
	// comment even when the individual statements formatted successfully.
	if !sameTokens(tokens, buf.String(), options.Dialect) {
		return src, nil
	}
	return buf.Bytes(), nil
}

// isCommentOnly checks if the string contains only comments (no SQL statements).
func isCommentOnly(s string) bool {
	inBlock := false
	lines := strings.SplitSeq(s, "\n")
	for line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}

		// Inside a block comment — check for closing
		if inBlock {
			if strings.Contains(trimmed, "*/") {
				inBlock = false
			}
			continue
		}

		// Single-line comments
		if strings.HasPrefix(trimmed, "--") || strings.HasPrefix(trimmed, "//") {
			continue
		}

		// Block comment start
		if strings.HasPrefix(trimmed, "/*") {
			if !strings.Contains(trimmed, "*/") {
				inBlock = true
				continue
			}
			// Block comment on single line — check if there's content after */
			afterClose := trimmed[strings.Index(trimmed, "*/")+2:]
			if strings.TrimSpace(afterClose) == "" {
				continue
			}
			return false
		}

		return false
	}
	return true
}

// CompareSemantic compares significant PostgreSQL tokens, including comments.
func CompareSemantic(sql, formattedSQL string) bool {
	tokens, err := lexer.Tokenize(sql, lexer.DialectPostgreSQL)
	return err == nil && sameTokens(tokens, formattedSQL, lexer.DialectPostgreSQL)
}

func sameTokens(before []lexer.Token, formatted string, dialect lexer.Dialect) bool {
	after, err := lexer.Tokenize(formatted, dialect)
	return err == nil && slices.Equal(before, after)
}

// addPadding adds desired left-side padding to each line of the string
func addPadding(s string, leftPadding string) string {
	var result []string
	scanner := bufio.NewScanner(strings.NewReader(s))
	for scanner.Scan() {
		result = append(result, fmt.Sprintf("%s%s", leftPadding, scanner.Text()))
	}
	return strings.Join(result, "\n")
}

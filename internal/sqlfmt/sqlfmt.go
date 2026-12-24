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
		// Top-level comments have their own segments. A preceding line
		// comment must not absorb another comment or a sqlc annotation.
		if token, ok := tokenParsed.(*formatters.Token); ok && token.Type == lexer.COMMENT && i > 0 {
			buf.WriteString(options.Newline)
		}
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
// It keeps unsupported statements intact and preserves the original bytes if
// statement boundaries are uncertain.
func FormatFile(src []byte, options *formatters.Options) ([]byte, error) {
	return formatFile(src, options, false)
}

// FormatFileStrict returns the original bytes and an error if any part of a
// file cannot be formatted safely.
func FormatFileStrict(src []byte, options *formatters.Options) ([]byte, error) {
	return formatFile(src, options, true)
}

func formatFile(src []byte, options *formatters.Options, strict bool) ([]byte, error) {
	if options == nil {
		options = formatters.DefaultOptions()
	}

	content := string(src)
	tokens, ends, err := lexer.TokenizeFile(content, options.Dialect)
	if err != nil && strict {
		return src, fmt.Errorf("cannot tokenize SQL: %w", err)
	}
	if err != nil || len(tokens) == 1 {
		return src, nil //nolint:nilerr // Preserve the original bytes when statement boundaries are ambiguous.
	}

	var buf bytes.Buffer
	// Each semicolon token has a byte offset. Use EOF for the final span.
	ends = append(ends, len(content))
	start, firstToken, statement := 0, 0, 0
	for i, token := range tokens {
		if token.Type != lexer.SEMICOLON && token.Type != lexer.EOF {
			continue
		}
		end := ends[0]
		ends = ends[1:]
		stmt := strings.TrimSpace(content[start:end])
		span := tokens[firstToken:i]
		start, firstToken = end+1, i+1
		if stmt == "" {
			continue
		}
		if buf.Len() != 0 {
			buf.WriteString("\n\n")
		}
		if !isCommentOnly(span) {
			statement++
			if formatted, err := Format(stmt, options); err == nil {
				stmt = formatted
			} else if strict {
				return src, fmt.Errorf("unsupported SQL statement %d: %w", statement, err)
			}
		}
		buf.WriteString(stmt)
		if end < len(content) {
			buf.WriteByte(';')
		}
	}
	buf.WriteByte('\n')

	// Recheck the assembled file: a semicolon can disappear into a line
	// comment even when the individual statements formatted successfully.
	if !sameTokens(tokens, buf.String(), options.Dialect) {
		if strict {
			return src, errors.New("cannot safely preserve SQL tokens or statement boundaries")
		}
		return src, nil
	}
	return buf.Bytes(), nil
}

func isCommentOnly(tokens []lexer.Token) bool {
	for _, token := range tokens {
		if token.Type != lexer.COMMENT && token.Type != lexer.EOF {
			return false
		}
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

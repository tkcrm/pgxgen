package sqlparser

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	pg "github.com/sqlc-dev/oliphant"
	"github.com/tkcrm/pgxgen/internal/sqlfmt/lexer"
)

var (
	gooseMarker    = regexp.MustCompile(`(?i)--[ \t]*\+[ \t]*goose`)
	malformedGoose = regexp.MustCompile(`(?i)^-{2,}[+ \t]*goose[ \t]+(?:up|down|statementbegin|statementend)\b`)
)

// ReadMigration returns the forward SQL and whether this file needs a private
// input for sqlc. Preserve offsets by leaving all bytes before Down in place.
func ReadMigration(path, engine string) (string, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false, fmt.Errorf("read %s: %w", path, err)
	}
	sql := string(data)
	if !strings.Contains(sql, "+") || !gooseMarker.MatchString(sql) {
		return sql, false, nil
	}
	forward, stage, err := gooseUp(sql, lexer.Dialect(engine))
	if err != nil {
		return "", false, fmt.Errorf("parse %s: %w", path, err)
	}
	return forward, stage, nil
}

func gooseUp(sql string, dialect lexer.Dialect) (string, bool, error) {
	var up, down, begin, noTx int
	var hasSQL bool
	line, previous := 1, 0
	err := WalkMigration(sql, dialect, func(kind lexer.TokenType, start, end int) error {
		if kind != lexer.COMMENT {
			hasSQL = true
			return nil
		}
		comment := sql[start:end]
		loc := gooseMarker.FindStringIndex(comment)
		directiveLine := len(loc) > 0 && loc[0] == 0
		if !directiveLine && (up == 0 || !malformedGoose.MatchString(comment)) {
			return nil
		}
		line += strings.Count(sql[previous:start], "\n")
		previous = start
		prefix := sql[strings.LastIndexByte(sql[:start], '\n')+1 : start]
		marker := strings.TrimSpace(comment)
		if strings.TrimSpace(prefix) != "" || !strings.HasPrefix(marker, "-- +goose ") {
			return fmt.Errorf("line %d: expected a standalone -- +goose directive", line)
		}
		directive := strings.TrimSpace(strings.TrimPrefix(marker, "-- +goose "))
		switch directive {
		case "NO TRANSACTION":
			if noTx != 0 || hasSQL || up != 0 {
				return fmt.Errorf("line %d: +goose NO TRANSACTION must occur once before Up", line)
			}
			noTx = line
		case "Up":
			if up != 0 || hasSQL {
				return fmt.Errorf("line %d: expected one +goose Up before SQL", line)
			}
			up = line
		case "Down":
			if up == 0 || down != 0 || begin != 0 {
				return fmt.Errorf("line %d: +goose Down must follow Up outside a StatementBegin block", line)
			}
			down = start
		case "StatementBegin":
			if up == 0 || begin != 0 {
				return fmt.Errorf("line %d: unexpected +goose StatementBegin", line)
			}
			begin = line
		case "StatementEnd":
			if begin == 0 {
				return fmt.Errorf("line %d: +goose StatementEnd without StatementBegin", line)
			}
			begin = 0
		default:
			return fmt.Errorf("line %d: unsupported +goose directive %q", line, directive)
		}
		return nil
	})
	if err != nil {
		return "", false, err
	}
	if noTx != 0 && up == 0 {
		return "", false, fmt.Errorf("line %d: missing +goose Up", noTx)
	}
	if begin != 0 {
		return "", false, fmt.Errorf("line %d: +goose StatementBegin without StatementEnd", begin)
	}
	if down != 0 {
		sql = sql[:down]
	}
	return sql, up != 0, nil
}

// WalkMigration uses the dialect's SQL token boundaries. PostgreSQL's scanner
// groups strings separated by a newline into a single constant and applies
// the first segment's escaping rules to every continuation.
func WalkMigration(sql string, dialect lexer.Dialect, visit func(lexer.TokenType, int, int) error) error {
	if dialect != lexer.DialectPostgreSQL {
		return lexer.Walk(sql, dialect, visit)
	}
	scan, err := pg.Scan(sql)
	if err != nil {
		return postgresSyntaxError(sql, err)
	}
	for _, tok := range scan.Tokens {
		kind := lexer.IDENT
		switch tok.Token {
		case pg.Token_SQL_COMMENT, pg.Token_C_COMMENT:
			kind = lexer.COMMENT
		case pg.Token_SCONST:
			kind = lexer.STRING
		case pg.Token_ASCII_40:
			kind = lexer.STARTPARENTHESIS
		case pg.Token_ASCII_59:
			kind = lexer.SEMICOLON
		}
		if err := visit(kind, int(tok.Start), int(tok.End)); err != nil {
			return err
		}
	}
	return nil
}

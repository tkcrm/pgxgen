package sqlc

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/tkcrm/pgxgen/internal/sqlfmt/lexer"
	"github.com/tkcrm/pgxgen/internal/sqlparser"
)

// sqlc v1.32 stops at ANY line starting with this prefix, including lines
// inside SQL literals and block comments. Real rollback sections have already
// been removed. Preserve line numbers in the private compiler input.
var sqlcGooseDown = regexp.MustCompile(`(?im)^-- \+goose down`)

// All entries for one schema share the same sequence of migrations. Keep the
// original paths in the diagnostic snapshot, using scratch space only for the
// actual compiler invocation.
func (s *sqlcStage) prepareSchema(ctx context.Context, dir string, cfg *sqlcConfig) error {
	first := cfg.SQL[0]
	paths, err := sqlparser.ResolveSchemaFiles(resolveDir(dir, first.Schema))
	if err != nil {
		return err
	}
	// sqlc always joins schema paths to the worker config directory,
	// including absolute paths. Rebase the active copy only. On separate
	// volumes no relative path exists, so use the same staged migrations
	// as for Goose.
	var staged bool
	if s.checkDir != "" || filepath.IsAbs(first.Schema) {
		base, err := filepath.Abs(dir)
		if err != nil {
			return err
		}
		worker := base
		if s.checkDir != "" {
			worker = s.checkDir
		}
		if rel, err := filepath.Rel(worker, resolveDir(base, first.Schema)); err == nil {
			cfg.SQL = slices.Clone(cfg.SQL)
			for i := range cfg.SQL {
				cfg.SQL[i].Schema = rel
			}
		} else {
			staged = true
		}
	}
	contents := make([]string, len(paths))
	for i, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		sql, goose, err := sqlparser.ReadMigration(path, first.Engine)
		if err != nil {
			return err
		}
		if goose || strings.Contains(sql, "+") && sqlcGooseDown.MatchString(sql) {
			sql, err = compilerInput(sql, lexer.Dialect(first.Engine))
			if err != nil {
				return fmt.Errorf("prepare sqlc schema %s: %w", path, err)
			}
			staged = true
		}
		contents[i] = sql
	}
	if !staged {
		return nil
	}
	if s.root.Path == "" {
		if err := s.open(dir); err != nil {
			return err
		}
	}
	folder := filepath.Join(s.root.Path, "schema")
	if err := os.Mkdir(folder, 0o700); err != nil {
		return err
	}
	for i, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		data := []byte(contents[i])
		// sqlc ignores dotfiles and requires a lowercase .sql suffix. Prefix
		// every copy with its source index to preserve the resolved order.
		name := fmt.Sprintf("%09d-%s", i+1, filepath.Base(path))
		if !strings.HasSuffix(name, ".sql") || strings.HasSuffix(name, ".down.sql") {
			name += ".sql"
		}
		if len(name) > 255 {
			name = fmt.Sprintf("%09d.sql", i+1)
		}
		if err := os.WriteFile(filepath.Join(folder, name), data, 0o600); err != nil {
			return fmt.Errorf("stage schema %s: %w", path, err)
		}
	}
	cfg.SQL = slices.Clone(cfg.SQL)
	for i := range cfg.SQL {
		cfg.SQL[i].Schema = filepath.Join(s.inputRoot, "schema")
	}
	return nil
}

// Work only in the compiler's private copy. A marker inside a name or enum
// label is unsafe to edit as that value can appear in generated Go.
func compilerInput(sql string, dialect lexer.Dialect) (string, error) {
	if !sqlcGooseDown.MatchString(sql) && dialect != lexer.DialectMySQL {
		return sql, nil
	}
	var out strings.Builder
	var first, prev string
	last := 0
	err := sqlparser.WalkMigration(sql, dialect, func(kind lexer.TokenType, start, end int) error {
		raw := sql[start:end]
		if !strings.Contains(raw, "\n") {
			if kind != lexer.COMMENT && kind != lexer.STARTPARENTHESIS {
				prev = strings.ToUpper(raw)
				if first == "" {
					first = prev
				}
				if kind == lexer.SEMICOLON {
					first = ""
				}
			}
			return nil
		}
		marker := sqlcGooseDown.FindStringIndex(raw)
		if marker == nil && (dialect != lexer.DialectMySQL || kind != lexer.STRING) {
			return nil
		}
		var value string
		literal := kind == lexer.STRING && (prev == "DEFAULT" || first == "INSERT" || first == "SELECT")
		switch {
		case kind == lexer.COMMENT && strings.HasPrefix(raw, "/*"):
			value = sqlcGooseDown.ReplaceAllStringFunc(raw, func(m string) string { return "--  " + m[4:] })
		case literal && dialect == lexer.DialectMySQL && !strings.Contains(raw, "\\\n") && !strings.Contains(raw, "\\\r"):
			// TiDB renders raw multiline strings as hex in Stmt.Text(). sqlc
			// cannot locate that text. Use MySQL string escapes and pad after
			// the literal to keep the next statement on the original line.
			value = strings.NewReplacer("\r", "\\r", "\n", "\\n").Replace(raw) + strings.Repeat("\n", strings.Count(raw, "\n"))
		case literal && dialect == lexer.DialectPostgreSQL && strings.HasPrefix(raw, "'"):
			// pg.Scan includes every newline-separated continuation in this
			// token. E syntax applies to the whole group, so escape each slash.
			value = " E" + escapeDash(strings.ReplaceAll(raw, "\\", "\\\\"))
		case literal && strings.HasPrefix(raw, "'") && dialect == lexer.DialectSQLite:
			// Start a second literal after the newline, preserving both the
			// value and source line. Only use || where it is concatenation.
			value = "(" + sqlcGooseDown.ReplaceAllStringFunc(raw, func(m string) string { return "' || '" + m }) + ")"
		case literal && dialect == lexer.DialectPostgreSQL && len(raw) >= 2 && strings.EqualFold(raw[:2], "E'"):
			value = escapeDash(raw)
		case kind == lexer.STRING && dialect == lexer.DialectPostgreSQL && strings.HasPrefix(raw, "$") && (literal || prev == "DO" || prev == "AS"):
			// A dollar-quoted body has no escape syntax. Encode it as an
			// equivalent escape string, including the leading dash.
			tag := 2 + strings.IndexByte(raw[1:], '$')
			body := strings.NewReplacer("\\", "\\\\", "'", "''").Replace(raw[tag : len(raw)-tag])
			value = " E'" + escapeDash(body) + "'"
		default:
			if marker == nil {
				return nil
			}
			return fmt.Errorf("line %d: embedded sqlc cannot safely read a literal +goose Down marker here", 1+strings.Count(sql[:start+marker[0]], "\n"))
		}
		out.WriteString(sql[last:start])
		out.WriteString(value)
		last = end
		return nil
	})
	if err != nil {
		return "", err
	}
	if last == 0 {
		return sql, nil
	}
	out.WriteString(sql[last:])
	return out.String(), nil
}

func escapeDash(body string) string {
	return sqlcGooseDown.ReplaceAllStringFunc(body, func(m string) string { return "\\x2d" + m[1:] })
}

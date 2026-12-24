package crud

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	mysql "github.com/pingcap/tidb/pkg/parser"
	pg "github.com/sqlc-dev/oliphant"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/sqlparser/sqliteparser"
)

// Leave existing lower-case identifiers alone when the dialect accepts them.
var bareIdentifier = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

var mysqlReserved = sync.OnceValue(func() map[string]bool {
	words := make(map[string]bool)
	for _, kw := range mysql.Keywords {
		if kw.Reserved {
			words[strings.ToLower(kw.Word)] = true
		}
	}
	return words
})

var sqliteKeywords = sync.OnceValue(func() map[string]bool {
	sqliteparser.SQLiteLexerInit()
	words := make(map[string]bool)
	// The SQLite lexer names its keyword tokens SELECT_, ORDER_, etc.
	for _, token := range sqliteparser.SQLiteLexerLexerStaticData.SymbolicNames {
		if word, ok := strings.CutSuffix(token, "_"); ok {
			words[strings.ToLower(word)] = true
		}
	}
	return words
})

type identifiers struct {
	dialect  string
	table    config.TableKeyParts
	columns  []string
	unquoted map[string]bool
}

func (id identifiers) reserved(name string) bool {
	switch id.dialect {
	case "mysql":
		return mysqlReserved()[name]
	case "sqlite":
		return sqliteKeywords()[name]
	default:
		scan, err := pg.Scan(name)
		if err != nil || len(scan.Tokens) != 1 {
			return true
		}
		kind := scan.Tokens[0].KeywordKind
		return kind == pg.KeywordKind_RESERVED_KEYWORD || kind == pg.KeywordKind_TYPE_FUNC_NAME_KEYWORD
	}
}

func (id identifiers) quote(name string) string {
	if name == "" || (bareIdentifier.MatchString(name) && !id.reserved(name)) {
		return name
	}
	q := `"`
	if id.dialect == "mysql" {
		q = "`"
	}
	return q + strings.ReplaceAll(name, q, q+q) + q
}

func (id identifiers) quoteColumn(name string) string {
	name = id.column(name)
	if id.unquoted[name] {
		return name
	}
	return id.quote(name)
}

func (id identifiers) qualifiedColumn(parts []string) string {
	if len(parts) > 1 && parts[len(parts)-1] == "*" {
		return id.qualified(parts[:len(parts)-1]) + ".*"
	}
	name := id.quoteColumn(parts[len(parts)-1])
	if len(parts) == 1 {
		return name
	}
	return id.qualified(parts[:len(parts)-1]) + "." + name
}

func (id identifiers) qualified(parts []string) string {
	for i, part := range parts {
		parts[i] = id.quote(part)
	}
	return strings.Join(parts, ".")
}

// MySQL resolves column names without regard to case. Preserve the schema
// spelling even when the configuration uses the historic lower-case form.
func (id identifiers) column(name string) string {
	if id.dialect == "mysql" {
		for _, col := range id.columns {
			if strings.EqualFold(name, col) {
				return col
			}
		}
	}
	return name
}

func (id identifiers) hasColumn(name string) bool {
	return slices.Contains(id.columns, id.column(name))
}

func (id identifiers) tableParts() []string {
	if id.table.Schema != "" {
		return []string{id.table.Schema, id.table.Table}
	}
	return []string{id.table.Table}
}

// Recognize the configured table before splitting a reference. Schema and
// column names can themselves contain dots, quotes or punctuation.
func (id identifiers) referenceParts(value string) []string {
	if id.hasColumn(value) {
		return []string{id.column(value)}
	}
	if id.table.Table != "" {
		parts := id.tableParts()
		col, ok := strings.CutPrefix(value, id.table.SQLTableName()+".")
		if !ok && id.table.Schema != "" {
			parts = []string{id.table.Table}
			col, ok = strings.CutPrefix(value, id.table.Table+".")
		}
		if ok && (col == "*" || id.hasColumn(col) || simpleReference.MatchString(col)) {
			return append(parts, id.column(col))
		}
	}
	if id.dialect == "mysql" {
		if prefix, col, ok := strings.CutLast(value, "."); ok {
			value = prefix + "." + id.column(col)
		}
	}
	if ref, star := strings.CutSuffix(value, ".*"); star {
		if parts := ColumnReference(ref, nil); parts != nil {
			return append(parts, "*")
		}
	}
	return ColumnReference(value, id.columns)
}

func (id identifiers) referenceName(value string) string {
	if id.hasColumn(value) {
		return value
	}
	return strings.TrimSpace(value)
}

func (id identifiers) reference(value string) string {
	name := id.referenceName(value)
	if parts := id.referenceParts(name); parts != nil {
		return strings.Replace(value, name, id.qualifiedColumn(parts), 1)
	}
	return value
}

// RETURNING can be a column list or arbitrary SQL. If the list contains an
// expression, preserve the entire fragment, including commas inside literals.
func (id identifiers) projection(value string) string {
	if value == "" || value == "*" {
		return value
	}
	if slices.Contains(id.columns, value) {
		return id.quoteColumn(value)
	}
	items := strings.Split(value, ",")
	for i, item := range items {
		name := strings.TrimSpace(item)
		if name == "*" {
			continue
		}
		parts := id.referenceParts(name)
		if parts == nil {
			return value
		}
		rendered := id.qualifiedColumn(parts)
		items[i] = strings.Replace(item, name, rendered, 1)
	}
	return strings.Join(items, ",")
}

func (id identifiers) mysqlWriteOptions(skip []string, values map[string]string) ([]string, map[string]string, error) {
	if len(skip)+len(values) == 0 {
		return skip, values, nil
	}
	skipped := make([]string, len(skip))
	for i, col := range skip {
		skipped[i] = id.column(col)
	}
	fixed := make(map[string]string, len(values))
	for col, value := range values {
		name := id.column(col)
		if _, exists := fixed[name]; exists {
			return nil, nil, fmt.Errorf("multiple column_values for MySQL column %q", name)
		}
		fixed[name] = value
	}
	return skipped, fixed, nil
}

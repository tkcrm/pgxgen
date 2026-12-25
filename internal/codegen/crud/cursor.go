package crud

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

// cursorPage extends a find statement with an exclusive continuation.
// Copy the placeholder position after the filters so each page numbers
// its own LIMIT independently, preserving explicit PostgreSQL parameters.
func (g *Generator) cursorPage(table string, m *config.MethodConfig, id identifiers, first *TemplateData, params *statementParams) (*TemplateData, error) {
	if m.Limit || m.Order != nil {
		return nil, errors.New("cannot combine cursor with limit: true (OFFSET) or order")
	}
	direction := cmp.Or(m.Cursor.Direction, "DESC")
	if direction != "ASC" && direction != "DESC" {
		return nil, errors.New("direction must be ASC or DESC")
	}
	columns, err := g.cursorColumns(table, id, m.Cursor.Columns)
	if err != nil {
		return nil, err
	}
	order := make([]string, len(columns))
	for i, col := range columns {
		order[i] = col + " " + direction
	}
	first.OrderClause = "ORDER BY " + strings.Join(order, ", ")
	next := *params
	first.LimitClause = "LIMIT " + params.next()
	after := *first
	after.MethodName += "After"
	if after.WhereClause == "" {
		after.WhereClause = "WHERE "
	} else {
		after.WhereClause += " AND "
	}
	after.WhereClause += cursorPredicate(columns, direction, &next)
	after.LimitClause = "LIMIT " + next.next()
	return &after, nil
}

func (g *Generator) cursorColumns(table string, id identifiers, columns []string) ([]string, error) {
	if len(columns) == 0 {
		return nil, errors.New("columns must be a non-empty list")
	}
	if g.catalog == nil || g.table == nil {
		return nil, errors.New("requires a declared primary key")
	}
	keys, err := g.catalog.PrimaryKeyColumns(table)
	if err != nil {
		return nil, err
	}
	// Use the catalog directly, independent of the order of the columns passed to the template.
	byName := make(map[string]*catalog.Column, len(g.table.Columns))
	for _, col := range g.table.Columns {
		byName[cmp.Or(col.OriginalName, col.Name)] = col
	}
	names := make([]string, 0, len(columns))
	for i, column := range columns {
		name := id.column(column)
		col, ok := byName[name]
		switch {
		case !ok:
			return nil, fmt.Errorf("columns[%d] %q not found", i, column)
		case slices.Contains(names, name):
			return nil, fmt.Errorf("columns[%d] duplicate column %q", i, column)
		case col.IsNullable():
			return nil, fmt.Errorf("columns[%d] %q is nullable", i, column)
		case id.dialect == "sqlite":
			if err := ValidateSQLiteKey(col); err != nil {
				return nil, fmt.Errorf("columns[%d] %w", i, err)
			}
		}
		names = append(names, name)
	}
	start := len(names) - len(keys)
	if start < 0 || !slices.Equal(names[start:], keys) {
		return nil, fmt.Errorf("columns must end with the declared primary key %v in order", keys)
	}
	for i, name := range names {
		names[i] = id.quoteColumn(name)
	}
	return names, nil
}

func sqliteBaseType(typ string) string {
	base, _, _ := strings.Cut(typ, "(")
	return strings.ToUpper(strings.Trim(base, " []`'\""))
}

// ValidateSQLiteKey guards inferred keys and cursor values. A driver can
// read distinct stored keys as the same Go value and bind the wrong row
// on the next query. A Go override cannot guarantee canonical storage.
func ValidateSQLiteKey(col *catalog.Column) error {
	base := sqliteBaseType(col.Type)
	switch {
	case base == "NUMERIC" || strings.HasPrefix(base, "DECIMAL"):
		return fmt.Errorf("column %q uses SQLite %s, which can lose precision in float64. Use INTEGER for whole numbers", col.Name, col.Type)
	case base == "DATE" || base == "DATETIME" || base == "TIMESTAMP":
		return fmt.Errorf("column %q uses SQLite %s, which may lose precision or formatting on round trip, use INTEGER epoch values or fixed-width TEXT", col.Name, col.Type)
	case base == "BOOL" || base == "BOOLEAN":
		return fmt.Errorf("column %q uses SQLite %s, which can map distinct keys to the same boolean. Use INTEGER with 0 or 1", col.Name, col.Type)
	}
	return nil
}

// sqlc can infer the wrong types or omit arguments for row comparisons.
// Expand (a,b,c) > (x,y,z) as a > x OR (a = x AND (b > y OR ...)).
// Each non-final key has two '?' arguments or one repeated PostgreSQL $n.
func cursorPredicate(columns []string, direction string, params *statementParams) string {
	op := "<"
	if direction == "ASC" {
		op = ">"
	}
	var sql strings.Builder
	last := len(columns) - 1
	for _, col := range columns[:last] {
		arg := params.next()
		fmt.Fprintf(&sql, "(%s %s %s OR (%s = %s AND ", col, op, arg, col, arg)
	}
	fmt.Fprintf(&sql, "%s %s %s", columns[last], op, params.next())
	sql.WriteString(strings.Repeat("))", last))
	return sql.String()
}

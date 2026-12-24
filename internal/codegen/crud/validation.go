package crud

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/tkcrm/pgxgen/internal/codegen/naming"
	"github.com/tkcrm/pgxgen/internal/config"
)

// ValidateMethods checks effective settings before rendering templates.
// Reuse template data construction for method support and placeholder checks.
func (g *Generator) ValidateMethods(key, schema string, table config.TableConfig, defaults *config.CrudDefaultsConfig, columns []string) error {
	parts := config.ParseTableKey(key)
	names := make(naming.Scope)
	refs := tableReferences{schema: schema, table: parts.Table, columns: columns}
	for _, name := range slices.Sorted(maps.Keys(table.Crud.Methods)) {
		m := table.Crud.Methods[name]
		if m == nil {
			m = &config.MethodConfig{}
		}
		if err := refs.validateColumns(m); err != nil {
			return fmt.Errorf("crud.methods.%s.%w", name, err)
		}
		data, _, err := g.buildTemplateData(parts.SQLTableName(), parts.GoName(), name, m, table, defaults, columns)
		if err != nil {
			return fmt.Errorf("crud.methods.%s: %w", name, err)
		}
		if name == "update" && len(data.Columns) == 0 {
			_, custom, err := g.customTemplate("update")
			if err != nil {
				return fmt.Errorf("crud.methods.update: %w", err)
			}
			if !custom {
				return errors.New("crud.methods.update.skip_columns leaves an empty SET clause")
			}
		}
		if err := refs.validateReturning(data.Returning); err != nil {
			return fmt.Errorf("crud.methods.%s.returning: %w", name, err)
		}
		if err := names.Declare(data.MethodName, key+"."+name); err != nil {
			return fmt.Errorf("crud.methods.%s.name: %w", name, err)
		}
	}
	return nil
}

type tableReferences struct {
	schema, table string
	columns       []string
}

func (r tableReferences) validateColumns(m *config.MethodConfig) error {
	for i, col := range m.SkipColumns {
		if !slices.Contains(r.columns, col) {
			return fmt.Errorf("skip_columns[%d] %q not found", i, col)
		}
	}
	for _, col := range slices.Sorted(maps.Keys(m.ColumnValues)) {
		if !slices.Contains(r.columns, col) {
			return fmt.Errorf("column_values key %q not found", col)
		}
		if strings.TrimSpace(m.ColumnValues[col]) == "" {
			return fmt.Errorf("column_values.%s cannot be blank", col)
		}
	}
	for _, col := range slices.Sorted(maps.Keys(m.Where)) {
		if err := r.validateReference(col); err != nil {
			return fmt.Errorf("where %w", err)
		}
	}
	if order := m.Order; order != nil {
		if err := r.validateReference(order.By); err != nil {
			return fmt.Errorf("order.by %w", err)
		}
		if dir := strings.ToUpper(order.GetDirection()); dir != "ASC" && dir != "DESC" {
			return errors.New("order.direction must be ASC or DESC")
		}
	}
	return nil
}

func (r tableReferences) validateReference(expr string) error {
	if slices.Contains(r.columns, expr) {
		return nil
	}
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return errors.New("cannot be blank")
	}
	return r.checkReference(expr, ColumnReference(expr, r.columns))
}

func (r tableReferences) checkReference(expr string, ref []string) error {
	n := len(ref)
	if n == 0 {
		return nil
	}
	if (n >= 2 && ref[n-2] != r.table) || (n == 3 && ref[0] != r.schema) {
		return fmt.Errorf("column %q does not refer to table %q", expr, r.table)
	}
	if !slices.Contains(r.columns, ref[n-1]) {
		return fmt.Errorf("column %q not found", expr)
	}
	return nil
}

// Only validate a list consisting entirely of column references. Commas can
// also occur inside SQL functions, strings and other expressions.
func (r tableReferences) validateReturning(value string) error {
	if value == "" || slices.Contains(r.columns, value) {
		return nil
	}
	var invalid error
	for part := range strings.SplitSeq(value, ",") {
		part = strings.TrimSpace(part)
		if part == "*" {
			continue
		}
		if part == "" {
			return errors.New("empty column")
		}
		ref := ColumnReference(part, r.columns)
		if len(ref) == 0 {
			return nil
		}
		if invalid == nil {
			invalid = r.checkReference(part, ref)
		}
	}
	return invalid
}

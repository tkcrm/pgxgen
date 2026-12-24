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

// ValidateTableColumns checks the structural columns used across targets.
func (g *Generator) ValidateTableColumns(t config.TableConfig, columns []string) error {
	id := identifiers{dialect: g.eng.Name(), columns: columns}
	if _, err := id.primaryColumns(t); err != nil {
		return err
	}
	if t.PrimaryColumn != "" && !id.hasColumn(t.PrimaryColumn) {
		return fmt.Errorf("primary_column %q not found", t.PrimaryColumn)
	}
	if t.SoftDelete != nil && !id.hasColumn(t.SoftDelete.Column) {
		return fmt.Errorf("soft_delete.column %q not found", t.SoftDelete.Column)
	}
	return nil
}

// Method is the resolved input to a single CRUD template.
type Method struct {
	Key, Template string
	Data          *TemplateData
}

// ValidateMethods checks effective settings before rendering templates.
func (g *Generator) ValidateMethods(key, schema string, table config.TableConfig, defaults *config.CrudDefaultsConfig, columns []string) error {
	_, err := g.PrepareMethods(key, schema, table, defaults, columns)
	return err
}

// PrepareMethods builds and validates the exact data rendering will use.
func (g *Generator) PrepareMethods(key, schema string, table config.TableConfig, defaults *config.CrudDefaultsConfig, columns []string) ([]Method, error) {
	var methods []Method
	parts := config.ParseTableKey(key)
	names := make(naming.Scope)
	refs := identifiers{dialect: g.eng.Name(), columns: columns, table: config.TableKeyParts{Schema: schema, Table: parts.Table}}
	for _, name := range slices.Sorted(maps.Keys(table.Crud.Methods)) {
		m := table.Crud.Methods[name]
		if m == nil {
			m = &config.MethodConfig{}
		}
		if err := refs.validateColumns(m); err != nil {
			return nil, fmt.Errorf("crud.methods.%s.%w", name, err)
		}
		prepared, err := g.buildMethods(parts.SQLTableName(), parts.GoName(), name, m, table, defaults, columns)
		if err != nil {
			return nil, fmt.Errorf("crud.methods.%s: %w", name, err)
		}
		data := prepared[0].Data
		if len(data.Columns) == 0 && (name == "update" || name == "batch_create") {
			_, custom, err := g.customTemplate(name)
			if err != nil {
				return nil, fmt.Errorf("crud.methods.%s: %w", name, err)
			}
			if !custom {
				infer, skipDefaults := table.WriteColumnOptions(defaults)
				if infer || name == "batch_create" && skipDefaults {
					return nil, fmt.Errorf("crud.methods.%s: no writable columns remain after inference and skip_columns", name)
				}
				if name == "batch_create" {
					return nil, errors.New("crud.methods.batch_create: no columns remain after skip_columns and column_values")
				}
				if len(table.PrimaryColumns) > 0 {
					return nil, errors.New("crud.methods.update: primary_columns and skip_columns leave an empty SET clause")
				}
				return nil, errors.New("crud.methods.update.skip_columns leaves an empty SET clause")
			}
		}
		if data.Returning != "" {
			// Validate the configured names before dialect-specific quoting.
			if err := refs.validateReturning(m.Returning); err != nil {
				return nil, fmt.Errorf("crud.methods.%s.returning: %w", name, err)
			}
		}
		for _, method := range prepared {
			if err := names.Declare(method.Data.MethodName, key+"."+name); err != nil {
				return nil, fmt.Errorf("crud.methods.%s.name: %w", name, err)
			}
		}
		methods = append(methods, prepared...)
	}
	return methods, nil
}

func (r identifiers) validateColumns(m *config.MethodConfig) error {
	for i, col := range m.SkipColumns {
		if !r.hasColumn(col) {
			return fmt.Errorf("skip_columns[%d] %q not found", i, col)
		}
	}
	for _, col := range slices.Sorted(maps.Keys(m.ColumnValues)) {
		if !r.hasColumn(col) {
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

func (r identifiers) validateReference(expr string) error {
	if r.hasColumn(expr) {
		return nil
	}
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return errors.New("cannot be blank")
	}
	return r.checkReference(expr, r.referenceParts(expr))
}

func (r identifiers) checkReference(expr string, ref []string) error {
	n := len(ref)
	if n == 0 {
		return nil
	}
	if (n >= 2 && ref[n-2] != r.table.Table) || (n == 3 && ref[0] != r.table.Schema) {
		return fmt.Errorf("column %q does not refer to table %q", expr, r.table.Table)
	}
	if n > 1 && ref[n-1] == "*" {
		return nil
	}
	if !r.hasColumn(ref[n-1]) {
		return fmt.Errorf("column %q not found", expr)
	}
	return nil
}

// Only validate a list consisting entirely of column references. Commas can
// also occur inside SQL functions, strings and other expressions.
func (r identifiers) validateReturning(value string) error {
	if value == "" || r.hasColumn(value) {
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
		ref := r.referenceParts(part)
		if len(ref) == 0 {
			return nil
		}
		if invalid == nil {
			invalid = r.checkReference(part, ref)
		}
	}
	return invalid
}

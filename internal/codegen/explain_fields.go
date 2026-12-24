package codegen

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"slices"
	"strings"

	"github.com/tkcrm/pgxgen/internal/codegen/crud"
	"github.com/tkcrm/pgxgen/internal/codegen/models"
	"github.com/tkcrm/pgxgen/internal/codegen/naming"
	"github.com/tkcrm/pgxgen/internal/config"
)

func (r *explanation) method(method crud.Method) {
	key, name := r.settings.Key, method.Key
	m := r.table.Crud.Methods[name]
	if m == nil {
		m = &config.MethodConfig{}
	}
	raw := r.table.Crud.DeclaredMethod(name)
	base := "tables." + key + ".crud.methods." + name
	source := func(field string, explicit bool) string {
		if explicit {
			return base + "." + field
		}
		return "defaults.crud.methods." + name + "." + field
	}
	from := "generated name"
	if m.Name != "" {
		from = source("name", raw.Name != "")
	} else if d := r.in.schema.Defaults; d != nil && d.Crud != nil && d.Crud.ExcludeTableName {
		from = "defaults.crud.exclude_table_name"
	} else if lookup := crud.MethodTableKey(name, config.ParseTableKey(key).GoName()); r.in.schema.Renames()[lookup] != "" {
		from = "sqlc.overrides.rename." + lookup
	}
	var cursor string
	if m.Cursor != nil {
		cursor = source("cursor", raw.Cursor != nil)
		if method.CursorAfter {
			from += " + After via " + cursor
		}
	}
	data := method.Data
	custom := method.CustomPath != ""
	if custom {
		r.printf("\n%s [custom template: %s]\n", name, r.path(method.CustomPath))
		r.printf("  input MethodName = %s [%s]\n", data.MethodName, from)
	} else {
		r.printf("\n%s -> %s [%s]\n", name, data.MethodName, from)
	}
	detail := func(format string, args ...any) {
		if custom {
			format = "input " + format
		}
		r.printf("  "+format+"\n", args...)
	}
	var defaults *config.CrudDefaultsConfig
	if d := r.in.schema.Defaults; d != nil {
		defaults = d.Crud
	}
	infer, skipDefaults := r.table.WriteColumnOptions(defaults)
	writeOption := func(option string, enabled bool, explicit *bool, excluded []string) {
		if !enabled && explicit == nil {
			return
		}
		from := "defaults.crud." + option
		if explicit != nil {
			from = "tables." + key + "." + option
		}
		detail("%s %t [%s]", option, enabled, from)
		if len(excluded) > 0 {
			detail("excluded [%s] [%s]", strings.Join(excluded, ", "), option)
		}
	}
	insert := name == "create" || name == "batch_create"
	if insert || name == "update" {
		writeOption("infer_write_columns", infer, r.table.InferWriteColumns, data.InferredSkips)
	}
	if insert {
		writeOption("skip_default_columns", skipDefaults, r.table.SkipDefaultColumns, data.DefaultSkips)
	}
	if m.SkipColumns != nil {
		detail("skip_columns [%s] [%s]", strings.Join(m.SkipColumns, ", "), source("skip_columns", raw.SkipColumns != nil))
	}
	if name == "update" && len(data.PrimaryColumns) > 0 && !infer {
		if custom {
			detail("PrimaryColumns = %v [primary key]", data.PrimaryColumns)
		} else {
			detail("excluded from SET %v [primary key]", data.PrimaryColumns)
		}
	}
	for _, col := range slices.Sorted(maps.Keys(m.ColumnValues)) {
		detail("column_values.%s = %s [%s]", col, m.ColumnValues[col], source("column_values", raw.ColumnValues != nil))
	}
	if m.Returning != "" {
		detail("returning %s [%s]", cmp.Or(data.Returning, "unsupported"), source("returning", raw.Returning != ""))
	}
	if m.AllowAllRows != nil {
		detail("allow_all_rows %t [%s.allow_all_rows]", *m.AllowAllRows, base)
	}
	var filters []string
	if data.UsesWhere {
		filters = append(filters, source("where", raw.Where != nil))
	}
	if len(m.WhereAdditional) > 0 {
		filters = append(filters, source("where_additional", raw.WhereAdditional != nil))
	}
	if name == "get" || name == "update" || name == "delete" {
		if len(data.PrimaryColumns) > 0 || data.PrimaryColumn != "" {
			filters = append(filters, "key")
		}
	}
	if method.CursorAfter {
		filters = append(filters, cursor)
	}
	if data.SoftDeleteWhere {
		filters = append(filters, "soft delete")
	}
	if where := data.ReadWhere(); where != "" {
		if custom {
			where = "ReadWhere = " + where
		}
		detail("%s [%s]", where, strings.Join(filters, ", "))
	}
	if data.OrderClause != "" {
		detail("%s [%s]", data.OrderClause, cmp.Or(cursor, source("order", raw.Order != nil)))
	}
	if data.LimitClause != "" {
		detail("%s [%s]", data.LimitClause, cmp.Or(cursor, source("limit", raw.Limit)))
	}
}

// Read the actual emitted fields, including local sqlc models. The two
// generators have different type maps, especially for nullable columns.
func (r *explanation) columns(path string) error {
	s, t := r.in.schema, r.source
	var defaults *config.SqlcDefaultsConfig
	var overrides *config.SqlcOverridesConfig
	if s.Sqlc != nil {
		defaults = s.Sqlc.Defaults
		if raw := s.Sqlc.Overrides; raw != nil && s.Models != nil {
			copy := *raw
			copy.Columns = raw.QualifiedColumns(r.in.catalog.DefaultSchema)
			overrides = &copy
		}
	}
	key := models.ModelKey(t.Name, t.Schema, r.in.catalog.DefaultSchema, defaults)
	renames := naming.Renames(s.Renames())
	modelName := renames.Resolve(key)
	var fields []string
	if s.Models != nil && slices.Contains(s.Models.SkipTables, t.Name) {
		r.WriteString("Model  skipped [models.skip_tables]\n")
	} else if path != "" {
		pkg, values, err := modelFields(r.files[path], path, modelName)
		if err != nil {
			return err
		}
		if len(values) != len(t.Columns) {
			return fmt.Errorf("%s: model %s has %d fields for %d columns", path, modelName, len(values), len(t.Columns))
		}
		fields = values
		r.printf("Model  %s.%s in %s", pkg, modelName, path)
		if s.Models != nil {
			r.WriteString(" [models.package_name, models.output_dir]")
			if s.Models.OutputFileName != "" {
				r.WriteString(" [models.output_file_name]")
			}
		}
		if defaults != nil && defaults.EmitExactTableNames {
			r.WriteString(" [sqlc.defaults.emit_exact_table_names]")
		}
		if renames[key] != "" {
			r.printf(" [sqlc.overrides.rename.%s]", key)
		}
		r.WriteByte('\n')
	}
	table := t.Name
	if namespace := cmp.Or(t.Schema, r.in.catalog.DefaultSchema); namespace != "" {
		table = namespace + "." + table
	}
	r.WriteString("\nColumns\n")
	for i, col := range t.Columns {
		r.printf("  %s %s", cmp.Or(col.OriginalName, col.Name), cmp.Or(col.FullType, col.Type))
		if !col.IsNullable() {
			r.WriteString(" NOT NULL")
		}
		if fields != nil {
			source := "sqlc"
			if s.Models != nil {
				source = models.TypeSource(s.Models, table, col, overrides)
			}
			r.printf(" -> %s [%s]", fields[i], source)
			if len(models.TagOverrides(table, col, overrides)) > 0 {
				r.WriteString(" [sqlc.overrides.columns.go_struct_tag]")
			}
			if key := cmp.Or(col.SQLCName, col.Name); renames[key] != "" {
				r.printf(" [sqlc.overrides.rename.%s]", key)
			}
		}
		r.WriteByte('\n')
	}
	if fields != nil && s.Models == nil && s.Sqlc != nil {
		r.sqlcInputs(s.Sqlc.Overrides)
	}
	return nil
}

// sqlc resolves its own overrides, including wildcard columns and dialect-
// specific db_type names. The emitted model does not record which rule won.
func (r *explanation) sqlcInputs(overrides *config.SqlcOverridesConfig) {
	if overrides == nil || len(overrides.Types)+len(overrides.Columns) == 0 {
		return
	}
	r.WriteString("\nsqlc override inputs (schema-wide)\n")
	for i, rule := range overrides.Types {
		r.printf("  sqlc.overrides.types[%d] db_type=%q nullable=%t go_type=%v\n", i, rule.DbType, rule.Nullable, rule.GoType)
	}
	for i, rule := range overrides.Columns {
		r.printf("  sqlc.overrides.columns[%d] column=%q", i, rule.Column)
		if rule.GoType != nil {
			r.printf(" go_type=%v", rule.GoType)
		}
		if rule.GoStructTag != "" {
			r.printf(" go_struct_tag=%q", rule.GoStructTag)
		}
		r.WriteByte('\n')
	}
}

func modelFields(data []byte, path, name string) (string, []string, error) {
	if len(data) == 0 {
		return "", nil, fmt.Errorf("missing generated model file %q", path)
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, data, parser.SkipObjectResolution)
	if err != nil {
		return "", nil, err
	}
	for _, decl := range file.Decls {
		group, ok := decl.(*ast.GenDecl)
		if !ok || group.Tok != token.TYPE {
			continue
		}
		for _, spec := range group.Specs {
			typ := spec.(*ast.TypeSpec)
			row, ok := typ.Type.(*ast.StructType)
			if !ok || typ.Name.Name != name {
				continue
			}
			var fields []string
			for _, f := range row.Fields.List {
				if len(f.Names) != 1 {
					return "", nil, fmt.Errorf("%s: unexpected field in model %s", path, name)
				}
				start, end := fset.Position(f.Type.Pos()).Offset, fset.Position(f.Type.End()).Offset
				field := f.Names[0].Name + " " + string(data[start:end])
				if f.Tag != nil {
					field += " " + f.Tag.Value
				}
				fields = append(fields, field)
			}
			return file.Name.Name, fields, nil
		}
	}
	return "", nil, fmt.Errorf("%s: no generated model %q", path, name)
}

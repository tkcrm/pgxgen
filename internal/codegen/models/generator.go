package models

import (
	"bytes"
	"cmp"
	"fmt"
	"go/format"
	"maps"
	"path"
	"reflect"
	"slices"
	"strings"

	"github.com/tkcrm/pgxgen/internal/codegen/naming"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
	"github.com/tkcrm/pgxgen/internal/sqlparser/typemap"
)

// Generate renders models from the same parsed schema used for CRUD and constants.
func Generate(schema *config.SchemaConfig, cat *catalog.Catalog) ([]byte, error) {
	mapper, err := typemap.NewTypeMapper(schema.Engine)
	if err != nil {
		return nil, fmt.Errorf("create type mapper: %w", err)
	}

	cfg := schema.Models
	opts := typemap.Options{
		SqlPackage:          cmp.Or(cfg.SqlPackage, "pgx/v5"),
		EmitPointersForNull: cfg.EmitPointersForNull,
		DefaultSchema:       cat.DefaultSchema,
	}
	var overrides *config.SqlcOverridesConfig
	var defaults *config.SqlcDefaultsConfig
	if schema.Sqlc != nil {
		overrides = schema.Sqlc.Overrides
		defaults = schema.Sqlc.Defaults
		if schema.Engine == "sqlite" && len(schema.Tables) > 0 {
			if err := checkSQLiteViews(cat, cfg, naming.Renames(schema.Renames())); err != nil {
				return nil, err
			}
		}
	}
	return renderModels(cfg, cat, mapper, opts, overrides, defaults)
}

// sqlc retains the original column names of an existing SQLite view, while
// SQLite itself updates the view definition when a base column is renamed.
func checkSQLiteViews(cat *catalog.Catalog, cfg *config.ModelsConfig, renames naming.Renames) error {
	for _, schema := range cat.Schemas {
		for _, view := range schema.Views {
			if slices.Contains(cfg.SkipTables, view.Name) {
				continue
			}
			for i, old := range view.SQLCColumns {
				if i < len(view.Columns) {
					col := view.Columns[i]
					if renames.Resolve(old) == renames.Resolve(cmp.Or(col.SQLCName, col.Name)) {
						continue
					}
				}
				return fmt.Errorf("SQLite view %q: sqlc still expects column %q in shared models; use DROP VIEW and CREATE VIEW after RENAME COLUMN in the migration", view.Name, old)
			}
		}
	}
	return nil
}

func renderModels(
	cfg *config.ModelsConfig,
	cat *catalog.Catalog,
	mapper typemap.TypeMapper,
	mapOpts typemap.Options,
	sqlcOverrides *config.SqlcOverridesConfig,
	sqlcDefaults *config.SqlcDefaultsConfig,
) ([]byte, error) {
	raw, err := renderModelsRaw(cfg, cat, mapper, mapOpts, sqlcOverrides, sqlcDefaults)
	if err != nil {
		return nil, err
	}

	// format.Source is fast (~1ms), goimports is slow (~2-3s).
	// We resolve imports ourselves in renderModelsRaw, so format.Source is enough.
	result, err := format.Source(raw)
	if err != nil {
		return nil, fmt.Errorf("format code: %w", err)
	}

	return result, nil
}

// renderModelsRaw generates Go source without formatting.
func renderModelsRaw(
	cfg *config.ModelsConfig,
	cat *catalog.Catalog,
	mapper typemap.TypeMapper,
	mapOpts typemap.Options,
	sqlcOverrides *config.SqlcOverridesConfig,
	sqlcDefaults *config.SqlcDefaultsConfig,
) ([]byte, error) {
	var renames naming.Renames
	if sqlcOverrides != nil {
		renames = sqlcOverrides.Rename
		resolved := *sqlcOverrides
		resolved.Columns = sqlcOverrides.QualifiedColumns(cat.DefaultSchema)
		sqlcOverrides = &resolved
	}
	modelName := func(name, schema string) string {
		return renames.Resolve(ModelKey(name, schema, cat.DefaultSchema, sqlcDefaults))
	}

	skipped, err := skippedEnums(cfg.SkipEnums, cat)
	if err != nil {
		return nil, err
	}
	if len(skipped) != 0 {
		mapOpts.UsedEnumTypes = make(map[*catalog.Enum][]string)
	}
	mapOpts.EnumNames = make(map[*catalog.Enum]string)
	enumKeys := make(map[*catalog.Enum]string)
	var enums, declarations []*catalog.Enum
	var tables, views []model
	for _, schema := range cat.Schemas {
		for _, e := range schema.Enums {
			// Handwritten enum types still participate in field type resolution.
			key := naming.Qualified(e.Name, schema.Name, cat.DefaultSchema)
			mapOpts.EnumNames[e] = renames.Resolve(key)
			enums = append(enums, e)
			if skipped[e] {
				continue
			}
			enumKeys[e] = key
			declarations = append(declarations, e)
		}
		prefix := cmp.Or(schema.Name, cat.DefaultSchema)
		if prefix != "" {
			prefix += "."
		}
		for _, t := range schema.Tables {
			if !slices.Contains(cfg.SkipTables, t.Name) {
				tables = append(tables, model{prefix + t.Name, modelName(t.Name, schema.Name), t.Comment, t.Columns})
			}
		}
		for _, v := range schema.Views {
			if !slices.Contains(cfg.SkipTables, v.Name) {
				views = append(views, model{prefix + v.Name, modelName(v.Name, schema.Name), v.Comment, v.Columns})
			}
		}
	}

	// Keep catalog order for type resolution when multiple schemas define the same enum.
	slices.SortFunc(declarations, func(a, b *catalog.Enum) int {
		return cmp.Compare(mapOpts.EnumNames[a], mapOpts.EnumNames[b])
	})
	byName := func(a, b model) int { return cmp.Compare(a.goName, b.goName) }
	slices.SortFunc(tables, byName)
	slices.SortFunc(views, byName)

	var body bytes.Buffer
	names := make(naming.Scope)
	imports := &modelImports{driver: mapOpts.SqlPackage, names: names, byPath: make(map[string]packageImport)}
	for _, e := range declarations {
		name := mapOpts.EnumNames[e]
		if err := renderEnum(&body, names, renames, enumKeys[e], name, e); err != nil {
			return nil, err
		}
		// sqlc also references nullable variants in query results (e.g. outer joins).
		if !slices.Contains(cfg.CustomTypes, "Null"+name) {
			if err := names.Declare("Null"+name, "nullable "+e.Name); err != nil {
				return nil, err
			}
			if err := imports.add("sql", "database/sql", false); err != nil {
				return nil, err
			}
			fmt.Fprintf(&body, "type Null%s = sql.Null[%s]\n\n", name, name)
		}
	}
	for _, m := range append(tables, views...) {
		if err := names.DeclareExported(m.goName, m.table); err != nil {
			return nil, err
		}
		if err := m.render(&body, imports, cfg, mapper, enums, mapOpts, sqlcOverrides, sqlcDefaults, renames); err != nil {
			return nil, err
		}
	}

	// Only fields that still use a handwritten enum after overrides need
	// its name. Check both model declarations and package aliases.
	for _, e := range enums {
		if !skipped[e] {
			continue
		}
		for _, name := range mapOpts.UsedEnumTypes[e] {
			if err := names.DeclareExported(name, e.Schema+"."+e.Name); err != nil {
				return nil, fmt.Errorf("models.skip_enums: %w", err)
			}
		}
	}

	// Build final output with imports
	var buf bytes.Buffer
	buf.WriteString("// Code generated by pgxgen. DO NOT EDIT.\n")
	fmt.Fprintf(&buf, "package %s\n\n", cfg.PackageName)

	if len(imports.byPath) > 0 {
		buf.WriteString("import (\n")
		// Sort imports for deterministic output
		sortedImports := slices.Sorted(maps.Keys(imports.byPath))
		for _, imp := range sortedImports {
			if pkg := imports.byPath[imp]; pkg.alias {
				fmt.Fprintf(&buf, "\t%s %q\n", pkg.qualifier, imp)
			} else {
				fmt.Fprintf(&buf, "\t%q\n", imp)
			}
		}
		buf.WriteString(")\n\n")
	}

	buf.Write(body.Bytes())

	return buf.Bytes(), nil
}

// A bare name matches every schema. An entry such as shop.status can
// also mean a literal enum name containing a dot.
func skippedEnums(keys []string, cat *catalog.Catalog) (map[*catalog.Enum]bool, error) {
	skipped := make(map[*catalog.Enum]bool)
	for _, key := range keys {
		var matched, alternative string
		for _, schema := range cat.Schemas {
			for _, e := range schema.Enums {
				qualified := schema.Name + "." + e.Name
				var other string
				switch key {
				case e.Name:
					other = qualified
				case qualified:
					other = e.Name
				default:
					continue
				}
				if matched != "" && matched != e.Name {
					return nil, fmt.Errorf("ambiguous models.skip_enums entry %q: use %q or %q (bare names match all schemas)", key, alternative, other)
				}
				matched, alternative = e.Name, other
				skipped[e] = true
			}
		}
	}
	return skipped, nil
}

func renderEnum(buf *bytes.Buffer, names naming.Scope, renames naming.Renames, key, typeName string, enum *catalog.Enum) error {
	if err := names.DeclareExported(typeName, key); err != nil {
		return err
	}
	fmt.Fprintf(buf, "type %s string\n\n", typeName)
	values := renames.EnumValues(key, enum.Values)
	if len(values) > 0 {
		buf.WriteString("const (\n")
		for i, val := range enum.Values {
			name := values[i]
			if err := names.Declare(name, enum.Name+"."+val); err != nil {
				return err
			}
			fmt.Fprintf(buf, "\t%s %s = %q\n", name, typeName, val)
		}
		buf.WriteString(")\n\n")
	}
	fmt.Fprintf(buf, "func (e %s) Valid() bool {\n", typeName)
	if len(values) > 0 {
		fmt.Fprintf(buf, "\tswitch e {\n\tcase %s:\n\t\treturn true\n\t}\n", strings.Join(values, ",\n\t\t"))
	}
	buf.WriteString("\treturn false\n}\n\n")
	return nil
}

type model struct {
	table   string
	goName  string
	comment string
	columns []*catalog.Column
}

func (m model) writeDoc(buf *bytes.Buffer) {
	if m.comment == "" {
		return
	}
	comment := strings.ReplaceAll(m.comment, "\r\n", "\n")
	comment = strings.ReplaceAll(comment, "\r", "\n")
	fmt.Fprintf(buf, "// %s %s\n", m.goName, strings.ReplaceAll(comment, "\n", "\n// "))
}

func (m model) render(
	buf *bytes.Buffer,
	imports *modelImports,
	cfg *config.ModelsConfig,
	mapper typemap.TypeMapper,
	enums []*catalog.Enum,
	mapOpts typemap.Options,
	sqlcOverrides *config.SqlcOverridesConfig,
	sqlcDefaults *config.SqlcDefaultsConfig,
	renames naming.Renames,
) error {
	m.writeDoc(buf)
	fmt.Fprintf(buf, "type %s struct {\n", m.goName)

	fields := make(naming.Scope, len(m.columns))
	for _, col := range m.columns {
		fieldName := renames.Resolve(cmp.Or(col.SQLCName, col.Name))
		if err := fields.DeclareExported(fieldName, m.table+"."+col.Name); err != nil {
			return err
		}
		typ := resolveType(cfg, m.table, col, mapper, enums, mapOpts, sqlcOverrides)
		fieldType, err := typ.resolve(imports)
		if err != nil {
			return fmt.Errorf("resolve type for %s.%s: %w", m.table, col.Name, err)
		}
		tags := buildTags(cfg, m.table, col, sqlcOverrides, sqlcDefaults)

		tagStr := ""
		if len(tags) > 0 {
			tagStr = fmt.Sprintf(" %#q", strings.Join(tags, " "))
		}

		fmt.Fprintf(buf, "\t%s %s%s\n", fieldName, fieldType, tagStr)
	}

	if cfg.IncludeStructComments {
		fmt.Fprintf(buf, "} // @name %s\n\n", m.goName)
	} else {
		buf.WriteString("}\n\n")
	}
	return nil
}

// resolveType checks sqlc overrides → models type_overrides → default typemap.
func resolveType(
	cfg *config.ModelsConfig,
	tableName string,
	col *catalog.Column,
	mapper typemap.TypeMapper,
	enums []*catalog.Enum,
	mapOpts typemap.Options,
	sqlcOverrides *config.SqlcOverridesConfig,
) fieldType {
	typ, source := typeOverride(cfg, tableName, col, sqlcOverrides)
	if source == columnOverride {
		return typ
	}
	if typ.name == "" {
		typ.name = mapper.GoType(col, enums, mapOpts)
	}
	if col.IsArray && !strings.HasPrefix(typ.name, "[]") {
		typ.slice = true
	}
	return typ
}

const columnOverride = "sqlc.overrides.columns"

// TypeSource identifies the shared model override selected by resolveType.
// Pass the same qualified column list used for rendering.
func TypeSource(cfg *config.ModelsConfig, table string, col *catalog.Column, overrides *config.SqlcOverridesConfig) string {
	_, source := typeOverride(cfg, table, col, overrides)
	return source
}

func typeOverride(cfg *config.ModelsConfig, tableName string, col *catalog.Column, sqlcOverrides *config.SqlcOverridesConfig) (fieldType, string) {
	colType := normalizeDbType(col.Type)
	if sqlcOverrides != nil {
		columnKey := tableName + "." + col.Name
		for _, co := range sqlcOverrides.Columns {
			if co.Column == columnKey && co.GoType != nil {
				return sqlcFieldType(co.GoType), columnOverride
			}
		}
		for _, to := range sqlcOverrides.Types {
			if normalizeDbType(to.DbType) == colType && to.Nullable == !col.NotNull {
				if typ := sqlcFieldType(to.GoType); typ.name != "" {
					return typ, "sqlc.overrides.types"
				}
				break
			}
		}
	}
	if cfg == nil {
		return fieldType{}, "sqlc"
	}
	for _, override := range cfg.TypeOverrides {
		if normalizeDbType(override.SqlType) == colType {
			return fieldType{name: override.GoType, importPath: override.Import}, "models.type_overrides"
		}
	}
	return fieldType{}, "engine mapping"
}

// SQLiteFloatOverride checks both shared fields and sqlc query types. sqlc
// compares db_type exactly and supports wildcards in column overrides.
// Shared models use normalized type names and exact column names.
func SQLiteFloatOverride(s *config.SchemaConfig, table *catalog.Table, col *catalog.Column) string {
	var overrides config.SqlcOverridesConfig
	if s.Sqlc != nil && s.Sqlc.Overrides != nil {
		overrides = *s.Sqlc.Overrides
	}
	schema := cmp.Or(table.Schema, "main")
	if s.Models != nil {
		overrides.Columns = overrides.QualifiedColumns("main")
		if !slices.Contains(s.Models.SkipTables, table.Name) {
			typ, _ := typeOverride(s.Models, schema+"."+table.Name, col, &overrides)
			if name := typ.floatName(); name != "" {
				return name
			}
		}
	}
	for _, o := range overrides.Columns {
		if o.GoType != nil && sqliteColumnMatches(o.Column, schema, table.Name, cmp.Or(col.SQLCName, col.Name)) {
			return sqlcFieldType(o.GoType).floatName()
		}
	}
	for _, o := range overrides.Types {
		if o.DbType == col.Type && o.Nullable == !col.NotNull {
			return sqlcFieldType(o.GoType).floatName()
		}
	}
	return ""
}

func (t fieldType) floatName() string {
	if t.slice || t.importPath != "" && t.importPath != "database/sql" {
		return ""
	}
	name := strings.TrimLeft(strings.Join(strings.Fields(t.name), ""), "*")
	if t.importPath == "database/sql" {
		name = "sql." + strings.TrimPrefix(name, cmp.Or(t.qualifier, "sql")+".")
	} else if suffix, ok := strings.CutPrefix(name, "database/sql."); ok {
		name = "sql." + suffix
	}
	switch name {
	case "float32", "float64", "sql.NullFloat64", "sql.Null[float32]", "sql.Null[float64]":
		return name
	}
	return ""
}

func sqliteColumnMatches(pattern, schema, table, column string) bool {
	parts := strings.Split(pattern, ".")
	target := []string{"", schema, table, column}
	if len(parts) == 2 && schema != "main" || len(parts) < 2 || len(parts) > len(target) {
		return false
	}
	for i, part := range parts {
		// sqlc treats brackets literally and matches * and ? per component.
		part = strings.ReplaceAll(part, "[", `\[`)
		if ok, _ := path.Match(part, target[len(target)-len(parts)+i]); !ok {
			return false
		}
	}
	return true
}

// ModelKey applies the schema prefix and inflection before an explicit rename.
func ModelKey(name, schema, defaultSchema string, defaults *config.SqlcDefaultsConfig) string {
	key := naming.Qualified(name, schema, defaultSchema)
	if defaults == nil || !defaults.EmitExactTableNames {
		return naming.Singular(key)
	}
	return key
}

// normalizeDbType strips the pg_catalog. prefix and lowercases for consistent matching.
func normalizeDbType(t string) string {
	t = strings.ToLower(t)
	t = strings.TrimPrefix(t, "pg_catalog.")
	return t
}

// TagOverrides returns all column tags applied to this shared model field.
func TagOverrides(table string, col *catalog.Column, overrides *config.SqlcOverridesConfig) []string {
	var tags []string
	if overrides != nil {
		key := table + "." + col.Name
		for _, co := range overrides.Columns {
			if co.Column == key && co.GoStructTag != "" {
				tags = append(tags, co.GoStructTag)
			}
		}
	}
	return tags
}

// buildTags builds struct tags for a column.
// emitDb/emitJson from sqlcDefaults are used as fallback if models config doesn't set them.
func buildTags(cfg *config.ModelsConfig, tableName string, col *catalog.Column, sqlcOverrides *config.SqlcOverridesConfig, sqlcDefaults *config.SqlcDefaultsConfig) []string {
	var tags []string

	emitDb := cfg.EmitDbTags
	emitJson := cfg.EmitJsonTags
	// Fallback to sqlc defaults if models config doesn't set them
	if sqlcDefaults != nil {
		if !emitDb && sqlcDefaults.EmitDbTags {
			emitDb = true
		}
		if !emitJson && sqlcDefaults.EmitJsonTags {
			emitJson = true
		}
	}

	// A column-specific tag replaces the corresponding generated tag.
	extra := TagOverrides(tableName, col, sqlcOverrides)
	for _, value := range extra {
		tag := reflect.StructTag(value)
		if _, ok := tag.Lookup("db"); ok {
			emitDb = false
		}
		if _, ok := tag.Lookup("json"); ok {
			emitJson = false
		}
	}

	if emitDb {
		tags = append(tags, fmt.Sprintf("db:%q", col.Name))
	}
	if emitJson {
		tags = append(tags, fmt.Sprintf("json:%q", col.Name))
	}
	tags = append(tags, extra...)

	// Custom tags from config
	for _, ct := range cfg.CustomTags {
		if col.NotNull && ct.Format != "" {
			tags = append(tags, fmt.Sprintf("%s:%q", ct.Name, ct.Format))
		}
	}

	return tags
}

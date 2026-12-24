package models

import (
	"bytes"
	"cmp"
	"fmt"
	"go/format"
	"maps"
	"path"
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
	}
	modelName := func(name, schema string) string {
		key := naming.Qualified(name, schema, cat.DefaultSchema)
		if sqlcDefaults == nil || !sqlcDefaults.EmitExactTableNames {
			key = naming.Singular(key)
		}
		return renames.Resolve(key)
	}

	mapOpts.EnumNames = make(map[*catalog.Enum]string)
	enumKeys := make(map[*catalog.Enum]string)
	var enums []*catalog.Enum
	var tables, views []model
	for _, schema := range cat.Schemas {
		for _, e := range schema.Enums {
			if !slices.Contains(cfg.SkipEnums, e.Name) {
				key := naming.Qualified(e.Name, schema.Name, cat.DefaultSchema)
				enumKeys[e] = key
				mapOpts.EnumNames[e] = renames.Resolve(key)
				enums = append(enums, e)
			}
		}
		for _, t := range schema.Tables {
			if !slices.Contains(cfg.SkipTables, t.Name) {
				tables = append(tables, model{t.Name, modelName(t.Name, schema.Name), t.Comment, t.Columns})
			}
		}
		for _, v := range schema.Views {
			if !slices.Contains(cfg.SkipTables, v.Name) {
				views = append(views, model{v.Name, modelName(v.Name, schema.Name), v.Comment, v.Columns})
			}
		}
	}

	// Keep catalog order for type resolution when multiple schemas define the same enum.
	sortedEnums := slices.Clone(enums)
	slices.SortFunc(sortedEnums, func(a, b *catalog.Enum) int {
		return cmp.Compare(mapOpts.EnumNames[a], mapOpts.EnumNames[b])
	})
	byName := func(a, b model) int { return cmp.Compare(a.goName, b.goName) }
	slices.SortFunc(tables, byName)
	slices.SortFunc(views, byName)

	var body bytes.Buffer
	names := make(naming.Scope)
	for _, e := range sortedEnums {
		name := mapOpts.EnumNames[e]
		if err := renderEnum(&body, names, renames, enumKeys[e], name, e); err != nil {
			return nil, err
		}
		// sqlc also references nullable variants in query results (e.g. outer joins).
		if !slices.Contains(cfg.CustomTypes, "Null"+name) {
			if err := names.Declare("Null"+name, "nullable "+e.Name); err != nil {
				return nil, err
			}
			fmt.Fprintf(&body, "type Null%s = sql.Null[%s]\n\n", name, name)
		}
	}
	for _, m := range append(tables, views...) {
		if err := names.DeclareExported(m.goName, m.table); err != nil {
			return nil, err
		}
		if err := m.render(&body, cfg, mapper, enums, mapOpts, sqlcOverrides, sqlcDefaults, renames); err != nil {
			return nil, err
		}
	}

	// Collect imports from the rendered body
	importsNeeded := collectImports(body.String(), mapOpts.SqlPackage, sqlcOverrides)

	// Build final output with imports
	var buf bytes.Buffer
	buf.WriteString("// Code generated by pgxgen. DO NOT EDIT.\n")
	fmt.Fprintf(&buf, "package %s\n\n", cfg.PackageName)

	if len(importsNeeded) > 0 {
		buf.WriteString("import (\n")
		// Sort imports for deterministic output
		sortedImports := slices.Sorted(maps.Keys(importsNeeded))
		for _, imp := range sortedImports {
			fmt.Fprintf(&buf, "\t%q\n", imp)
		}
		buf.WriteString(")\n\n")
	}

	buf.Write(body.Bytes())

	return buf.Bytes(), nil
}

// knownTypeImports maps Go type prefixes/names to their import paths.
var knownTypeImports = map[string]string{
	"time.":   "time",
	"sql.":    "database/sql",
	"uuid.":   "github.com/google/uuid",
	"pgtype.": "github.com/jackc/pgx/v5/pgtype",
	"netip.":  "net/netip",
	"net.":    "net",
	"json.":   "encoding/json",
	"pqtype.": "github.com/sqlc-dev/pqtype",
}

// collectImports scans rendered Go code for type references and returns needed imports.
func collectImports(code, sqlPackage string, sqlcOverrides *config.SqlcOverridesConfig) map[string]struct{} {
	imports := make(map[string]struct{})

	// Check known types
	for prefix, importPath := range knownTypeImports {
		if strings.Contains(code, prefix) {
			if prefix == "pgtype." && sqlPackage == "pgx/v4" {
				importPath = "github.com/jackc/pgtype"
			}
			imports[importPath] = struct{}{}
		}
	}

	// Check sqlc type overrides with import paths
	if sqlcOverrides != nil {
		for _, to := range sqlcOverrides.Types {
			goType := extractGoType(to.GoType)
			if strings.Contains(code, goType) {
				if imp := extractImportPath(to.GoType); imp != "" {
					imports[imp] = struct{}{}
				}
			}
		}
		for _, co := range sqlcOverrides.Columns {
			if co.GoType != nil {
				goType := extractGoType(co.GoType)
				if strings.Contains(code, goType) {
					if imp := extractImportPath(co.GoType); imp != "" {
						imports[imp] = struct{}{}
					}
				}
			}
		}
	}

	return imports
}

// extractImportPath gets the import path from a go_type value.
func extractImportPath(v any) string {
	switch t := v.(type) {
	case string:
		// "github.com/google/uuid.UUID" → "github.com/google/uuid"
		if prefix, _, ok := strings.CutLast(t, "."); ok {
			return prefix
		}
	case map[string]any:
		if imp, ok := t["import"].(string); ok {
			return imp
		}
	}
	return ""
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

func (m model) render(
	buf *bytes.Buffer,
	cfg *config.ModelsConfig,
	mapper typemap.TypeMapper,
	enums []*catalog.Enum,
	mapOpts typemap.Options,
	sqlcOverrides *config.SqlcOverridesConfig,
	sqlcDefaults *config.SqlcDefaultsConfig,
	renames naming.Renames,
) error {
	if m.comment != "" {
		fmt.Fprintf(buf, "// %s %s\n", m.goName, m.comment)
	}
	fmt.Fprintf(buf, "type %s struct {\n", m.goName)

	fields := make(naming.Scope, len(m.columns))
	for _, col := range m.columns {
		fieldName := renames.Resolve(cmp.Or(col.SQLCName, col.Name))
		if err := fields.DeclareExported(fieldName, m.table+"."+col.Name); err != nil {
			return err
		}
		fieldType := resolveType(cfg, m.table, col, mapper, enums, mapOpts, sqlcOverrides)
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
) string {
	var goType string

	// 1. Check sqlc column overrides (highest priority)
	if sqlcOverrides != nil {
		columnKey := tableName + "." + col.Name
		for _, co := range sqlcOverrides.Columns {
			if co.Column == columnKey && co.GoType != nil {
				return extractGoType(co.GoType)
			}
		}
		// Check sqlc type overrides
		// Match nullable override for nullable columns, non-nullable for NOT NULL columns
		isNullable := !col.NotNull
		colType := normalizeDbType(col.Type)
		for _, to := range sqlcOverrides.Types {
			if normalizeDbType(to.DbType) == colType && to.Nullable == isNullable {
				goType = extractGoType(to.GoType)
				break
			}
		}
		// Fallback: if no exact nullable match, try non-nullable override for NOT NULL columns
		if goType == "" && !isNullable {
			for _, to := range sqlcOverrides.Types {
				if normalizeDbType(to.DbType) == colType && !to.Nullable {
					goType = extractGoType(to.GoType)
					break
				}
			}
		}
	}

	// 2. Check models.type_overrides from config
	if goType == "" {
		for _, override := range cfg.TypeOverrides {
			if normalizeDbType(override.SqlType) == normalizeDbType(col.Type) {
				goType = override.GoType
				break
			}
		}
	}

	// 3. Default typemap
	if goType == "" {
		goType = mapper.GoType(col, enums, mapOpts)
	}

	// 4. Wrap in slice for array columns
	if col.IsArray && !strings.HasPrefix(goType, "[]") {
		goType = "[]" + goType
	}

	return goType
}

// normalizeDbType strips the pg_catalog. prefix and lowercases for consistent matching.
func normalizeDbType(t string) string {
	t = strings.ToLower(t)
	t = strings.TrimPrefix(t, "pg_catalog.")
	return t
}

// extractGoType converts sqlc go_type value (string or map) to a Go type string.
// Handles:
//   - "github.com/google/uuid.UUID" → "uuid.UUID"
//   - {"type": "JSONField", "import": "github.com/example/storecmn"} → "storecmn.JSONField"
//   - "string" → "string"
//   - {"type": "map[string]any"} → "map[string]any"
func extractGoType(v any) string {
	switch t := v.(type) {
	case string:
		// Handle full import path like "github.com/google/uuid.UUID"
		if prefix, name, ok := strings.CutLast(t, "."); ok && strings.Contains(prefix, "/") {
			return path.Base(prefix) + "." + name
		}
		return t
	case map[string]any:
		typeName, _ := t["type"].(string)
		importPath, _ := t["import"].(string)
		if importPath != "" && typeName != "" {
			typeName = path.Base(importPath) + "." + typeName
		}
		if t["pointer"] == true {
			typeName = "*" + typeName
		}
		if t["slice"] == true {
			typeName = "[]" + typeName
		}
		return typeName
	}
	return fmt.Sprintf("%v", v)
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

	if emitDb {
		tags = append(tags, fmt.Sprintf("db:%q", col.Name))
	}
	if emitJson {
		tags = append(tags, fmt.Sprintf("json:%q", col.Name))
	}

	// sqlc column overrides: go_struct_tag
	if sqlcOverrides != nil {
		columnKey := tableName + "." + col.Name
		for _, co := range sqlcOverrides.Columns {
			if co.Column == columnKey && co.GoStructTag != "" {
				tags = append(tags, co.GoStructTag)
			}
		}
	}

	// Custom tags from config
	for _, ct := range cfg.CustomTags {
		if col.NotNull && ct.Format != "" {
			tags = append(tags, fmt.Sprintf("%s:%q", ct.Name, ct.Format))
		}
	}

	return tags
}

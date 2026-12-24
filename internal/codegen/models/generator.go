package models

import (
	"bytes"
	"cmp"
	"fmt"
	"go/format"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jinzhu/inflection"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/sqlparser"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
	"github.com/tkcrm/pgxgen/internal/sqlparser/typemap"
	"github.com/tkcrm/pgxgen/pkg/logger"
	"github.com/tkcrm/pgxgen/utils" // for SaveFile
)

// Common Go acronyms that should be fully uppercased.
var acronyms = map[string]string{
	"id":  "ID",
	"ids": "IDs",
	// "url":   "URL",
	// "uri":   "URI",
	// "api":   "API",
	// "http":  "HTTP",
	// "https": "HTTPS",
	// "ip":    "IP",
	// "sql":   "SQL",
	// "ssh":   "SSH",
	// "tcp":   "TCP",
	// "udp":   "UDP",
	// "uid":   "UID",
	// "uuid":  "UUID",
	// "json":  "JSON",
	// "xml":   "XML",
	// "html":  "HTML",
	// "css":   "CSS",
	// "js":    "JS",
	// "cpu":   "CPU",
	// "gpu":   "GPU",
	// "os":    "OS",
	// "db":    "DB",
	// "io":    "IO",
	// "eof":   "EOF",
	// "tls":   "TLS",
	// "ttl":   "TTL",
	// "dns":   "DNS",
}

// GenerateFromV2Config generates Go models from SQL schema using v2 config.
// If cat is nil, the schema will be parsed from schemaDir.
func GenerateFromV2Config(
	l logger.Logger,
	configDir string,
	modelsCfg *config.ModelsConfig,
	engine string,
	schemaDir string,
	cat *catalog.Catalog,
	sqlcCfg *config.SqlcConfig,
) error {
	if modelsCfg == nil {
		return nil
	}

	if engine == "" {
		engine = "postgresql"
	}

	// Parse schema if not provided
	if cat == nil {
		resolvedSchemaDir := schemaDir
		if !filepath.IsAbs(resolvedSchemaDir) {
			absDir, err := filepath.Abs(filepath.Join(configDir, resolvedSchemaDir))
			if err != nil {
				return fmt.Errorf("resolve schema dir: %w", err)
			}
			resolvedSchemaDir = absDir
		}

		parser, err := sqlparser.NewParser(engine)
		if err != nil {
			return fmt.Errorf("create parser: %w", err)
		}

		files, err := sqlparser.ResolveSchemaFiles(resolvedSchemaDir)
		if err != nil {
			return fmt.Errorf("resolve schema files: %w", err)
		}

		var parseErr error
		cat, parseErr = parser.ParseSchema(files)
		if parseErr != nil {
			return fmt.Errorf("parse schema: %w", parseErr)
		}
	}

	mapper, err := typemap.NewTypeMapper(engine)
	if err != nil {
		return fmt.Errorf("create type mapper: %w", err)
	}

	sqlPackage := cmp.Or(modelsCfg.SqlPackage, "pgx/v5")

	emitPointers := modelsCfg.EmitPointersForNull

	mapOpts := typemap.Options{
		SqlPackage:          sqlPackage,
		EmitPointersForNull: emitPointers,
		DefaultSchema:       cat.DefaultSchema,
	}

	var sqlcOverrides *config.SqlcOverridesConfig
	var sqlcDefaults *config.SqlcDefaultsConfig
	if sqlcCfg != nil {
		sqlcOverrides = sqlcCfg.Overrides
		sqlcDefaults = sqlcCfg.Defaults
		// A schema with sqlc: {} still uses sqlc's model naming rules.
		if sqlcDefaults == nil {
			sqlcDefaults = &config.SqlcDefaultsConfig{}
		}
	}

	code, err := renderModels(modelsCfg, cat, mapper, mapOpts, sqlcOverrides, sqlcDefaults)
	if err != nil {
		return fmt.Errorf("render models: %w", err)
	}

	outputDir := modelsCfg.OutputDir
	if !filepath.IsAbs(outputDir) {
		absDir, err := filepath.Abs(filepath.Join(configDir, outputDir))
		if err != nil {
			return fmt.Errorf("resolve output dir: %w", err)
		}
		outputDir = absDir
	}

	if err := utils.SaveFile(outputDir, modelsCfg.GetOutputFileName(), code); err != nil {
		return fmt.Errorf("save file: %w", err)
	}

	l.Infof("models generated: %s/%s", outputDir, modelsCfg.GetOutputFileName())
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
	// Collect all enums, tables, and views across schemas.
	// For non-default schemas, prefix names with schema to match sqlc's naming
	// (e.g. shop.shops → "shop_shops" → Go type "ShopShop").
	type enumEntry struct {
		enum   *catalog.Enum
		goName string // schema-prefixed name for Go type generation
	}
	var allEnumEntries []enumEntry
	var allEnums []*catalog.Enum
	var allTables []*catalog.Table
	var allViews []*catalog.View
	for _, s := range cat.Schemas {
		for _, e := range s.Enums {
			allEnumEntries = append(allEnumEntries, enumEntry{
				enum:   e,
				goName: sqlcGoName(e.Name, s.Name, cat.DefaultSchema),
			})
		}
		allEnums = append(allEnums, s.Enums...)
		allTables = append(allTables, s.Tables...)
		allViews = append(allViews, s.Views...)
	}

	// Filter out skipped tables/views and enums
	if len(cfg.SkipTables) > 0 {
		skipTables := make(map[string]struct{}, len(cfg.SkipTables))
		for _, name := range cfg.SkipTables {
			skipTables[name] = struct{}{}
		}
		allTables = filterSlice(allTables, func(t *catalog.Table) bool {
			_, skip := skipTables[t.Name]
			return !skip
		})
		allViews = filterSlice(allViews, func(v *catalog.View) bool {
			_, skip := skipTables[v.Name]
			return !skip
		})
	}
	if len(cfg.SkipEnums) > 0 {
		skipEnums := make(map[string]struct{}, len(cfg.SkipEnums))
		for _, name := range cfg.SkipEnums {
			skipEnums[name] = struct{}{}
		}
		allEnumEntries = filterSlice(allEnumEntries, func(e enumEntry) bool {
			_, skip := skipEnums[e.enum.Name]
			return !skip
		})
		allEnums = filterSlice(allEnums, func(e *catalog.Enum) bool {
			_, skip := skipEnums[e.Name]
			return !skip
		})
	}

	slices.SortFunc(allEnumEntries, func(a, b enumEntry) int {
		return cmp.Compare(a.goName, b.goName)
	})
	slices.SortFunc(allTables, func(a, b *catalog.Table) int {
		return cmp.Compare(singularTableName(sqlcGoName(a.Name, a.Schema, cat.DefaultSchema)),
			singularTableName(sqlcGoName(b.Name, b.Schema, cat.DefaultSchema)))
	})
	slices.SortFunc(allViews, func(a, b *catalog.View) int {
		return cmp.Compare(singularTableName(sqlcGoName(a.Name, a.Schema, cat.DefaultSchema)),
			singularTableName(sqlcGoName(b.Name, b.Schema, cat.DefaultSchema)))
	})

	// First pass: render body to collect which types are used
	var body bytes.Buffer
	mapOpts.EnumNames = make(map[*catalog.Enum]string, len(allEnumEntries))
	for _, entry := range allEnumEntries {
		name := modelIdentifier(entry.goName, sqlcOverrides, sqlcDefaults)
		mapOpts.EnumNames[entry.enum] = name
		renderEnum(&body, name, entry.enum)
		// sqlc also references nullable variants in query results (e.g. outer joins).
		if sqlcDefaults != nil && !slices.Contains(cfg.CustomTypes, "Null"+name) {
			fmt.Fprintf(&body, "type Null%s = sql.Null[%s]\n\n", name, name)
		}
	}
	for _, table := range allTables {
		goName := sqlcGoName(table.Name, table.Schema, cat.DefaultSchema)
		renderStruct(&body, cfg, goName, table.Name, table.Comment, table.Columns, mapper, allEnums, mapOpts, sqlcOverrides, sqlcDefaults)
	}
	for _, view := range allViews {
		goName := sqlcGoName(view.Name, view.Schema, cat.DefaultSchema)
		renderStruct(&body, cfg, goName, view.Name, view.Comment, view.Columns, mapper, allEnums, mapOpts, sqlcOverrides, sqlcDefaults)
	}

	// Collect imports from the rendered body
	importsNeeded := collectImports(body.String(), sqlcOverrides)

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
func collectImports(code string, sqlcOverrides *config.SqlcOverridesConfig) map[string]struct{} {
	imports := make(map[string]struct{})

	// Check known types
	for prefix, importPath := range knownTypeImports {
		if strings.Contains(code, prefix) {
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

func renderEnum(buf *bytes.Buffer, typeName string, enum *catalog.Enum) {
	fmt.Fprintf(buf, "type %s string\n\n", typeName)
	buf.WriteString("const (\n")
	for _, val := range enum.Values {
		constName := typeName + toCamelCase(val)
		fmt.Fprintf(buf, "\t%s %s = %q\n", constName, typeName, val)
	}
	buf.WriteString(")\n\n")

	fmt.Fprintf(buf, "func (e %s) Valid() bool {\n", typeName)
	buf.WriteString("\tswitch e {\n")
	buf.WriteString("\tcase ")
	for i, val := range enum.Values {
		if i > 0 {
			buf.WriteString(",\n\t\t")
		}
		buf.WriteString(typeName)
		buf.WriteString(toCamelCase(val))
	}
	buf.WriteString(":\n")
	buf.WriteString("\t\treturn true\n")
	buf.WriteString("\t}\n")
	buf.WriteString("\treturn false\n")
	buf.WriteString("}\n\n")
}

// sqlc uses only "id" as an initialism, so role_ids must match the
// RoleIds field referenced by Scan. Keep standalone model naming unchanged.
func modelIdentifier(name string, overrides *config.SqlcOverridesConfig, defaults *config.SqlcDefaultsConfig) string {
	if overrides != nil && overrides.Rename[name] != "" {
		return overrides.Rename[name]
	}
	if defaults == nil {
		return toCamelCase(name)
	}

	var out strings.Builder
	for _, part := range strings.FieldsFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if part == "id" {
			out.WriteString("ID")
			continue
		}
		first, size := utf8.DecodeRuneInString(part)
		if out.Len() == 0 && unicode.IsDigit(first) {
			out.WriteByte('_')
		}
		out.WriteRune(unicode.ToUpper(first))
		out.WriteString(part[size:])
	}
	return out.String()
}

// sqlc applies these exceptions before looking up Go renames.
func singularTableName(name string) string {
	switch strings.ToLower(name) {
	case "campus", "meta", "metadata":
		return name
	case "calories":
		return "calorie"
	case "waves":
		return "wave"
	}
	return inflection.Singular(name)
}

func renderStruct(
	buf *bytes.Buffer,
	cfg *config.ModelsConfig,
	goName string,
	tableName string,
	comment string,
	columns []*catalog.Column,
	mapper typemap.TypeMapper,
	enums []*catalog.Enum,
	mapOpts typemap.Options,
	sqlcOverrides *config.SqlcOverridesConfig,
	sqlcDefaults *config.SqlcDefaultsConfig,
) {
	if sqlcDefaults == nil {
		goName = inflection.Singular(goName)
	} else if !sqlcDefaults.EmitExactTableNames {
		goName = singularTableName(goName)
	}
	structName := modelIdentifier(goName, sqlcOverrides, sqlcDefaults)

	if comment != "" {
		fmt.Fprintf(buf, "// %s %s\n", structName, comment)
	}

	fmt.Fprintf(buf, "type %s struct {\n", structName)

	for _, col := range columns {
		fieldName := modelIdentifier(col.Name, sqlcOverrides, sqlcDefaults)
		fieldType := resolveType(cfg, tableName, col, mapper, enums, mapOpts, sqlcOverrides)
		tags := buildTags(cfg, tableName, col, sqlcOverrides, sqlcDefaults)

		tagStr := ""
		if len(tags) > 0 {
			tagStr = fmt.Sprintf(" %#q", strings.Join(tags, " "))
		}

		fmt.Fprintf(buf, "\t%s %s%s\n", fieldName, fieldType, tagStr)
	}

	if cfg.IncludeStructComments {
		fmt.Fprintf(buf, "} // @name %s\n\n", structName)
	} else {
		buf.WriteString("}\n\n")
	}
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

// filterSlice returns a new slice containing only elements for which keep returns true.
func filterSlice[T any](s []T, keep func(T) bool) []T {
	result := make([]T, 0, len(s))
	for _, v := range s {
		if keep(v) {
			result = append(result, v)
		}
	}
	return result
}

// sqlcGoName returns the name that sqlc would use for a database object.
// For objects in the default schema (e.g. "public"), it returns the bare name.
// For objects in other schemas, it prepends the schema name with an underscore,
// matching sqlc's convention (e.g. schema "shop", table "shops" → "shop_shops").
func sqlcGoName(name, schema, defaultSchema string) string {
	if schema == "" || schema == defaultSchema {
		return name
	}
	return schema + "_" + name
}

// toCamelCase converts snake_case to CamelCase with Go acronym handling.
// Examples: user_id → UserID, http_url → HTTPURL, name → Name
func toCamelCase(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == '_' || r == '-' || r == ' '
	})

	var result strings.Builder
	for _, part := range parts {
		lower := strings.ToLower(part)
		if acronym, ok := acronyms[lower]; ok {
			result.WriteString(acronym)
		} else {
			result.WriteString(strings.ToUpper(part[:1]))
			result.WriteString(part[1:])
		}
	}
	return result.String()
}

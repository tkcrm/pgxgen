package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// versionDetect is used to detect the config version before full parsing.
type versionDetect struct {
	Version string    `yaml:"version"`
	Schemas yaml.Node `yaml:"schemas"`
}

// LoadV2Config loads and validates a v2 pgxgen config file.
func LoadV2Config(path string) (*V2Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file %s: %w", path, err)
	}

	return decodeV2Config(path, data)
}

func decodeV2Config(path string, data []byte) (*V2Config, error) {
	// Detect version
	var vd versionDetect
	if err := yaml.Unmarshal(data, &vd); err != nil {
		return nil, fmt.Errorf("failed to parse config version: %w", err)
	}

	switch vd.Version {
	case "2":
		// proceed with v2 parsing
	case "1":
		return nil, fmt.Errorf("%s: config version 1 requires conversion to v2. See 'pgxgen migrate --help' for preview and backup options. %s", path, V1MigrationSupport)
	case "":
		return nil, fmt.Errorf("%s: missing config version. Set version to \"2\" for v2, or see 'pgxgen migrate --help' for legacy configs. %s", path, V1MigrationSupport)
	default:
		return nil, fmt.Errorf("unsupported config version: %s", vd.Version)
	}

	var cfg V2Config
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		var doc yaml.Node
		if fields, ok := errors.AsType[*yaml.TypeError](err); ok && yaml.Unmarshal(data, &doc) == nil {
			diag := optionDiagnostics{errors: fields.Errors, seen: make(map[optionAlias]bool)}
			if detail := diag.unknownOption(doc.Content[0], reflect.TypeFor[V2Config](), ""); detail != "" {
				return nil, fmt.Errorf("%s: %s: %w", path, detail, err)
			}
		}
		return nil, fmt.Errorf("failed to parse v2 config %s: %w", path, err)
	}

	// Allow trailing empty documents, but never silently ignore more settings.
	for {
		var extra yaml.Node
		err := decoder.Decode(&extra)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("failed to parse v2 config %s: %w", path, err)
		}
		root := extra.Content[0]
		if root.Kind != yaml.ScalarNode || root.ShortTag() != "!!null" || root.Value != "" {
			return nil, fmt.Errorf("%s: line %d: expected a single YAML document", path, root.Line)
		}
	}

	if err := cfg.checkPrimaryColumnNodes(vd.Schemas); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	// Apply defaults
	for i := range cfg.Schemas {
		applySchemaDefaults(&cfg.Schemas[i])
	}

	return &cfg, nil
}

// KnownFields reports the line and Go type but not the path in the document.
// Walk the YAML tags only on failure. Map keys are user-defined.
type optionDiagnostics struct {
	errors []string
	seen   map[optionAlias]bool
}

type optionAlias struct {
	target *yaml.Node
	typ    reflect.Type
}

func (d optionDiagnostics) unknownOption(node *yaml.Node, typ reflect.Type, path string) string {
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if node.Kind == yaml.AliasNode {
		// The same anchor can be valid as a dynamic map but invalid as a struct.
		alias := optionAlias{node.Alias, typ}
		if d.seen[alias] {
			return ""
		}
		d.seen[alias] = true
		node = node.Alias
	}
	if node.Kind == yaml.SequenceNode {
		for i, child := range node.Content {
			// YAML merge sequences contribute to the same mapping and path.
			childType, childPath := typ, path
			if typ.Kind() == reflect.Slice {
				childType, childPath = typ.Elem(), fmt.Sprintf("%s[%d]", path, i)
			}
			if detail := d.unknownOption(child, childType, childPath); detail != "" {
				return detail
			}
		}
		return ""
	}
	if node.Kind != yaml.MappingNode || (typ.Kind() != reflect.Struct && typ.Kind() != reflect.Map) {
		return ""
	}
	for i := 0; i < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if key.ShortTag() == "!!merge" {
			if detail := d.unknownOption(value, typ, path); detail != "" {
				return detail
			}
			continue
		}
		name := key.Value
		if key.Kind == yaml.AliasNode {
			name = key.Alias.Value
		}
		fieldPath := strings.TrimPrefix(path+"."+name, ".")
		fieldType, hint := optionType(typ, name)
		if fieldType == nil {
			// Only annotate errors reported by KnownFields. A merged key may
			// have been overridden, so walking the syntax alone is insufficient.
			message := fmt.Sprintf("line %d: field %s not found in type %s", key.Line, name, typ)
			if slices.Contains(d.errors, message) {
				return fmt.Sprintf("line %d, column %d: unknown option %q%s", key.Line, key.Column, fieldPath, hint)
			}
			continue
		}
		if detail := d.unknownOption(value, fieldType, fieldPath); detail != "" {
			return detail
		}
	}
	return ""
}

func optionType(typ reflect.Type, key string) (reflect.Type, string) {
	if typ.Kind() == reflect.Map {
		return typ.Elem(), ""
	}
	if typ == reflect.TypeFor[TemplatesConfig]() && key == "models_dir" {
		return nil, " (remove templates.models_dir, which never affected generated Go models. Set models.output_dir to choose their destination)"
	}
	var hint string
	for field := range typ.Fields() {
		name, _, _ := strings.Cut(field.Tag.Get("yaml"), ",")
		if name == key {
			return field.Type, ""
		}
		if len(name) == len(key)+1 && strings.HasPrefix(name, key) {
			hint = fmt.Sprintf(" (did you mean %q?)", name)
		}
	}
	return nil, hint
}

// applySchemaDefaults merges default method configs into each table.
func applySchemaDefaults(schema *SchemaConfig) {
	if schema.Defaults == nil || schema.Defaults.Crud == nil {
		return
	}

	defaultMethods := schema.Defaults.Crud.Methods
	if defaultMethods == nil {
		return
	}

	for tableName, table := range schema.Tables {
		if table.Crud == nil {
			continue
		}
		if table.Crud.Methods == nil {
			continue
		}

		table.Crud.declared = maps.Clone(table.Crud.Methods)
		for methodName, methodCfg := range table.Crud.Methods {
			if methodCfg == nil {
				// Method declared with no config (e.g., `get: {}`) — apply defaults
				if defaultMethod, ok := defaultMethods[methodName]; ok {
					merged := mergeMethod(defaultMethod, nil)
					table.Crud.Methods[methodName] = merged
				}
				continue
			}

			// Merge default into per-table method
			if defaultMethod, ok := defaultMethods[methodName]; ok {
				merged := mergeMethod(defaultMethod, methodCfg)
				table.Crud.Methods[methodName] = merged
			}
		}

		schema.Tables[tableName] = table
	}
}

// mergeMethod merges a default method config with a per-table override.
// Per-table values take precedence over defaults.
func mergeMethod(base, override *MethodConfig) *MethodConfig {
	if base == nil {
		return override
	}
	if override == nil {
		// Deep copy base
		result := *base
		result.AllowAllRows = nil
		return &result
	}

	result := *base
	// Permission for an unfiltered write belongs to this table method alone.
	result.AllowAllRows = override.AllowAllRows

	if override.Name != "" {
		result.Name = override.Name
	}
	if override.Returning != "" {
		result.Returning = override.Returning
	}
	if override.SkipColumns != nil {
		result.SkipColumns = override.SkipColumns
	}
	if override.ColumnValues != nil {
		result.ColumnValues = override.ColumnValues
	}
	if override.Where != nil {
		result.Where = override.Where
	}
	if override.WhereAdditional != nil {
		result.WhereAdditional = override.WhereAdditional
	}
	if override.Limit {
		result.Limit = override.Limit
	}
	if override.Cursor != nil {
		result.Cursor = override.Cursor
	}
	if override.Order != nil {
		result.Order = override.Order
	}

	return &result
}

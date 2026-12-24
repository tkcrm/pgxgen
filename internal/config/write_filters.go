package config

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// WritePermission requires a YAML boolean. The default bool decoder also
// treats strings such as "yes" and "on" as permission to write every row.
type WritePermission bool

func (p *WritePermission) UnmarshalYAML(node *yaml.Node) error {
	if node.ShortTag() != "!!bool" {
		return fmt.Errorf("line %d: allow_all_rows must be true or false", node.Line)
	}
	return node.Decode((*bool)(p))
}

// ValidateWriteFilters checks the merged configuration for every schema before
// generation. Raw conditions are checked for presence only.
func (cfg *V2Config) ValidateWriteFilters() error {
	for _, schema := range cfg.Schemas {
		if err := schema.ValidateWriteFilters(); err != nil {
			return fmt.Errorf("schema %q: %w", schema.Name, err)
		}
	}
	return nil
}

// ValidateWriteFilters requires actual predicates, independent of the source
// of a key. Requesting inference does not authorize an unfiltered write.
func (schema *SchemaConfig) ValidateWriteFilters() error {
	if schema.Defaults != nil && schema.Defaults.Crud != nil {
		methods := schema.Defaults.Crud.Methods
		for _, name := range slices.Sorted(maps.Keys(methods)) {
			if m := methods[name]; m != nil && m.AllowAllRows != nil {
				return fmt.Errorf("defaults.crud.methods.%s.allow_all_rows is only allowed on a table's update or delete method", name)
			}
		}
	}
	for _, tableName := range slices.Sorted(maps.Keys(schema.Tables)) {
		table := schema.Tables[tableName]
		if table.Crud == nil {
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(table.Crud.Methods)) {
			if err := validateWriteFilter(table, name, table.Crud.Methods[name]); err != nil {
				return fmt.Errorf("tables.%s.crud.methods.%s: %w", tableName, name, err)
			}
		}
	}
	return nil
}

func validateWriteFilter(table TableConfig, name string, method *MethodConfig) error {
	if method == nil {
		method = &MethodConfig{}
	}
	if name != "update" && name != "delete" {
		if method.AllowAllRows != nil {
			return errors.New("allow_all_rows is only allowed on update or delete")
		}
		return nil
	}

	primary := table.PrimaryColumn
	if primary != "" && strings.TrimSpace(primary) == "" {
		return errors.New("primary_column cannot be blank")
	}
	for _, column := range slices.Sorted(maps.Keys(method.Where)) {
		if strings.TrimSpace(column) == "" {
			return errors.New("where column cannot be blank")
		}
		if column == primary {
			continue // The key predicate replaces this condition.
		}
		cond := method.Where[column]
		if cond.Operator != "" && strings.TrimSpace(cond.Operator) == "" {
			return fmt.Errorf("where.%s.operator cannot be blank", column)
		}
		if cond.Value != "" && strings.TrimSpace(cond.Value) == "" {
			return fmt.Errorf("where.%s.value cannot be blank", column)
		}
	}
	for i, condition := range method.WhereAdditional {
		if strings.TrimSpace(condition) == "" {
			return fmt.Errorf("where_additional[%d] cannot be blank", i)
		}
	}

	if primary != "" || len(table.PrimaryColumns) > 0 || len(method.Where) > 0 || len(method.WhereAdditional) > 0 {
		return nil
	}
	if method.AllowAllRows != nil && *method.AllowAllRows {
		return nil
	}
	return errors.New("unfiltered write: set primary_column, primary_columns, where or where_additional, or explicitly set allow_all_rows: true for this method")
}

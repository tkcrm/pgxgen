package config

import (
	"fmt"
	"maps"
	"slices"

	"gopkg.in/yaml.v3"
)

// yaml.v3 skips null elements when decoding into []string. A silently shortened
// key could update multiple rows. Inspect the original nodes, including merged
// fields, to distinguish omitted keys from explicit nulls and empty strings.
func (cfg *V2Config) checkSchemaNodes(schemas yaml.Node) error {
	if schemas.Kind == 0 {
		return nil
	}
	type flags struct {
		Infer yaml.Node `yaml:"infer_primary_key"`
		Write yaml.Node `yaml:"infer_write_columns"`
		Skip  yaml.Node `yaml:"skip_default_columns"`
	}
	validate := func(path string, options flags) error {
		for _, field := range []struct {
			name string
			node yaml.Node
		}{
			{"infer_primary_key", options.Infer},
			{"infer_write_columns", options.Write},
			{"skip_default_columns", options.Skip},
		} {
			if field.node.Kind != 0 && field.node.ShortTag() != "!!bool" {
				return fmt.Errorf("%s.%s must be true or false", path, field.name)
			}
		}
		return nil
	}
	var raw []struct {
		Sqlc struct {
			Overrides overrideNodes `yaml:"overrides"`
		} `yaml:"sqlc"`
		Defaults struct {
			Crud struct {
				Flags  flags          `yaml:",inline"`
				Cursor cursorSettings `yaml:",inline"`
			} `yaml:"crud"`
		} `yaml:"defaults"`
		Tables map[string]struct {
			Flags  flags          `yaml:",inline"`
			Crud   cursorSettings `yaml:"crud"`
			Single yaml.Node      `yaml:"primary_column"`
			List   yaml.Node      `yaml:"primary_columns"`
		} `yaml:"tables"`
	}
	if err := schemas.Decode(&raw); err != nil {
		return err
	}
	for i, schema := range raw {
		if err := schema.Sqlc.Overrides.check(i); err != nil {
			return err
		}
		if err := validate(fmt.Sprintf("schemas[%d].defaults.crud", i), schema.Defaults.Crud.Flags); err != nil {
			return err
		}
		if err := schema.Defaults.Crud.Cursor.check(fmt.Sprintf("schemas[%d].defaults", i)); err != nil {
			return err
		}
		for _, name := range slices.Sorted(maps.Keys(schema.Tables)) {
			fields := schema.Tables[name]
			path := fmt.Sprintf("schemas[%d].tables.%s", i, name)
			if err := validate(path, fields.Flags); err != nil {
				return err
			}
			if err := fields.Crud.check(path); err != nil {
				return err
			}
			// An explicit empty scalar must not silently turn on inference.
			decoded := &cfg.Schemas[i]
			if fields.Single.Kind != 0 && decoded.Tables[name].needsPrimaryKey(decoded.Defaults) {
				return fmt.Errorf("schemas[%d].tables.%s.primary_column cannot be empty with infer_primary_key", i, name)
			}
			keys := fields.List
			if keys.Kind == 0 {
				continue
			}
			if fields.Single.Kind != 0 {
				return fmt.Errorf("schemas[%d].tables.%s: set only one of primary_column and primary_columns", i, name)
			}
			if keys.Kind == yaml.AliasNode {
				keys = *keys.Alias
			}
			if keys.Kind != yaml.SequenceNode || len(keys.Content) == 0 {
				return fmt.Errorf("schemas[%d].tables.%s.primary_columns must be a non-empty list", i, name)
			}
			for j, key := range keys.Content {
				if key.ShortTag() != "!!str" {
					return fmt.Errorf("schemas[%d].tables.%s.primary_columns[%d] must be a string", i, name, j)
				}
			}
		}
	}
	return nil
}

// Explicit keys always win. Only methods that use the row key opt into
// inference. Method defaults alone do not enable a method.
func (t TableConfig) needsPrimaryKey(defaults *DefaultsConfig) bool {
	if t.PrimaryColumn != "" || t.PrimaryColumns != nil || t.Crud == nil {
		return false
	}
	enabled := defaults != nil && defaults.Crud != nil && defaults.Crud.InferPrimaryKey
	if t.InferPrimaryKey != nil {
		enabled = *t.InferPrimaryKey
	}
	if !enabled {
		return false
	}
	for _, name := range []string{"get", "update", "delete"} {
		if _, ok := t.Crud.Methods[name]; ok {
			return true
		}
	}
	return false
}

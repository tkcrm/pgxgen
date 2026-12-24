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
func checkPrimaryColumnNodes(schemas yaml.Node) error {
	if schemas.Kind == 0 {
		return nil
	}
	var raw []struct {
		Tables map[string]struct {
			Single yaml.Node `yaml:"primary_column"`
			List   yaml.Node `yaml:"primary_columns"`
		} `yaml:"tables"`
	}
	if err := schemas.Decode(&raw); err != nil {
		return err
	}
	for i, schema := range raw {
		for _, name := range slices.Sorted(maps.Keys(schema.Tables)) {
			fields := schema.Tables[name]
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

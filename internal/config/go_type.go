package config

import (
	"fmt"
	"go/token"
	"maps"
	"slices"
	"strings"

	"golang.org/x/mod/module"
	"gopkg.in/yaml.v3"
)

// KnownFields cannot inspect the string-or-mapping go_type union. Use the
// original nodes to distinguish an omitted column type from an explicit null.
type goTypeNode struct {
	Value yaml.Node `yaml:"go_type"`
}

type overrideNodes struct {
	Types   []goTypeNode `yaml:"types"`
	Columns []goTypeNode `yaml:"columns"`
}

func (o overrideNodes) check(schema int) error {
	for i, entry := range o.Types {
		if err := entry.check(fmt.Sprintf("schemas[%d].sqlc.overrides.types[%d].go_type", schema, i)); err != nil {
			return err
		}
	}
	for i, entry := range o.Columns {
		if entry.Value.Kind == 0 {
			continue // A column may only override go_struct_tag.
		}
		if err := entry.check(fmt.Sprintf("schemas[%d].sqlc.overrides.columns[%d].go_type", schema, i)); err != nil {
			return err
		}
	}
	return nil
}

func (n goTypeNode) check(path string) error {
	var value any
	if err := n.Value.Decode(&value); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	switch v := value.(type) {
	case string:
		if strings.TrimSpace(v) != "" {
			return nil
		}
	case map[string]any:
		return checkGoTypeMapping(path, v)
	}
	return fmt.Errorf("%s must be a non-empty string or a mapping", path)
}

func checkGoTypeMapping(path string, v map[string]any) error {
	for _, key := range slices.Sorted(maps.Keys(v)) {
		switch key {
		case "type", "import", "package":
			if _, ok := v[key].(string); !ok {
				return fmt.Errorf("%s.%s must be a string", path, key)
			}
		case "pointer", "slice":
			if _, ok := v[key].(bool); !ok {
				return fmt.Errorf("%s.%s must be true or false", path, key)
			}
		default:
			return fmt.Errorf("unknown option %q", path+"."+key)
		}
	}
	name, _ := v["type"].(string)
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("%s.type must be a non-empty string", path)
	}
	imp, _ := v["import"].(string)
	if imp != "" {
		if err := module.CheckImportPath(imp); err != nil {
			return fmt.Errorf("%s.import: %w", path, err)
		}
	}
	if pkg, _ := v["package"].(string); pkg != "" {
		if imp == "" {
			return fmt.Errorf("%s.package requires an import path", path)
		}
		if !token.IsIdentifier(pkg) || pkg == "_" {
			return fmt.Errorf("%s.package must be a Go identifier", path)
		}
	}
	return nil
}

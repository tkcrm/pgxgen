package config

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Preserve nulls that yaml.v3 would otherwise drop from []string or turn
// into a nil pointer, silently disabling cursor pagination.
type cursorSettings struct {
	Methods map[string]struct {
		Cursor yaml.Node `yaml:"cursor"`
	} `yaml:"methods"`
}

func (c cursorSettings) check(path string) error {
	for _, name := range slices.Sorted(maps.Keys(c.Methods)) {
		node := c.Methods[name].Cursor
		if node.Kind == 0 {
			continue
		}
		field := path + ".crud.methods." + name + ".cursor"
		if name != "find" {
			return fmt.Errorf("%s is only valid on find", field)
		}
		var raw struct {
			Columns   yaml.Node `yaml:"columns"`
			Direction yaml.Node `yaml:"direction"`
		}
		if err := node.Decode(&raw); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
		cols := raw.Columns
		if cols.Kind == yaml.AliasNode {
			cols = *cols.Alias
		}
		if cols.Kind != yaml.SequenceNode || len(cols.Content) == 0 {
			return fmt.Errorf("%s.columns must be a non-empty list", field)
		}
		for i, col := range cols.Content {
			if col.Kind == yaml.AliasNode {
				col = col.Alias
			}
			if col.ShortTag() != "!!str" || strings.TrimSpace(col.Value) == "" {
				return fmt.Errorf("%s.columns[%d] must be a non-empty string", field, i)
			}
		}
		if dir := raw.Direction; dir.Kind != 0 {
			if dir.Kind == yaml.AliasNode {
				dir = *dir.Alias
			}
			if dir.Value != "ASC" && dir.Value != "DESC" {
				return fmt.Errorf("%s.direction must be ASC or DESC", field)
			}
		}
	}
	return nil
}

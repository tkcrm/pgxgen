package config

import "strings"

// QualifiedColumns resolves the two-part form against sqlc's default schema.
// Explicit three-part entries win independently for go_type and go_struct_tag.
// Pass the same effective overrides to both generators so that sqlc's first
// matching type and last matching tag agree regardless of input ordering.
func (o *SqlcOverridesConfig) QualifiedColumns(defaultSchema string) []SqlcColumnOverride {
	if defaultSchema == "" || len(o.Columns) == 0 {
		return o.Columns
	}
	prefix := defaultSchema + "."
	type fields struct{ goType, tag bool }
	explicit := make(map[string]fields)
	for _, c := range o.Columns {
		if strings.HasPrefix(c.Column, prefix) && strings.Count(c.Column, ".") == 2 {
			f := explicit[c.Column]
			f.goType = f.goType || c.GoType != nil
			f.tag = f.tag || c.GoStructTag != ""
			explicit[c.Column] = f
		}
	}
	out := make([]SqlcColumnOverride, 0, len(o.Columns))
	for _, c := range o.Columns {
		if strings.Count(c.Column, ".") == 1 {
			c.Column = prefix + c.Column
			if f, ok := explicit[c.Column]; ok {
				if f.goType {
					c.GoType = nil
				}
				if f.tag {
					c.GoStructTag = ""
				}
				if c.GoType == nil && c.GoStructTag == "" {
					continue
				}
			}
		}
		out = append(out, c)
	}
	return out
}

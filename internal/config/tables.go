package config

import (
	"maps"
	"slices"
)

// TableSettings holds the effective project-relative (or explicit absolute)
// paths and per-table settings shared by CRUD, constants and sqlc.
type TableSettings struct {
	Key, QueriesDir, OutputDir    string
	QueriesSource, OutputSource   string
	QueryParameterLimit           *int
	Constants, IncludeColumnNames bool
	InferPrimaryKey               bool
}

// ResolvedTables preserves the configured key for schema-qualified lookups.
func (s *SchemaConfig) ResolvedTables() []TableSettings {
	var limit *int
	if s.Sqlc != nil && s.Sqlc.Defaults != nil {
		limit = s.Sqlc.Defaults.QueryParameterLimit
	}
	columns := s.Defaults != nil && s.Defaults.Constants != nil && s.Defaults.Constants.IncludeColumnNames
	tables := make([]TableSettings, 0, len(s.Tables))
	for _, key := range slices.Sorted(maps.Keys(s.Tables)) {
		cfg := s.Tables[key]
		t := TableSettings{
			InferPrimaryKey:     cfg.needsPrimaryKey(s.Defaults),
			Key:                 key,
			QueryParameterLimit: limit,
			Constants:           columns || cfg.Constants != nil,
			IncludeColumnNames:  columns,
		}
		t.QueriesDir, t.QueriesSource = s.queriesDir(key)
		if cfg.OutputDir != "" {
			t.OutputDir, t.OutputSource = cfg.OutputDir, "tables."+key+".output_dir"
		} else {
			t.OutputDir, t.OutputSource = s.outputDir(ParseTableKey(key).GoName())
		}
		if cfg.Sqlc != nil && cfg.Sqlc.QueryParameterLimit != nil {
			t.QueryParameterLimit = cfg.Sqlc.QueryParameterLimit
		}
		if cfg.Constants != nil && cfg.Constants.IncludeColumnNames != nil {
			t.IncludeColumnNames = *cfg.Constants.IncludeColumnNames
		}
		tables = append(tables, t)
	}
	return tables
}

// WriteColumnOptions resolves each opt-in independently. A table can turn off
// either inherited rule without affecting how the other one is applied.
func (t TableConfig) WriteColumnOptions(defaults *CrudDefaultsConfig) (infer, skipDefaults bool) {
	if defaults != nil {
		infer, skipDefaults = defaults.InferWriteColumns, defaults.SkipDefaultColumns
	}
	if t.InferWriteColumns != nil {
		infer = *t.InferWriteColumns
	}
	if t.SkipDefaultColumns != nil {
		skipDefaults = *t.SkipDefaultColumns
	}
	return infer, skipDefaults
}

// DeclaredMethod returns the table settings before inheritance, including
// explicit overrides that happen to equal their default.
func (c *TableCrudConfig) DeclaredMethod(name string) MethodConfig {
	methods := c.declared
	if methods == nil {
		methods = c.Methods
	}
	if m := methods[name]; m != nil {
		return *m
	}
	return MethodConfig{}
}

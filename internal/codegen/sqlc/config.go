package sqlc

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"

	"github.com/tkcrm/pgxgen/internal/config"
)

// sqlcConfig represents the sqlc.yaml v2 format.
type sqlcConfig struct {
	Version   string         `yaml:"version"`
	Overrides *sqlcOverrides `yaml:"overrides,omitempty"`
	SQL       []sqlcSQLEntry `yaml:"sql"`
}

type sqlcOverrides struct {
	Go *sqlcGoOverrides `yaml:"go,omitempty"`
}

type sqlcGoOverrides struct {
	Rename    map[string]string `yaml:"rename,omitempty"`
	Overrides []any             `yaml:"overrides,omitempty"`
}

type sqlcSQLEntry struct {
	Schema  string  `yaml:"schema"`
	Queries string  `yaml:"queries"`
	Engine  string  `yaml:"engine"`
	Gen     sqlcGen `yaml:"gen"`
}

type sqlcGen struct {
	Go sqlcGenGo `yaml:"go"`
}

type sqlcGenGo struct {
	OutputModelsImport       string `yaml:"output_models_import,omitempty"`
	OutputModelsEmit         *bool  `yaml:"output_models_emit,omitempty"`
	Out                      string `yaml:"out"`
	Package                  string `yaml:"package,omitempty"`
	SqlPackage               string `yaml:"sql_package,omitempty"`
	EmitPreparedQueries      bool   `yaml:"emit_prepared_queries"`
	EmitInterface            bool   `yaml:"emit_interface"`
	EmitJsonTags             bool   `yaml:"emit_json_tags"`
	EmitExportedQueries      bool   `yaml:"emit_exported_queries"`
	EmitDbTags               bool   `yaml:"emit_db_tags"`
	EmitExactTableNames      bool   `yaml:"emit_exact_table_names"`
	EmitEmptySlices          bool   `yaml:"emit_empty_slices"`
	EmitResultStructPointers bool   `yaml:"emit_result_struct_pointers"`
	EmitParamsStructPointers bool   `yaml:"emit_params_struct_pointers"`
	EmitEnumValidMethod      bool   `yaml:"emit_enum_valid_method"`
	EmitAllEnumValues        bool   `yaml:"emit_all_enum_values"`
	QueryParameterLimit      *int   `yaml:"query_parameter_limit,omitempty"`
	JsonTagsCaseStyle        string `yaml:"json_tags_case_style,omitempty"`
}

// buildSQLCConfig constructs a sqlc.yaml config from a pgxgen v2 schema.
// All paths are prefixed with "../" because the generated sqlc.yaml lives in
// .pgxgen/sqlc.yaml (one level deeper than the project root).
func buildSQLCConfig(configDir string, schema *config.SchemaConfig) (*sqlcConfig, error) {
	cfg := &sqlcConfig{
		Version: "2",
		SQL:     buildEntries(schema),
	}

	if len(cfg.SQL) == 0 {
		return cfg, nil
	}
	dir, err := filepath.Abs(configDir)
	if err != nil {
		return nil, fmt.Errorf("resolve config directory: %w", err)
	}
	var modelsImport string
	if schema.Models != nil {
		modelsImport, err = modelsImportPath(dir, schema.Models)
		if err != nil {
			return nil, err
		}
	}
	for i := range cfg.SQL {
		opts := &cfg.SQL[i].Gen.Go
		// sqlc joins out to the config directory even for absolute paths.
		if filepath.IsAbs(opts.Out) {
			opts.Out, err = filepath.Rel(filepath.Join(dir, ".pgxgen"), opts.Out)
			if err != nil {
				return nil, fmt.Errorf("resolve sqlc output directory: %w", err)
			}
		}
		if schema.Models != nil {
			if filepath.Join(dir, ".pgxgen", opts.Out) == resolveDir(dir, schema.Models.OutputDir) {
				return nil, fmt.Errorf("models.output_dir %q must differ from the sqlc output directory", schema.Models.OutputDir)
			}
			opts.OutputModelsImport = modelsImport
			opts.OutputModelsEmit = new(false)
		}
	}

	// Map overrides
	if schema.Sqlc != nil && schema.Sqlc.Overrides != nil {
		overrides := schema.Sqlc.Overrides
		goOverrides := &sqlcGoOverrides{}

		if overrides.Rename != nil {
			goOverrides.Rename = overrides.Rename
		}

		// Combine type overrides and column overrides into sqlc format
		var allOverrides []any
		for _, t := range overrides.Types {
			entry := map[string]any{
				"db_type": t.DbType,
				"go_type": queryGoType(t.GoType, schema.Models, modelsImport),
			}
			if t.Nullable {
				entry["nullable"] = true
			}
			allOverrides = append(allOverrides, entry)
		}
		for _, c := range overrides.Columns {
			entry := map[string]any{
				"column": c.Column,
			}
			if c.GoType != nil {
				entry["go_type"] = queryGoType(c.GoType, schema.Models, modelsImport)
			}
			if c.GoStructTag != "" {
				entry["go_struct_tag"] = c.GoStructTag
			}
			allOverrides = append(allOverrides, entry)
		}

		if len(allOverrides) > 0 {
			goOverrides.Overrides = allOverrides
		}

		if goOverrides.Rename != nil || len(goOverrides.Overrides) > 0 {
			cfg.Overrides = &sqlcOverrides{Go: goOverrides}
		}
	}

	return cfg, nil
}

func buildEntries(schema *config.SchemaConfig) []sqlcSQLEntry {
	var entries []sqlcSQLEntry
	defaults := getDefaults(schema)

	// Sort table names for deterministic output
	tableNames := slices.Sorted(maps.Keys(schema.Tables))

	for _, tableName := range tableNames {
		tableConfig := schema.Tables[tableName]
		parts := config.ParseTableKey(tableName)

		// Use Go name for directory resolution (schema-prefixed when applicable)
		goName := parts.GoName()
		queriesDir := schema.ResolveQueriesDir(goName)
		if tableConfig.QueriesDir != "" {
			queriesDir = tableConfig.QueriesDir
		}

		outputDir := schema.ResolveOutputDir(goName)
		if tableConfig.OutputDir != "" {
			outputDir = tableConfig.OutputDir
		}

		if queriesDir == "" || outputDir == "" {
			continue
		}

		entry := sqlcSQLEntry{
			Schema:  relFromPgxgenDir(schema.SchemaDir),
			Queries: relFromPgxgenDir(queriesDir),
			Engine:  schema.Engine,
			Gen: sqlcGen{
				Go: sqlcGenGo{
					Out:                      relFromPgxgenDir(outputDir),
					SqlPackage:               defaults.SqlPackage,
					EmitInterface:            defaults.EmitInterface,
					EmitJsonTags:             defaults.EmitJsonTags,
					EmitDbTags:               defaults.EmitDbTags,
					EmitEmptySlices:          defaults.EmitEmptySlices,
					EmitResultStructPointers: defaults.EmitResultStructPointers,
					EmitEnumValidMethod:      defaults.EmitEnumValidMethod,
					EmitAllEnumValues:        defaults.EmitAllEnumValues,
					EmitPreparedQueries:      defaults.EmitPreparedQueries,
					EmitExportedQueries:      defaults.EmitExportedQueries,
					EmitExactTableNames:      defaults.EmitExactTableNames,
					EmitParamsStructPointers: defaults.EmitParamsStructPointers,
					QueryParameterLimit:      defaults.QueryParameterLimit,
					JsonTagsCaseStyle:        defaults.JsonTagsCaseStyle,
				},
			},
		}

		// Apply per-table sqlc overrides
		if tableConfig.Sqlc != nil {
			if tableConfig.Sqlc.QueryParameterLimit != nil {
				entry.Gen.Go.QueryParameterLimit = tableConfig.Sqlc.QueryParameterLimit
			}
		}

		entries = append(entries, entry)
	}

	return entries
}

func getDefaults(schema *config.SchemaConfig) config.SqlcDefaultsConfig {
	if schema.Sqlc != nil && schema.Sqlc.Defaults != nil {
		return *schema.Sqlc.Defaults
	}
	return config.SqlcDefaultsConfig{}
}

// relFromPgxgenDir prefixes a relative path with "../" so it resolves correctly
// from .pgxgen/sqlc.yaml back to the project root.
func relFromPgxgenDir(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join("..", p)
}

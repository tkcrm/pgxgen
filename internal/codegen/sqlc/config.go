package sqlc

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/tkcrm/pgxgen/internal/codegen/outputpath"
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

// sqlc accepts a single path or a list. Keep the scalar form for existing
// one-directory configurations, including keep_generated_config output.
type queryPaths []string

func (paths queryPaths) MarshalYAML() (any, error) {
	if len(paths) == 1 {
		return paths[0], nil
	}
	return []string(paths), nil
}

type sqlcSQLEntry struct {
	selected    []string        // frozen input files, including planned SQL
	plannedOnly map[string]bool // files absent on disk that a template may omit
	filtered    bool            // keep explicit snapshot paths when excluding obsolete inputs
	Schema      string          `yaml:"schema"`
	Queries     queryPaths      `yaml:"queries"`
	Engine      string          `yaml:"engine"`
	Gen         sqlcGen         `yaml:"gen"`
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
// Relative paths start with "../" because the sqlc config lives in .pgxgen/.
func buildSQLCConfig(configDir string, schema *config.SchemaConfig) (*sqlcConfig, error) {
	return buildConfig(configDir, schema, schema.ResolvedTables(), false)
}

func buildConfig(configDir string, schema *config.SchemaConfig, tables []config.TableSettings, dryRun bool) (*sqlcConfig, error) {
	dir, err := filepath.Abs(configDir)
	if err != nil {
		return nil, fmt.Errorf("resolve config directory: %w", err)
	}
	entries, err := buildEntries(dir, schema, tables)
	if err != nil {
		return nil, err
	}
	// Source discovery and sqlc both glob absolute paths. A metacharacter
	// in the project prefix could silently select an unrelated directory.
	if len(entries) > 0 && strings.ContainsAny(dir, "*?[") {
		return nil, fmt.Errorf("sqlc requires a config directory without glob characters (* ? [), got %q", dir)
	}
	cfg := &sqlcConfig{Version: "2", SQL: entries}
	if dryRun || len(cfg.SQL) == 0 {
		return cfg, nil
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
		columns := overrides.Columns
		if schema.Models != nil {
			defaultSchema := "public"
			if schema.Engine == "sqlite" {
				defaultSchema = "main"
			}
			columns = overrides.QualifiedColumns(defaultSchema)
		}
		for _, c := range columns {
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

func buildEntries(dir string, schema *config.SchemaConfig, tables []config.TableSettings) ([]sqlcSQLEntry, error) {
	// Each output package must have a single sqlc invocation, and each query
	// directory must belong to just one package.
	type source struct {
		table string
		index int
	}
	outputs := make(map[string]source)
	queries := make(map[string]source)
	var entries []sqlcSQLEntry
	var modelsDir string
	defaults := getDefaults(schema)

	for _, table := range tables {
		tableName, queriesDir, outputDir := table.Key, table.QueriesDir, table.OutputDir
		if queriesDir == "" || outputDir == "" {
			continue
		}
		limit := table.QueryParameterLimit
		out, err := outputpath.Resolve(dir, outputDir)
		if err != nil {
			return nil, fmt.Errorf("resolve output_dir %q for table %q: %w", outputDir, tableName, err)
		}
		if schema.Models != nil && modelsDir == "" {
			modelsDir, err = outputpath.Resolve(dir, schema.Models.OutputDir)
			if err != nil {
				return nil, fmt.Errorf("resolve models.output_dir %q: %w", schema.Models.OutputDir, err)
			}
		}
		if out == modelsDir {
			return nil, fmt.Errorf("models.output_dir %q must differ from sqlc output_dir %q for table %q", schema.Models.OutputDir, outputDir, tableName)
		}
		input := resolveDir(dir, queriesDir)
		owner, grouped := outputs[out]
		if previous, ok := queries[input]; ok && (!grouped || previous.index != owner.index) {
			return nil, fmt.Errorf("queries_dir %q has conflicting destinations: table %q uses %q, table %q uses %q",
				queriesDir, previous.table, entries[previous.index].Gen.Go.Out, tableName, relFromPgxgenDir(outputDir))
		}
		if grouped {
			entry := &entries[owner.index]
			old := entry.Gen.Go.QueryParameterLimit
			if parameterLimit(old) != parameterLimit(limit) {
				return nil, fmt.Errorf("conflicting query_parameter_limit for %q: table %q (%s) uses %d, table %q (%s) uses %d",
					outputDir, owner.table, entry.Queries[0], parameterLimit(old), tableName, relFromPgxgenDir(queriesDir), parameterLimit(limit))
			}
			if old == nil {
				entry.Gen.Go.QueryParameterLimit = limit
			}
			if _, seen := queries[input]; !seen {
				entry.Queries = append(entry.Queries, relFromPgxgenDir(queriesDir))
				queries[input] = source{tableName, owner.index}
			}
			continue
		}

		outputs[out] = source{tableName, len(entries)}
		queries[input] = outputs[out]
		entry := sqlcSQLEntry{
			Schema:  relFromPgxgenDir(schema.SchemaDir),
			Queries: queryPaths{relFromPgxgenDir(queriesDir)},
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
					QueryParameterLimit:      limit,
					JsonTagsCaseStyle:        defaults.JsonTagsCaseStyle,
				},
			},
		}

		entries = append(entries, entry)
	}
	return entries, nil
}

// sqlc defaults to one positional argument before introducing a params struct.
func parameterLimit(limit *int) int {
	if limit == nil {
		return 1
	}
	return *limit
}

func getDefaults(schema *config.SchemaConfig) config.SqlcDefaultsConfig {
	if schema.Sqlc != nil && schema.Sqlc.Defaults != nil {
		return *schema.Sqlc.Defaults
	}
	return config.SqlcDefaultsConfig{}
}

// relFromPgxgenDir prefixes a relative path with "../" so it resolves correctly
// from the temporary .pgxgen/ configuration back to the project root.
func relFromPgxgenDir(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join("..", p)
}

package sqlc

import (
	"cmp"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tkcrm/pgxgen/internal/codegen/outputpath"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/gopackage"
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
	prepared, err := PrepareTables(configDir, schema, schema.ResolvedTables(), false, nil, nil)
	if err != nil {
		return nil, err
	}
	return prepared.cfg, nil
}

func buildConfig(dir string, schema *config.SchemaConfig, routes []queryRoute, routesOnly bool) (*sqlcConfig, error) {
	entries, err := buildEntries(dir, schema, routes)
	if err != nil {
		return nil, err
	}
	cfg := &sqlcConfig{Version: "2", SQL: entries}
	if routesOnly || len(cfg.SQL) == 0 {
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

func buildEntries(dir string, schema *config.SchemaConfig, routes []queryRoute) ([]sqlcSQLEntry, error) {
	// Each output package must have a single sqlc invocation, and each query
	// directory must belong to just one package.
	type source struct {
		label string
		index int
	}
	outputs := make(map[string]source)
	queries := make(map[string]source)
	var entries []sqlcSQLEntry
	var modelsDir string
	defaults := getDefaults(schema)

	for _, route := range routes {
		origin, queriesDir, outputDir, limit := route.owner, route.source, route.output, route.limit
		out, err := outputpath.Resolve(dir, outputDir)
		if err != nil {
			return nil, fmt.Errorf("resolve output_dir %q for %s: %w", outputDir, origin, err)
		}
		if schema.Models != nil && modelsDir == "" {
			modelsDir, err = outputpath.Resolve(dir, schema.Models.OutputDir)
			if err != nil {
				return nil, fmt.Errorf("resolve models.output_dir %q: %w", schema.Models.OutputDir, err)
			}
		}
		if out == modelsDir {
			return nil, fmt.Errorf("models.output_dir %q must differ from sqlc output_dir %q for %s", schema.Models.OutputDir, outputDir, origin)
		}
		input := resolveDir(dir, queriesDir)
		owner, grouped := outputs[out]
		if previous, ok := queries[input]; ok && (!grouped || previous.index != owner.index) {
			return nil, fmt.Errorf("queries_dir %q has conflicting destinations: %s uses %q, %s uses %q",
				queriesDir, previous.label, entries[previous.index].Gen.Go.Out, origin, relFromPgxgenDir(outputDir))
		}
		if grouped {
			entry := &entries[owner.index]
			old := entry.Gen.Go.QueryParameterLimit
			if parameterLimit(old) != parameterLimit(limit) {
				return nil, fmt.Errorf("conflicting query_parameter_limit for %q: %s (%s) uses %d, %s (%s) uses %d",
					outputDir, owner.label, entry.Queries[0], parameterLimit(old), origin, relFromPgxgenDir(queriesDir), parameterLimit(limit))
			}
			if old == nil {
				entry.Gen.Go.QueryParameterLimit = limit
			}
			if _, seen := queries[input]; !seen {
				entry.Queries = append(entry.Queries, relFromPgxgenDir(queriesDir))
				queries[input] = source{origin, owner.index}
			}
			continue
		}

		pkg, err := outputPackage(resolveDir(dir, outputDir))
		if err != nil {
			return nil, fmt.Errorf("output_dir %q for %s: %w", outputDir, origin, err)
		}
		outputs[out] = source{origin, len(entries)}
		queries[input] = outputs[out]
		entry := sqlcSQLEntry{
			Schema:  relFromPgxgenDir(schema.SchemaDir),
			Queries: queryPaths{relFromPgxgenDir(queriesDir)},
			Engine:  schema.Engine,
			Gen: sqlcGen{
				Go: sqlcGenGo{
					Package:                  pkg,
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

// Resolve the package before rebasing "." to ".." in .pgxgen and
// replacing the output directory with the private sqlc staging path.
func outputPackage(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	// Previous outputs can be stale or damaged. Only use handwritten Go
	// files to infer the package that the current generation must join.
	entries = slices.DeleteFunc(entries, func(entry os.DirEntry) bool {
		if entry.Type()&os.ModeSymlink != 0 {
			info, err := os.Stat(filepath.Join(dir, entry.Name()))
			if err != nil || !info.Mode().IsRegular() {
				return true
			}
		} else if !entry.Type().IsRegular() {
			return true
		}
		switch entry.Name() {
		case "db.go", "batch.go", "copyfrom.go", "models.go", "querier.go", "constants_gen.go":
		default:
			if !strings.HasSuffix(entry.Name(), ".sql.go") {
				return false
			}
		}
		// A handwritten batch.go or models.go is still a package hint.
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, entry.Name()), nil, parser.PackageClauseOnly|parser.ParseComments|parser.SkipObjectResolution)
		return err != nil || ast.IsGenerated(f)
	})
	existing, err := gopackage.Find(dir, entries, "")
	if err != nil {
		return "", err
	}
	name := cmp.Or(existing, filepath.Base(dir))
	if !token.IsIdentifier(name) || name == "_" || name == "documentation" {
		return "", fmt.Errorf("invalid package name %q", name)
	}
	return name, nil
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

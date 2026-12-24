package config

import (
	"bytes"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/tkcrm/pgxgen/internal/codegen/outputpath"
	"golang.org/x/mod/module"
	"gopkg.in/yaml.v3"
)

// Decode only the sqlc v2 settings that pgxgen can reproduce. KnownFields
// makes unsupported options an error instead of silently changing generation.
type legacySQLC struct {
	Version   string         `yaml:"version"`
	SQL       []*legacyEntry `yaml:"sql"`
	Overrides struct {
		Go legacyOverrides `yaml:"go"`
	} `yaml:"overrides"`
}

type legacyEntry struct {
	Name    string `yaml:"name"`
	Engine  string `yaml:"engine"`
	Schema  string `yaml:"schema"`
	Queries string `yaml:"queries"`
	Gen     struct {
		Go struct {
			Out                string `yaml:"out"`
			Package            string `yaml:"package"`
			SqlcDefaultsConfig `yaml:",inline"`
			Options            legacyOverrides `yaml:",inline"`
		} `yaml:"go"`
	} `yaml:"gen"`
}

type legacyOverrides struct {
	Rename    map[string]string `yaml:"rename"`
	Overrides []*struct {
		Engine      string `yaml:"engine"`
		Column      string `yaml:"column"`
		DbType      string `yaml:"db_type"`
		GoType      any    `yaml:"go_type"`
		GoStructTag string `yaml:"go_struct_tag"`
		Nullable    bool   `yaml:"nullable"`
	} `yaml:"overrides"`
}

type legacySchema struct {
	engine  string
	config  SqlcConfig
	queries map[string]*legacyEntry
}

// Normalize all input paths against their owner's directory and express the
// result relative to pgxgen.yaml, which remains in place after migration.
func migrationPath(root, base, value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", errors.New("missing path")
	}
	if !filepath.IsAbs(value) {
		value = filepath.Join(base, value)
	}
	rel, err := filepath.Rel(root, filepath.Clean(value))
	if err != nil {
		return "", err
	}
	return filepath.ToSlash(rel), nil
}

func migrateSQLC(schemas []SchemaConfig, sqlcCount int, pgxgenPath, sqlcPath string) error {
	data, err := os.ReadFile(sqlcPath)
	if err != nil {
		return err
	}
	var cfg legacySQLC
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return fmt.Errorf("parse sqlc v2: %w", err)
	}
	if err := decoder.Decode(&yaml.Node{}); !errors.Is(err, io.EOF) {
		return errors.New("expected a single sqlc YAML document")
	}
	if cfg.Version != "2" {
		return fmt.Errorf("expected sqlc version 2, got %q", cfg.Version)
	}
	if len(cfg.SQL) == 0 {
		return errors.New("expected at least one sql entry")
	}
	root, err := filepath.Abs(filepath.Dir(pgxgenPath))
	if err != nil {
		return err
	}
	base, err := filepath.Abs(filepath.Dir(sqlcPath))
	if err != nil {
		return err
	}
	outputs := make(map[string]*legacyEntry)
	groups := make(map[string]*legacySchema)
	for i, entry := range cfg.SQL {
		if entry == nil {
			return fmt.Errorf("sql[%d] is empty", i)
		}
		if err := entry.normalize(root, base); err != nil {
			return fmt.Errorf("sql[%d]: %w", i, err)
		}
		out, err := outputpath.Resolve(root, entry.Gen.Go.Out)
		if err != nil {
			return fmt.Errorf("sql[%d] gen.go.out: %w", i, err)
		}
		if prior := outputs[out]; prior != nil {
			if prior.Schema != entry.Schema {
				return fmt.Errorf("conflicting sqlc schemas %q and %q for output %q", prior.Schema, entry.Schema, out)
			}
			if prior.limit() != entry.limit() {
				return fmt.Errorf("conflicting query_parameter_limit for output %q: queries %q and %q", out, prior.Queries, entry.Queries)
			}
			if filepath.Base(prior.Gen.Go.Out) != filepath.Base(entry.Gen.Go.Out) {
				return fmt.Errorf("conflicting Go package names for output %q", out)
			}
		}
		outputs[out] = entry
		group := groups[entry.Schema]
		if group == nil {
			group = &legacySchema{queries: make(map[string]*legacyEntry)}
			groups[entry.Schema] = group
		}
		if err := group.add(entry, cfg.Overrides.Go); err != nil {
			return fmt.Errorf("sql[%d] schema %q: %w", i, entry.Schema, err)
		}
	}
	// Both sqlc.models.move and standalone generate.models write Go models.
	// Neither may share an output package with a legacy query generator.
	for _, schema := range schemas {
		if schema.Models == nil {
			continue
		}
		dir := schema.Models.OutputDir
		out, err := outputpath.Resolve(root, dir)
		if err != nil {
			return fmt.Errorf("models.output_dir %q: %w", dir, err)
		}
		if entry := outputs[out]; entry != nil {
			return fmt.Errorf("models.output_dir %q conflicts with gen.go.out for queries %q", dir, entry.Queries)
		}
	}
	for i := range schemas[:sqlcCount] {
		schema := &schemas[i]
		key, err := migrationPath(root, root, schema.SchemaDir)
		if err != nil {
			return err
		}
		group := groups[key]
		if group == nil {
			return fmt.Errorf("no unique sqlc match for schema_dir %q", schema.SchemaDir)
		}
		if err := group.apply(root, schema); err != nil {
			return fmt.Errorf("schema_dir %q: %w", schema.SchemaDir, err)
		}
		delete(groups, key)
	}
	if len(groups) > 0 {
		return fmt.Errorf("unmatched sqlc schemas %q", slices.Sorted(maps.Keys(groups)))
	}
	return nil
}

func (e *legacyEntry) limit() int {
	if limit := e.Gen.Go.QueryParameterLimit; limit != nil {
		return *limit
	}
	return 1 // sqlc default
}

func (e *legacyEntry) normalize(root, base string) error {
	goOpts := &e.Gen.Go
	var err error
	e.Schema, err = migrationPath(root, base, e.Schema)
	if err != nil {
		return fmt.Errorf("schema: %w", err)
	}
	e.Queries, err = migrationPath(root, base, e.Queries)
	if err != nil {
		return fmt.Errorf("queries: %w", err)
	}
	goOpts.Out, err = migrationPath(root, base, goOpts.Out)
	if err != nil {
		return fmt.Errorf("gen.go.out: %w", err)
	}
	if goOpts.Package != "" && goOpts.Package != filepath.Base(goOpts.Out) {
		return fmt.Errorf("cannot represent package %q in output directory %q", goOpts.Package, goOpts.Out)
	}
	switch e.Engine {
	case "postgresql", "sqlite", "mysql":
	default:
		return fmt.Errorf("unsupported engine %q", e.Engine)
	}
	switch goOpts.SqlPackage {
	case "":
		goOpts.SqlPackage = "database/sql"
	case "pgx/v4", "pgx/v5", "database/sql":
	default:
		return fmt.Errorf("unsupported sql_package %q", goOpts.SqlPackage)
	}
	if limit := goOpts.QueryParameterLimit; limit != nil && (*limit < 0 || *limit > math.MaxInt32) {
		return fmt.Errorf("invalid query_parameter_limit %d", *limit)
	}
	switch goOpts.JsonTagsCaseStyle {
	case "", "none", "camel", "pascal", "snake":
	default:
		return fmt.Errorf("unsupported json_tags_case_style %q", goOpts.JsonTagsCaseStyle)
	}
	return nil
}

func (g *legacySchema) add(e *legacyEntry, global legacyOverrides) error {
	if _, ok := g.queries[e.Queries]; ok {
		return fmt.Errorf("ambiguous queries directory %q", e.Queries)
	}
	overrides, err := migrateOverrides(e.Engine, global, e.Gen.Go.Options)
	if err != nil {
		return err
	}
	defaults := e.Gen.Go.SqlcDefaultsConfig
	defaults.QueryParameterLimit = nil // this option can differ per table
	opts := SqlcConfig{Defaults: &defaults, Overrides: overrides}
	if len(g.queries) == 0 {
		g.engine, g.config = e.Engine, opts
	} else if g.engine != e.Engine || !reflect.DeepEqual(g.config, opts) {
		return fmt.Errorf("conflicting engine, gen.go defaults or overrides for queries %q and %q", slices.Sorted(maps.Keys(g.queries)), e.Queries)
	}
	g.queries[e.Queries] = e
	return nil
}

func (g *legacySchema) apply(root string, schema *SchemaConfig) error {
	schema.Engine, schema.Sqlc = g.engine, &g.config
	if m := schema.Models; m != nil {
		d := g.config.Defaults
		m.SqlPackage, m.EmitJsonTags, m.EmitDbTags = d.SqlPackage, d.EmitJsonTags, d.EmitDbTags
	}
	// One source can supply defaults even when v1 omitted table output_dir.
	if len(g.queries) == 1 {
		for dir, e := range g.queries {
			schema.Defaults.QueriesDir = dir
			schema.Defaults.OutputDir = e.Gen.Go.Out
			g.config.Defaults.QueryParameterLimit = e.Gen.Go.QueryParameterLimit
		}
	}
	used := make(map[string]bool)
	for _, name := range slices.Sorted(maps.Keys(schema.Tables)) {
		tc := schema.Tables[name]
		dir := schema.Defaults.QueriesDir
		if tc.QueriesDir != "" {
			var err error
			dir, err = migrationPath(root, root, tc.QueriesDir)
			if err != nil {
				return fmt.Errorf("table %q queries: %w", name, err)
			}
		}
		if dir == "" {
			return fmt.Errorf("ambiguous queries for table %q: set crud.tables.%s.output_dir", name, name)
		}
		e := g.queries[dir]
		if e == nil {
			return fmt.Errorf("table %q output_dir %q matches no sqlc queries directory", name, dir)
		}
		if tc.Crud != nil && len(tc.Crud.Methods) > 0 {
			info, err := os.Stat(filepath.Join(root, dir))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if strings.ContainsAny(dir, "*?[]") || (info != nil && !info.IsDir()) {
				return fmt.Errorf("table %q requires a queries directory for CRUD, got %q", name, dir)
			}
		}
		if tc.OutputDir != "" {
			dest, err := migrationPath(root, root, tc.OutputDir)
			if err != nil {
				return err
			}
			if dest != e.Gen.Go.Out {
				return fmt.Errorf("table %q has conflicting constants output_dir %q and gen.go.out %q", name, tc.OutputDir, e.Gen.Go.Out)
			}
		}
		tc.QueriesDir, tc.OutputDir = dir, e.Gen.Go.Out
		if limit := e.Gen.Go.QueryParameterLimit; limit != nil {
			tc.Sqlc = &TableSqlcConfig{QueryParameterLimit: limit}
		}
		schema.Tables[name] = tc
		used[dir] = true
	}
	// v2 only passes queries to sqlc via a configured table, even for a
	// single directory containing only handwritten SQL.
	if len(used) != len(g.queries) {
		for _, dir := range slices.Sorted(maps.Keys(g.queries)) {
			if !used[dir] {
				return fmt.Errorf("cannot represent unmapped sqlc queries directory %q: set crud.tables.<table>.output_dir", dir)
			}
		}
	}
	return nil
}

// sqlc applies engine-specific global overrides before package overrides.
// Global rename keys take precedence over package rename keys.
func migrateOverrides(engine string, global, local legacyOverrides) (*SqlcOverridesConfig, error) {
	var result SqlcOverridesConfig
	if len(global.Rename)+len(local.Rename) > 0 {
		result.Rename = make(map[string]string)
		maps.Copy(result.Rename, local.Rename)
		maps.Copy(result.Rename, global.Rename)
	}
	for scope, options := range []legacyOverrides{global, local} {
		for i, o := range options.Overrides {
			if o == nil {
				return nil, fmt.Errorf("overrides[%d] is empty", i)
			}
			if o.Engine != "" {
				if scope != 0 {
					return nil, fmt.Errorf("gen.go.overrides[%d]: engine is only supported for global overrides", i)
				}
				switch o.Engine {
				case "postgresql", "mysql", "sqlite":
					if o.Engine != engine {
						continue
					}
				default:
					return nil, fmt.Errorf("overrides[%d]: unsupported engine %q", i, o.Engine)
				}
			}
			if (o.Column == "") == (o.DbType == "") {
				return nil, fmt.Errorf("overrides[%d]: expected exactly one of column or db_type", i)
			}
			if o.GoType != nil && !validMigrationGoType(o.GoType) {
				return nil, fmt.Errorf("overrides[%d]: invalid go_type", i)
			}
			if o.Column != "" {
				if n := strings.Count(o.Column, "."); n < 1 || n > 3 {
					return nil, fmt.Errorf("overrides[%d]: invalid column %q", i, o.Column)
				}
				if o.Nullable || (o.GoType == nil && o.GoStructTag == "") {
					return nil, fmt.Errorf("overrides[%d]: column requires go_type or go_struct_tag and cannot set nullable", i)
				}
				result.Columns = append(result.Columns, SqlcColumnOverride{Column: o.Column, GoType: o.GoType, GoStructTag: o.GoStructTag})
			} else {
				if o.GoType == nil || o.GoStructTag != "" {
					return nil, fmt.Errorf("overrides[%d]: db_type requires go_type and cannot set go_struct_tag", i)
				}
				result.Types = append(result.Types, SqlcTypeOverride{DbType: o.DbType, GoType: o.GoType, Nullable: o.Nullable})
			}
		}
	}
	if len(result.Rename)+len(result.Types)+len(result.Columns) == 0 {
		return nil, nil
	}
	return &result, nil
}

func validMigrationGoType(value any) bool {
	switch v := value.(type) {
	case string:
		// sqlc's scalar form accepts a basic Go type or a qualified
		// package type. Custom local types use the mapping form.
		if path, name, ok := strings.CutLast(strings.TrimPrefix(v, "*"), "."); ok {
			return module.CheckImportPath(path) == nil && token.IsIdentifier(name) && name != "_"
		}
		for _, basic := range types.Typ {
			if basic.Info() != 0 && basic.Info()&types.IsUntyped == 0 && basic.Name() == v {
				return true
			}
		}
		return false
	case map[string]any:
		name, _ := v["type"].(string)
		for key, item := range v {
			switch key {
			case "type", "import", "package":
				if _, ok := item.(string); !ok {
					return false
				}
			case "pointer", "slice":
				if _, ok := item.(bool); !ok {
					return false
				}
			default:
				return false
			}
		}
		path, _ := v["import"].(string)
		pkg, _ := v["package"].(string)
		if pkg != "" && (path == "" || !token.IsIdentifier(pkg) || pkg == "_") {
			return false
		}
		if path != "" {
			return module.CheckImportPath(path) == nil && token.IsIdentifier(name) && name != "_"
		}
		// Allow local pointer, slice and composite type expressions.
		spec, err := parser.ParseFile(token.NewFileSet(), "", "package p\ntype T "+name, parser.SkipObjectResolution)
		return err == nil && len(spec.Decls) == 1 && name != "_"
	default:
		return false
	}
}

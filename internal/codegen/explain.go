package codegen

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tkcrm/pgxgen/internal/codegen/outputpath"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

// Explain reads the same plan and rendered bytes as generation. Shared
// models need no compiler. Local models come from the isolated check worker.
func (o *Orchestrator) Explain(ctx context.Context, target string) (string, error) {
	preview, err := o.explainPreview(target)
	if err != nil {
		return "", err
	}
	plan, err := o.prepare(ctx, GenerateOpts{routesOnly: preview, checking: true})
	if err != nil {
		return "", err
	}
	in, settings, err := plan.explainTable(target)
	if err != nil {
		return "", err
	}
	// Overlapping project names may require the catalog to identify the
	// owning schema. Only a local model needs the full sqlc configuration.
	if preview && in.schema.Sqlc != nil && in.schema.Models == nil {
		plan, err = o.prepare(ctx, GenerateOpts{checking: true})
		if err != nil {
			return "", err
		}
		in, settings, err = plan.explainTable(target)
		if err != nil {
			return "", err
		}
	}
	table, err := in.catalog.UniqueTable(settings.Key)
	if err != nil {
		return "", fmt.Errorf("tables.%s: %w", settings.Key, err)
	}
	results, err := o.renderReadOnly(ctx, plan)
	if err != nil {
		return "", err
	}
	root, err := filepath.Abs(o.configDir)
	if err != nil {
		return "", err
	}
	report := explanation{
		root: root, in: in, settings: settings, table: in.schema.Tables[settings.Key],
		source: table, files: make(map[string][]byte),
	}
	for _, result := range results {
		if result.Action != ActionDelete {
			report.files[report.path(result.Path)] = result.Content
		}
	}
	if err := report.describe(plan); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return report.String(), nil
}

func (o *Orchestrator) explainPreview(target string) (bool, error) {
	var names []string
	var matches int
	var local bool
	for _, s := range o.cfg.Schemas {
		names = append(names, s.Name)
		if tail, ok := strings.CutPrefix(target, s.Name+"."); ok {
			if strings.TrimSpace(tail) == "" {
				return false, fmt.Errorf("expected schema.table or schema.namespace.table, got %q", target)
			}
			matches++
			local = s.Sqlc != nil && s.Models == nil
		}
	}
	if !strings.Contains(target, ".") {
		return false, fmt.Errorf("expected schema.table or schema.namespace.table, got %q", target)
	}
	if matches == 0 {
		slices.Sort(names)
		return false, fmt.Errorf("unknown project schema in %q (available: %s)", target, strings.Join(names, ", "))
	}
	return matches > 1 || !local, nil
}

// Project names can contain dots. Match the full pair, including the SQL
// namespace when given, before deciding whether the selection is ambiguous.
func (plan *generationPlan) explainTable(target string) (*schemaInput, config.TableSettings, error) {
	var available, matches []string
	var selected config.TableSettings
	var owner *schemaInput
	for _, in := range plan.inputs {
		ref, ok := strings.CutPrefix(target, in.schema.Name+".")
		if !ok {
			continue
		}
		for _, settings := range in.tables {
			key := config.ParseTableKey(settings.Key)
			qualified := settings.Key
			if key.Schema == "" {
				source := in.catalog.FindTable(settings.Key)
				if namespace := cmp.Or(source.Schema, in.catalog.DefaultSchema); namespace != "" {
					qualified = namespace + "." + key.Table
				}
			}
			name := in.schema.Name + "." + qualified
			available = append(available, name)
			if ref != key.Table && ref != qualified {
				continue
			}
			if slices.Contains(matches, name) {
				return nil, selected, fmt.Errorf("ambiguous table %q: the same table is configured more than once", name)
			}
			owner, selected = in, settings
			matches = append(matches, name)
		}
	}
	if len(matches) == 0 {
		return nil, selected, fmt.Errorf("unknown table %q (configured: %s)", target, cmp.Or(strings.Join(available, ", "), "none"))
	}
	if len(matches) > 1 {
		return nil, selected, fmt.Errorf("ambiguous table %q: matches %s", target, strings.Join(matches, " or "))
	}
	return owner, selected, nil
}

type explanation struct {
	strings.Builder
	root     string
	in       *schemaInput
	settings config.TableSettings
	table    config.TableConfig
	source   *catalog.Table
	files    map[string][]byte
}

func (r *explanation) printf(format string, args ...any) {
	fmt.Fprintf(&r.Builder, format, args...)
}

func (r *explanation) path(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		if rel, err := filepath.Rel(r.root, abs); err == nil {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(path)
}

func (r *explanation) describe(plan *generationPlan) error {
	s, t, key := r.in.schema, r.table, r.settings.Key
	prefix := "tables." + key + "."
	r.printf("%s.%s (%s)\n", s.Name, key, s.Engine)
	r.printf("Schema  %s [schema_dir]\n", filepath.ToSlash(s.SchemaDir))
	switch {
	case r.settings.InferPrimaryKey:
		from := "defaults.crud.infer_primary_key"
		if t.InferPrimaryKey != nil {
			from = prefix + "infer_primary_key"
		}
		r.printf("Key     %s [catalog via %s]\n", strings.Join(t.PrimaryColumns, ", "), from)
	case t.PrimaryColumn != "":
		r.printf("Key     %s [%sprimary_column]\n", t.PrimaryColumn, prefix)
	case len(t.PrimaryColumns) > 0:
		r.printf("Key     %s [%sprimary_columns]\n", strings.Join(t.PrimaryColumns, ", "), prefix)
	default:
		r.WriteString("Key     none configured\n")
	}
	if t.SoftDelete != nil {
		r.printf("Soft delete  %s [%ssoft_delete.column]\n", t.SoftDelete.Column, prefix)
	}
	var query queryInput
	for _, q := range r.in.queries {
		if q.table == key {
			query = q
			break
		}
	}
	var sql []byte
	if query.path != "" {
		sql = r.files[r.path(query.path)]
		if len(sql) > 0 {
			r.printf("Queries  %s [%s]\n", r.path(query.path), r.settings.QueriesSource)
		} else {
			r.WriteString("Queries  none (empty CRUD template)\n")
		}
	} else if r.settings.QueriesDir != "" {
		r.printf("Query source  %s [%s]\n", filepath.ToSlash(r.settings.QueriesDir), r.settings.QueriesSource)
	}
	modelPath, err := r.outputs(plan, query.dest, len(sql) > 0)
	if err != nil {
		return err
	}
	if s.Models != nil {
		modelPath = r.path(r.in.modelPath)
	}
	if err := r.columns(modelPath); err != nil {
		return err
	}
	for _, method := range query.methods {
		r.method(method)
	}
	if len(sql) > 0 {
		r.printf("\nSQL\n%s", sql)
	}
	for _, q := range r.in.queries {
		if q.custom != nil && q.custom.Table == key {
			r.printf("\nCustom query  %s in %s [custom_queries]\n", q.custom.Name, r.path(q.path))
			if err := r.queryOutput(q.dest); err != nil {
				return err
			}
		}
	}
	return nil
}

// sqlc may select an alias before the generated query's own filename.
func (r *explanation) queryOutput(dest string) error {
	if r.in.sqlc == nil {
		return nil
	}
	path, err := r.in.sqlc.QueryOutput(r.root, dest)
	if err != nil {
		return err
	}
	if path != "" && (r.in.schema.Models != nil || r.files[r.path(path)] != nil) {
		r.printf("Go queries  %s\n", r.path(path))
	}
	return nil
}

// Package grouping may collapse directory aliases. Use the first spelling
// selected by the plan for paths and the physical directory for identity.
func (r *explanation) outputs(plan *generationPlan, queryDest string, emitted bool) (string, error) {
	t := r.settings
	if t.OutputDir == "" {
		return "", nil
	}
	dir, err := outputpath.Resolve(r.root, t.OutputDir)
	if err != nil {
		return "", err
	}
	if t.Constants {
		for _, pkg := range plan.constants {
			if pkg.Dir == dir {
				from := "defaults.constants.include_column_names"
				if r.table.Constants != nil {
					if r.table.Constants.IncludeColumnNames != nil {
						from = "tables." + t.Key + ".constants.include_column_names"
					} else if !t.IncludeColumnNames {
						from = "tables." + t.Key + ".constants"
					}
				}
				r.printf("Constants  %s (package %s) [%s]\n  column names %t [%s]\n", r.path(pkg.Path), pkg.Name, t.OutputSource, t.IncludeColumnNames, from)
			}
		}
	}
	if r.in.sqlc == nil {
		return "", nil
	}
	for _, pkg := range r.in.sqlc.Outputs(r.root) {
		dest, err := outputpath.Resolve("", pkg.Dir)
		if err != nil {
			return "", err
		}
		if dest != dir {
			continue
		}
		r.printf("Go package  %s in %s [%s]\n", plan.packages[dir], r.path(pkg.Dir), t.OutputSource)
		if d := r.in.schema.Defaults; t.OutputSource == "defaults.output_dir_prefix" && (d.PackagePrefix != "" || d.PackageSuffix != "") {
			r.printf("  defaults.package_prefix %q, defaults.package_suffix %q\n", d.PackagePrefix, d.PackageSuffix)
		}
		if emitted {
			if err := r.queryOutput(queryDest); err != nil {
				return "", err
			}
		}
		driverSource := "sqlc default"
		if d := r.in.schema.Sqlc.Defaults; d != nil && d.SqlPackage != "" {
			driverSource = "sqlc.defaults.sql_package"
		}
		limitSource := "sqlc default"
		if r.table.Sqlc != nil && r.table.Sqlc.QueryParameterLimit != nil {
			limitSource = "tables." + t.Key + ".sqlc.query_parameter_limit"
		} else if t.QueryParameterLimit != nil {
			limitSource = "sqlc.defaults.query_parameter_limit"
		}
		r.printf("Driver  %s [%s], query_parameter_limit %d [%s]\n", pkg.Driver, driverSource, pkg.ParameterLimit, limitSource)
		if r.in.schema.Models == nil {
			return r.path(filepath.Join(pkg.Dir, "models.go")), nil
		}
		break
	}
	return "", nil
}

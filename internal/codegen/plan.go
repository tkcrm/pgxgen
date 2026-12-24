package codegen

import (
	"context"
	"errors"
	"fmt"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/go-playground/validator/v10"
	"github.com/tkcrm/pgxgen/internal/codegen/constants"
	"github.com/tkcrm/pgxgen/internal/codegen/crud"
	sqlcgen "github.com/tkcrm/pgxgen/internal/codegen/sqlc"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/sqlparser"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

// generationPlan is read-only after prepare. Its steps refer to the same
// catalog and resolved settings across validation, preview and generation.
type generationPlan struct {
	inputs           []*schemaInput
	steps            []generationStep
	constants        []constants.Package
	owners, packages map[string]string // physical file or directory -> owner or package name
	protected        fileRegistry
	cleanup          *cleanupPlan
	debug            bool
}

type generationStep struct {
	stage   string
	input   *schemaInput // constants span all schemas
	queries []queryInput // CRUD or custom SQL in render order
}

type schemaInput struct {
	schema    *config.SchemaConfig
	catalog   *catalog.Catalog
	files     []string
	tables    []config.TableSettings
	generator *crud.Generator
	queries   []queryInput
	modelPath string
	sqlc      *sqlcgen.PreparedConfig
}

type queryInput struct {
	path, dest string // project spelling and physical destination
	table      string
	methods    []crud.Method
	custom     *config.CustomQueryConfig
}

// prepare collects every producer before resolving any sqlc input. A
// handwritten package may consume generated SQL from a later schema.
func (o *Orchestrator) prepare(ctx context.Context, opts GenerateOpts) (*generationPlan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if o.cfg.Version != "2" || len(o.cfg.Schemas) == 0 {
		return nil, errors.New("version 2 requires at least one entry in schemas")
	}
	check := validator.New()
	check.RegisterTagNameFunc(func(f reflect.StructField) string {
		name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		return name
	})

	if err := checkInputPath(o.configPath); err != nil {
		return nil, err
	}
	cleanup, err := o.loadCleanup(opts)
	if err != nil {
		return nil, err
	}
	plan := &generationPlan{cleanup: cleanup, debug: opts.Debug}
	outputs := newOutputRegistry(cleanup)
	var constGen constants.Generator
	planned := make(sqlcgen.QueryOverlay)
	for i := range o.cfg.Schemas {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s := &o.cfg.Schemas[i]
		selected := *s
		if !opts.includes("models") && (s.Sqlc == nil || !opts.includes("sqlc")) {
			selected.Models = nil
		}
		if !opts.includes("sqlc") {
			selected.Sqlc = nil
		}
		if err := check.Struct(selected); err != nil {
			return nil, fmt.Errorf("schema %q (schemas[%d]): %w", s.Name, i, err)
		}
		if strings.TrimSpace(s.Name) == "" || strings.TrimSpace(s.SchemaDir) == "" {
			return nil, fmt.Errorf("schemas[%d]: name and schema_dir cannot be blank", i)
		}
		if m := selected.Models; m != nil {
			if err := o.checkDirectory("models.output_dir", m.OutputDir); err != nil {
				return nil, fmt.Errorf("schema %q: %w", s.Name, err)
			}
			if !token.IsIdentifier(m.PackageName) || m.PackageName == "_" {
				return nil, fmt.Errorf("schema %q: invalid models.package_name %q", s.Name, m.PackageName)
			}
		}
		start := time.Now()
		input, err := o.parseSchema(s)
		if err != nil {
			return nil, fmt.Errorf("schema %q: schema_dir %q: %w", s.Name, s.SchemaDir, err)
		}
		if opts.Debug {
			o.logger.Infof("[debug] parse schema %q: %s", s.Name, time.Since(start))
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := o.validateSchema(ctx, input, check, opts, &constGen); err != nil {
			return nil, fmt.Errorf("schema %q: %w", s.Name, err)
		}
		origin := fmt.Sprintf("schema %q (schemas[%d])", s.Name, i)
		if err := outputs.queries(input, origin, planned); err != nil {
			return nil, err
		}
		if len(input.queries) > 0 {
			firstCustom := len(input.queries) - len(s.CustomQueries)
			if firstCustom > 0 {
				plan.steps = append(plan.steps, generationStep{stage: "crud", input: input, queries: input.queries[:firstCustom]})
			}
			if firstCustom < len(input.queries) {
				plan.steps = append(plan.steps, generationStep{stage: "custom", input: input, queries: input.queries[firstCustom:]})
			}
		}
		if m := selected.Models; m != nil {
			dir := o.resolvePath(m.OutputDir)
			if opts.includes("models") {
				input.modelPath = filepath.Join(dir, m.GetOutputFileName())
				dest, err := outputs.file(input.modelPath, origin+" models")
				if err != nil {
					return nil, err
				}
				if filepath.Dir(dest) != dir {
					if err := outputs.goPackage(filepath.Dir(dest), origin+" models", m.PackageName, false); err != nil {
						return nil, err
					}
				}
				plan.steps = append(plan.steps, generationStep{stage: "models", input: input})
			}
			if err := outputs.goPackage(dir, origin+" models", m.PackageName, false); err != nil {
				return nil, err
			}
		}
		plan.inputs = append(plan.inputs, input)
	}

	// An implicit query directory may receive its only SQL from a later
	// schema. Collect all planned paths before activating sqlc packages.
	for i, input := range plan.inputs {
		if !opts.includes("sqlc") || input.schema.Sqlc == nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		input.sqlc, err = sqlcgen.PrepareTables(o.configDir, input.schema, input.tables, opts.routesOnly, planned, input.files)
		if err != nil {
			return nil, fmt.Errorf("schema %q: sqlc: %w", input.schema.Name, err)
		}
		origin := fmt.Sprintf("schema %q (schemas[%d]) sqlc", input.schema.Name, i)
		if err := outputs.sqlcPackages(input, o.configDir, origin); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	plan.constants, err = constGen.Plan(outputs.packages)
	if err != nil {
		return nil, err
	}
	for _, pkg := range plan.constants {
		outputs.packages[pkg.Dir] = pkg.Name
		if _, err := outputs.file(pkg.Path, "constants for schemas ["+strings.Join(pkg.Schemas, ", ")+"]"); err != nil {
			return nil, err
		}
	}
	if len(plan.constants) > 0 {
		plan.steps = append(plan.steps, generationStep{stage: "constants"})
	}
	if err := outputs.checkSQLCQueries(); err != nil {
		return nil, err
	}
	plan.owners, plan.packages = outputs.files, outputs.packages
	var removed sqlcgen.QueryOverlay
	var stale map[string]bool
	if cleanup.managesOutputs() {
		// Prior records are reserved for cleanup, but may still be read
		// as sqlc inputs when CRUD generation is not selected.
		plan.owners = maps.Clone(outputs.files)
		removed = make(sqlcgen.QueryOverlay)
		stale = make(map[string]bool)
		if err := cleanup.plan(ctx, plan.inputs, outputs, planned, removed, stale); err != nil {
			return nil, fmt.Errorf("auto_clean: %w", err)
		}
	}
	if err := o.protectInputs(ctx, plan, outputs); err != nil {
		return nil, err
	}
	checkQuery := func(dest string, info os.FileInfo, owner string) error {
		if _, generated := planned[dest]; generated {
			return nil
		}
		if prev := plan.owners[dest]; prev != "" {
			return outputConflict(dest, prev, owner)
		}
		if err := outputs.checkAlias(dest, info, owner); err != nil {
			return err
		}
		plan.protected.record(dest, info, owner)
		return nil
	}
	for _, input := range plan.inputs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if input.sqlc == nil {
			if opts.includes("models") {
				if err := sqlcgen.CheckStandaloneViews(o.configDir, input.schema, input.catalog, planned); err != nil {
					return nil, fmt.Errorf("schema %q: sqlc: %w", input.schema.Name, err)
				}
			}
			if input.schema.Sqlc != nil && len(outputs.existing) > 0 && (opts.includes("models") || opts.includes("constants")) {
				if err := o.checkPartialQueries(ctx, input, checkQuery); err != nil {
					return nil, fmt.Errorf("schema %q: check SQL inputs: %w", input.schema.Name, err)
				}
			}
			continue
		}
		if err := input.sqlc.SelectQueries(ctx, o.configDir, planned, removed, stale, checkQuery); err != nil {
			return nil, fmt.Errorf("schema %q: queries_dir: %w", input.schema.Name, err)
		}
		if err := input.sqlc.CheckViews(input.catalog); err != nil {
			return nil, fmt.Errorf("schema %q: sqlc: %w", input.schema.Name, err)
		}
		if !opts.routesOnly {
			plan.steps = append(plan.steps, generationStep{stage: "sqlc", input: input})
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return plan, nil
}

// parseSchema parses SQL files once and returns the catalog.
func (o *Orchestrator) parseSchema(schema *config.SchemaConfig) (*schemaInput, error) {
	raw := schema.SchemaDir
	if !filepath.IsAbs(raw) {
		raw = o.configDir + string(filepath.Separator) + raw
	}
	if err := checkInputPath(raw); err != nil {
		return nil, err
	}
	schemaDir := o.resolvePath(schema.SchemaDir)

	parser, err := sqlparser.NewParser(schema.Engine)
	if err != nil {
		return nil, fmt.Errorf("create parser: %w", err)
	}

	files, err := sqlparser.ResolveSchemaFiles(schemaDir)
	if err != nil {
		return nil, fmt.Errorf("resolve schema files from %s: %w", schemaDir, err)
	}

	cat, err := parser.ParseSchema(files)
	if err != nil {
		return nil, fmt.Errorf("parse schema: %w", err)
	}

	return &schemaInput{schema: schema, catalog: cat, files: files}, nil
}

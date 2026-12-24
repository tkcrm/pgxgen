package codegen

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"github.com/tkcrm/pgxgen/internal/codegen/crud"
	"github.com/tkcrm/pgxgen/internal/codegen/models"
	sqlcgen "github.com/tkcrm/pgxgen/internal/codegen/sqlc"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/engine"
	"github.com/tkcrm/pgxgen/internal/sqlparser"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

// GenerateOpts controls what to generate.
type GenerateOpts struct {
	DryRun  bool
	Debug   bool
	Targets []string // crud, models, constants, sqlc, all (empty = all)
}

// Orchestrator runs all generators in correct order.
type Orchestrator struct {
	logger     logger.Logger
	cfg        *config.V2Config
	configDir  string
	configName string
}

// NewOrchestrator creates a new orchestrator.
func NewOrchestrator(l logger.Logger, cfg *config.V2Config, configPath string) *Orchestrator {
	return &Orchestrator{
		logger:     l,
		cfg:        cfg,
		configDir:  filepath.Dir(configPath),
		configName: filepath.Base(configPath),
	}
}

func (o *Orchestrator) shouldRun(target string, opts GenerateOpts) bool {
	return len(opts.Targets) == 0 || slices.Contains(opts.Targets, "all") || slices.Contains(opts.Targets, target)
}

// Generate runs all configured generators.
func (o *Orchestrator) Generate(ctx context.Context, opts GenerateOpts) ([]GenerationResult, error) {
	plan, err := o.prepare(ctx, opts)
	if err != nil {
		return nil, err
	}

	results, err := o.render(ctx, plan, opts)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if plan.cleanup != nil {
		results, err = plan.cleanup.finish(results, opts.DryRun)
		if err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := WriteResultsContext(ctx, results, opts.DryRun); err != nil {
		return nil, fmt.Errorf("apply generation: %w", err)
	}
	if !opts.DryRun {
		for _, result := range results {
			if result.Action == ActionDelete {
				o.logger.Infof("deleted obsolete output %q", result.Path)
			}
		}
	}
	return results, nil
}

// render computes every requested output without publishing project files.
// sqlc must see all generated queries, including ones from a later schema.
func (o *Orchestrator) render(ctx context.Context, plan *generationPlan, opts GenerateOpts) ([]GenerationResult, error) {
	var allResults []GenerationResult
	queries := make(sqlcgen.QueryOverlay)
	for _, input := range plan.inputs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		schema, cat := *input.schema, input.catalog
		start := time.Now()
		o.logger.Infof("generating for schema %q (engine: %s)", schema.Name, schema.Engine)

		debugf := func(format string, args ...any) {
			if opts.Debug {
				o.logger.Infof("[debug] "+format, args...)
			}
		}

		firstResult := len(allResults)
		// 1. Generate CRUD SQL
		if o.shouldRun("crud", opts) && cat != nil {
			stepStart := time.Now()
			results, err := o.generateCrud(ctx, input)
			if err != nil {
				return nil, fmt.Errorf("generate crud for schema %s: %w", schema.Name, err)
			}
			allResults = append(allResults, results...)
			debugf("generate crud: %s (%d files)", time.Since(stepStart), len(results))
		}

		// 1b. Generate custom queries
		if o.shouldRun("crud", opts) && len(schema.CustomQueries) > 0 {
			stepStart := time.Now()
			results, err := o.generateCustomQueries(ctx, input)
			if err != nil {
				return nil, fmt.Errorf("generate custom queries for schema %s: %w", schema.Name, err)
			}
			allResults = append(allResults, results...)
			debugf("generate custom queries: %s (%d files)", time.Since(stepStart), len(results))
		}

		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if plan.cleanup != nil && len(allResults)-firstResult != len(input.queryScopes) {
			return nil, fmt.Errorf("auto_clean: schema %q has a CRUD template that rendered no SQL", schema.Name)
		}
		for i := firstResult; i < len(allResults); i++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			result := &allResults[i]
			if err := plan.cleanup.track("crud", []string{schema.Name}, result); err != nil {
				return nil, err
			}
			queries[result.dest] = sqlcgen.File{Path: result.Path, Content: result.Content}
		}

		// 2. Generate models (reuses parsed catalog + sqlc config for overrides/defaults)
		if o.shouldRun("models", opts) && schema.Models != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			stepStart := time.Now()
			data, err := models.Generate(&schema, cat)
			if err != nil {
				return nil, fmt.Errorf("generate models for schema %s: %w", schema.Name, err)
			}
			result := PrepareResult(input.modelPath, data)
			if err := plan.cleanup.track("models", []string{schema.Name}, &result); err != nil {
				return nil, err
			}
			allResults = append(allResults, result)
			debugf("generate models: %s", time.Since(stepStart))
		}

		if err := ctx.Err(); err != nil {
			return nil, err
		}
		o.logger.Infof("schema %q rendered in %s", schema.Name, time.Since(start))
	}

	for _, file := range plan.constants {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		result := PrepareResult(file.Path, file.Content)
		if err := plan.cleanup.track("constants", file.Schemas, &result); err != nil {
			return nil, err
		}
		allResults = append(allResults, result)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.DryRun {
		if plan.cleanup != nil {
			if err := plan.cleanup.preview(ctx, plan.inputs, queries); err != nil {
				return nil, err
			}
		}
		return allResults, nil
	}

	gen := sqlcgen.NewGenerator(o.logger, o.configDir)
	for _, input := range plan.inputs {
		if input.sqlc == nil {
			continue
		}
		start := time.Now()
		files, err := gen.Render(ctx, input.sqlc, queries)
		if err != nil {
			return nil, fmt.Errorf("run sqlc for schema %s: %w", input.schema.Name, err)
		}
		for _, file := range files {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			result := PrepareResult(file.Path, file.Content)
			if err := plan.cleanup.track("sqlc", []string{input.schema.Name}, &result); err != nil {
				return nil, err
			}
			allResults = append(allResults, result)
		}
		if opts.Debug {
			o.logger.Infof("[debug] sqlc generate: %s", time.Since(start))
		}
	}
	return allResults, nil
}

// parseSchema parses SQL files once and returns the catalog.
func (o *Orchestrator) parseSchema(schema *config.SchemaConfig) (*schemaInput, error) {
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

func (o *Orchestrator) generateCrud(ctx context.Context, input *schemaInput) ([]GenerationResult, error) {
	schema, cat := input.schema, input.catalog
	if len(schema.Tables) == 0 {
		return nil, nil
	}

	eng, err := engine.New(schema.Engine)
	if err != nil {
		return nil, err
	}

	gen := crud.New(eng, schema.Renames(), o.crudTemplateDir())

	tableNames := slices.Sorted(maps.Keys(schema.Tables))

	var results []GenerationResult

	for _, tableName := range tableNames {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		tableConfig := schema.Tables[tableName]
		parts := config.ParseTableKey(tableName)

		columns := crud.GetTableColumns(cat, tableName)
		if columns == nil {
			return nil, fmt.Errorf("table %q not found in schema", tableName)
		}

		var defaultCrud *config.CrudDefaultsConfig
		if schema.Defaults != nil {
			defaultCrud = schema.Defaults.Crud
		}

		if tableConfig.Crud == nil || len(tableConfig.Crud.Methods) == 0 {
			continue
		}
		goName := parts.GoName()
		outputPath := input.crudPaths[tableName]
		names := input.queryScopes[outputPath]
		data, err := gen.ForTable(cat.FindTable(tableName)).GenerateTable(parts.SQLTableName(), goName, tableConfig, defaultCrud, columns, names)
		if err != nil {
			return nil, fmt.Errorf("generate table %s: %w", tableName, err)
		}
		if len(data) != 0 {
			results = append(results, PrepareResult(outputPath, data))
		}
	}

	return results, nil
}

func (o *Orchestrator) generateCustomQueries(ctx context.Context, input *schemaInput) ([]GenerationResult, error) {
	var results []GenerationResult

	for i, cq := range input.schema.CustomQueries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		content := fmt.Sprintf("-- name: %s :%s\n%s\n", cq.Name, cq.Type, cq.SQL)

		outputPath := input.customPaths[i]
		names := input.queryScopes[outputPath]
		if err := names.Declare(cq.Name, "custom query "+cq.Name); err != nil {
			return nil, err
		}
		results = append(results, PrepareResult(outputPath, []byte(content)))
	}

	return results, nil
}

func (o *Orchestrator) resolvePath(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(o.configDir, p)
}

func (o *Orchestrator) crudTemplateDir() string {
	if o.cfg.Templates != nil && o.cfg.Templates.CrudDir != "" {
		return o.resolvePath(o.cfg.Templates.CrudDir)
	}
	return ""
}

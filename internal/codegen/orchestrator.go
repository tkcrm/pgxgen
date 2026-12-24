package codegen

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tkcrm/pgxgen/internal/codegen/constants"
	"github.com/tkcrm/pgxgen/internal/codegen/crud"
	"github.com/tkcrm/pgxgen/internal/codegen/models"
	"github.com/tkcrm/pgxgen/internal/codegen/naming"
	sqlcgen "github.com/tkcrm/pgxgen/internal/codegen/sqlc"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/engine"
	"github.com/tkcrm/pgxgen/internal/sqlparser"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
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
	logger    logger.Logger
	cfg       *config.V2Config
	configDir string
}

// NewOrchestrator creates a new orchestrator.
func NewOrchestrator(l logger.Logger, cfg *config.V2Config, configPath string) *Orchestrator {
	return &Orchestrator{
		logger:    l,
		cfg:       cfg,
		configDir: filepath.Dir(configPath),
	}
}

func (o *Orchestrator) shouldRun(target string, opts GenerateOpts) bool {
	return len(opts.Targets) == 0 || slices.Contains(opts.Targets, "all") || slices.Contains(opts.Targets, target)
}

// Generate runs all configured generators.
func (o *Orchestrator) Generate(ctx context.Context, opts GenerateOpts) ([]GenerationResult, error) {
	if err := o.cfg.ValidateWriteFilters(); err != nil {
		return nil, err
	}

	var allResults []GenerationResult
	var constGen constants.Generator
	queries := make(queryDirs)

	for _, schema := range o.cfg.Schemas {
		start := time.Now()
		o.logger.Infof("generating for schema %q (engine: %s)", schema.Name, schema.Engine)

		debugf := func(format string, args ...any) {
			if opts.Debug {
				o.logger.Infof("[debug] "+format, args...)
			}
		}

		// Parse schema ONCE — reuse for all generators
		var cat *catalog.Catalog
		needsParsing := o.shouldRun("crud", opts) || o.shouldRun("constants", opts) || o.shouldRun("models", opts)
		if needsParsing {
			stepStart := time.Now()
			var err error
			cat, err = o.parseSchema(&schema)
			if err != nil {
				return nil, fmt.Errorf("parse schema %s: %w", schema.Name, err)
			}
			debugf("parse schema: %s", time.Since(stepStart))
		}

		firstResult := len(allResults)
		// 1. Generate CRUD SQL
		if o.shouldRun("crud", opts) && cat != nil {
			stepStart := time.Now()
			results, err := o.generateCrud(&schema, cat, queries)
			if err != nil {
				return nil, fmt.Errorf("generate crud for schema %s: %w", schema.Name, err)
			}
			allResults = append(allResults, results...)
			debugf("generate crud: %s (%d files)", time.Since(stepStart), len(results))
		}

		// 1b. Generate custom queries
		if o.shouldRun("crud", opts) && len(schema.CustomQueries) > 0 {
			stepStart := time.Now()
			results, err := o.generateCustomQueries(&schema, queries)
			if err != nil {
				return nil, fmt.Errorf("generate custom queries for schema %s: %w", schema.Name, err)
			}
			allResults = append(allResults, results...)
			debugf("generate custom queries: %s (%d files)", time.Since(stepStart), len(results))
		}

		// 2. Generate models (reuses parsed catalog + sqlc config for overrides/defaults)
		if o.shouldRun("models", opts) && schema.Models != nil {
			stepStart := time.Now()
			data, err := models.Generate(&schema, cat)
			if err != nil {
				return nil, fmt.Errorf("generate models for schema %s: %w", schema.Name, err)
			}
			path := filepath.Join(o.resolvePath(schema.Models.OutputDir), schema.Models.GetOutputFileName())
			allResults = append(allResults, PrepareResult(path, data))
			debugf("generate models: %s", time.Since(stepStart))
		}

		// sqlc reads this schema's queries and model package from disk.
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := WriteResults(allResults[firstResult:], opts.DryRun); err != nil {
			return nil, fmt.Errorf("write results for schema %s: %w", schema.Name, err)
		}

		// 3. Run sqlc — skipped in dry-run because sqlc has no preview mode and
		// its inputs (CRUD SQL) were not written to disk.
		if !opts.DryRun && o.shouldRun("sqlc", opts) && schema.Sqlc != nil {
			stepStart := time.Now()
			gen := sqlcgen.NewGenerator(o.logger, o.configDir)
			if err := gen.RunContext(ctx, &schema); err != nil {
				return nil, fmt.Errorf("run sqlc for schema %s: %w", schema.Name, err)
			}
			debugf("sqlc generate: %s", time.Since(stepStart))
		}

		// Collect constants across schemas that share an output package.
		if o.shouldRun("constants", opts) && cat != nil {
			stepStart := time.Now()
			if err := constGen.AddSchema(o.configDir, &schema, cat); err != nil {
				return nil, fmt.Errorf("generate constants for schema %s: %w", schema.Name, err)
			}
			debugf("collect constants: %s", time.Since(stepStart))
		}

		o.logger.Infof("schema %q generated in %s", schema.Name, time.Since(start))
	}

	files, err := constGen.Files()
	if err != nil {
		return nil, err
	}
	start := len(allResults)
	for _, file := range files {
		allResults = append(allResults, PrepareResult(file.Path, file.Content))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := WriteResults(allResults[start:], opts.DryRun); err != nil {
		return nil, fmt.Errorf("write constants: %w", err)
	}
	return allResults, nil
}

// parseSchema parses SQL files once and returns the catalog.
func (o *Orchestrator) parseSchema(schema *config.SchemaConfig) (*catalog.Catalog, error) {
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

	return cat, nil
}

// Generated query files in the same directory share a sqlc method namespace.
type queryDir struct {
	files   map[string]string
	methods naming.Scope
}

type queryDirs map[string]queryDir

func (dirs queryDirs) reserve(path, origin string) (naming.Scope, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dir, file := filepath.Split(abs)
	q, ok := dirs[dir]
	if !ok {
		q = queryDir{files: make(map[string]string), methods: make(naming.Scope)}
		dirs[dir] = q
	}
	if prev, ok := q.files[file]; ok {
		return nil, fmt.Errorf("query file %q conflicts between %q and %q", path, prev, origin)
	}
	q.files[file] = origin
	return q.methods, nil
}

func (o *Orchestrator) generateCrud(schema *config.SchemaConfig, cat *catalog.Catalog, queries queryDirs) ([]GenerationResult, error) {
	if len(schema.Tables) == 0 {
		return nil, nil
	}

	eng, err := engine.New(schema.Engine)
	if err != nil {
		return nil, err
	}

	var templateDir string
	if o.cfg.Templates != nil && o.cfg.Templates.CrudDir != "" {
		templateDir = o.resolvePath(o.cfg.Templates.CrudDir)
	}
	gen := crud.New(eng, schema.Renames(), templateDir)

	tableNames := slices.Sorted(maps.Keys(schema.Tables))

	var results []GenerationResult

	for _, tableName := range tableNames {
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
		queriesDir := schema.ResolveQueriesDir(tableName)
		if queriesDir == "" {
			return nil, fmt.Errorf("no queries_dir resolved for table %s", tableName)
		}

		outputPath := filepath.Join(o.resolvePath(queriesDir), goName+"_gen.sql")
		names, err := queries.reserve(outputPath, tableName)
		if err != nil {
			return nil, err
		}
		data, err := gen.GenerateTable(parts.SQLTableName(), goName, tableConfig, defaultCrud, columns, names)
		if err != nil {
			return nil, fmt.Errorf("generate table %s: %w", tableName, err)
		}
		if len(data) != 0 {
			results = append(results, PrepareResult(outputPath, data))
		}
	}

	return results, nil
}

func (o *Orchestrator) generateCustomQueries(schema *config.SchemaConfig, queries queryDirs) ([]GenerationResult, error) {
	var results []GenerationResult

	for _, cq := range schema.CustomQueries {
		content := fmt.Sprintf("-- name: %s :%s\n%s\n", cq.Name, cq.Type, cq.SQL)

		var queriesDir string
		if cq.OutputDir != "" {
			queriesDir = cq.OutputDir
		} else if cq.Table != "" {
			queriesDir = schema.ResolveQueriesDir(cq.Table)
		}
		if queriesDir == "" {
			return nil, fmt.Errorf("custom query %q: no output_dir or table specified", cq.Name)
		}

		fileName := fmt.Sprintf("custom_%s_gen.sql", strings.ToLower(cq.Name))
		outputPath := filepath.Join(o.resolvePath(queriesDir), fileName)
		names, err := queries.reserve(outputPath, cq.Name)
		if err != nil {
			return nil, err
		}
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

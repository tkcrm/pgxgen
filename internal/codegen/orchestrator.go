package codegen

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/tkcrm/pgxgen/internal/codegen/models"
	"github.com/tkcrm/pgxgen/internal/codegen/naming"
	sqlcgen "github.com/tkcrm/pgxgen/internal/codegen/sqlc"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

// GenerateOpts controls what to generate.
type GenerateOpts struct {
	checking   bool // Check and explain can inspect edited outputs without authorizing writes.
	routesOnly bool // Explain shared models without compiling query packages.
	DryRun     bool
	Debug      bool
	Targets    []string // crud, models, constants, sqlc, all (empty = all)
}

// Orchestrator runs all generators in correct order.
type Orchestrator struct {
	logger     logger.Logger
	cfg        *config.V2Config
	configPath string
	configDir  string
	configName string
	renderSQLC func(context.Context, *sqlcgen.PreparedConfig, sqlcgen.QueryOverlay) ([]sqlcgen.File, error)
}

// NewOrchestrator creates a new orchestrator.
func NewOrchestrator(l logger.Logger, cfg *config.V2Config, configPath string) *Orchestrator {
	return &Orchestrator{
		logger:     l,
		cfg:        cfg,
		configPath: configPath,
		configDir:  filepath.Dir(configPath),
		configName: filepath.Base(configPath),
		renderSQLC: sqlcgen.NewGenerator(l, filepath.Dir(configPath)).Render,
	}
}

func (opts GenerateOpts) includes(target string) bool {
	return len(opts.Targets) == 0 || slices.Contains(opts.Targets, "all") || slices.Contains(opts.Targets, target)
}

// Generate runs all configured generators.
func (o *Orchestrator) Generate(ctx context.Context, opts GenerateOpts) ([]GenerationResult, error) {
	plan, err := o.prepare(ctx, opts)
	if err != nil {
		return nil, err
	}

	render := o.render
	if opts.DryRun {
		// Isolate the worker like check, but keep generation's ownership checks.
		render = o.renderReadOnly
	}
	results, err := render(ctx, plan)
	if err != nil {
		return nil, err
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

// render computes the proposed file changes, including obsolete outputs.
// A fresh name scope and cleanup state let us render a plan more than once.
func (o *Orchestrator) render(ctx context.Context, plan *generationPlan) ([]GenerationResult, error) {
	cleanup := plan.cleanup.forRender()
	queries := make(sqlcgen.QueryOverlay)
	scopes := make(map[string]naming.Scope)
	var results []GenerationResult
	compare := func(stage string, schemas []string, path string, content []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		r := PrepareResult(path, content)
		if err := cleanup.track(stage, schemas, &r); err != nil {
			return err
		}
		// SQLC discovers outputs during compilation. A link can also
		// change its target between planning and rendering.
		if r.Action != ActionUnchanged {
			if err := plan.protected.checkFile(r.dest, r.original, stage); err != nil {
				return err
			}
		}
		if stage == "crud" {
			queries[r.dest] = sqlcgen.File{Path: r.Path, Content: r.Content}
		}
		results = append(results, r)
		return nil
	}

	for _, step := range plan.steps {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		in := step.input
		if step.stage == "constants" {
			for _, pkg := range plan.constants {
				data, err := pkg.Render()
				if err != nil {
					return nil, fmt.Errorf("generate constants %s: %w", pkg.Path, err)
				}
				if err := compare(step.stage, pkg.Schemas, pkg.Path, data); err != nil {
					return nil, err
				}
			}
			continue
		}

		start := time.Now()
		schema := in.schema
		owner := []string{schema.Name}
		o.logger.Infof("generating for schema %q (engine: %s, stage: %s)", schema.Name, schema.Engine, step.stage)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		switch step.stage {
		case "crud", "custom":
			for _, q := range step.queries {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				dir := filepath.Dir(q.dest)
				if scopes[dir] == nil {
					scopes[dir] = make(naming.Scope)
				}
				data, err := in.renderQuery(q, scopes[dir])
				if err != nil {
					return nil, fmt.Errorf("generate crud for schema %s: %w", schema.Name, err)
				}
				if len(data) == 0 {
					if cleanup.managesOutputs() {
						return nil, fmt.Errorf("auto_clean: schema %q has a CRUD template that rendered no SQL", schema.Name)
					}
					continue
				}
				if err := compare("crud", owner, q.path, data); err != nil {
					return nil, err
				}
			}
			if plan.debug {
				if step.stage == "custom" {
					o.logger.Infof("[debug] generate custom queries: %s", time.Since(start))
				} else {
					o.logger.Infof("[debug] generate crud: %s", time.Since(start))
				}
			}
		case "models":
			data, err := models.Generate(schema, in.catalog)
			if err != nil {
				return nil, fmt.Errorf("generate models for schema %s: %w", schema.Name, err)
			}
			if err := compare(step.stage, owner, in.modelPath, data); err != nil {
				return nil, err
			}
			if plan.debug {
				o.logger.Infof("[debug] generate models: %s", time.Since(start))
			}
		case "sqlc":
			files, err := o.renderSQLC(ctx, in.sqlc, queries)
			if err != nil {
				return nil, fmt.Errorf("run sqlc for schema %s: %w", schema.Name, err)
			}
			for _, file := range files {
				if err := compare(step.stage, owner, file.Path, file.Content); err != nil {
					return nil, err
				}
			}
			if plan.debug {
				o.logger.Infof("[debug] sqlc generate: %s", time.Since(start))
			}
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		o.logger.Infof("schema %q %s rendered in %s", schema.Name, step.stage, time.Since(start))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := plan.checkGeneratedDeclarations(ctx, results, cleanup); err != nil {
		return nil, err
	}
	if cleanup.opts.routesOnly {
		// Explain has no compiled sqlc outputs to record in the manifest.
		return results, nil
	}
	return cleanup.finish(results)
}

func (in *schemaInput) renderQuery(q queryInput, names naming.Scope) ([]byte, error) {
	if cq := q.custom; cq != nil {
		if err := names.Declare(cq.Name, "custom query "+cq.Name); err != nil {
			return nil, err
		}
		return fmt.Appendf(nil, "-- name: %s :%s\n%s\n", cq.Name, cq.Type, cq.SQL), nil
	}
	data, err := in.generator.RenderMethods(q.table, q.methods, names)
	if err != nil {
		return nil, fmt.Errorf("generate table %s: %w", q.table, err)
	}
	return data, nil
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

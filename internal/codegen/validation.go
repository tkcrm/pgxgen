package codegen

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/go-playground/validator/v10"
	"github.com/tkcrm/pgxgen/internal/codegen/constants"
	"github.com/tkcrm/pgxgen/internal/codegen/crud"
	"github.com/tkcrm/pgxgen/internal/codegen/naming"
	sqlcgen "github.com/tkcrm/pgxgen/internal/codegen/sqlc"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/engine"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

type schemaInput struct {
	schema      *config.SchemaConfig
	catalog     *catalog.Catalog
	files       []string
	modelPath   string
	queryScopes map[string]naming.Scope
	crudPaths   map[string]string
	customPaths []string
	sqlc        *sqlcgen.PreparedConfig
}

// Validate checks every configured stage without writing files.
func (o *Orchestrator) Validate() error {
	return o.ValidateContext(context.Background())
}

// ValidateContext lets watch stop during initial validation.
func (o *Orchestrator) ValidateContext(ctx context.Context) error {
	plan, err := o.prepare(ctx, GenerateOpts{})
	if err != nil {
		return err
	}
	for _, in := range plan.inputs {
		o.logger.Infof("schema %q: valid (%d tables, %d SQL files)", in.schema.Name, len(in.schema.Tables), len(in.files))
	}
	return nil
}

// prepare uses the merged config and parses each catalog once, before any
// generator can write an earlier schema's output.
func (o *Orchestrator) prepare(ctx context.Context, opts GenerateOpts) (*generationPlan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := o.cfg.ValidateWriteFilters(); err != nil {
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

	cleanup, err := o.loadCleanup(opts)
	if err != nil {
		return nil, err
	}
	outputs := newOutputRegistry()
	var constGen constants.Generator
	planned := make(map[string]bool)
	inputs := make([]*schemaInput, 0, len(o.cfg.Schemas))
	for i := range o.cfg.Schemas {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s := &o.cfg.Schemas[i]
		selected := *s
		if !o.shouldRun("models", opts) && (s.Sqlc == nil || !o.shouldRun("sqlc", opts)) {
			selected.Models = nil
		}
		if !o.shouldRun("sqlc", opts) {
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
		if err := o.validateSchema(ctx, input, check, opts); err != nil {
			return nil, fmt.Errorf("schema %q: %w", s.Name, err)
		}
		origin := fmt.Sprintf("schema %q (schemas[%d])", s.Name, i)
		if err := outputs.queries(input, origin, planned); err != nil {
			return nil, err
		}
		if m := selected.Models; m != nil {
			dir := o.resolvePath(m.OutputDir)
			if o.shouldRun("models", opts) {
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
			}
			if err := outputs.goPackage(dir, origin+" models", m.PackageName, false); err != nil {
				return nil, err
			}
		}
		if o.shouldRun("constants", opts) {
			if err := constGen.AddSchema(o.configDir, s, input.catalog); err != nil {
				return nil, fmt.Errorf("generate constants for schema %s: %w", s.Name, err)
			}
		}
		if selected.Sqlc != nil {
			if cleanup == nil {
				checked := make(map[string]bool)
				for _, key := range slices.Sorted(maps.Keys(s.Tables)) {
					if err := ctx.Err(); err != nil {
						return nil, err
					}
					source := s.ResolveQueriesDir(key)
					if checked[source] {
						continue
					}
					checked[source] = true
					if err := sqlcgen.CheckQuerySource(o.configDir, source, planned); err != nil {
						return nil, fmt.Errorf("schema %q: table %q: queries_dir: %w", s.Name, key, err)
					}
				}
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			input.sqlc, err = sqlcgen.Prepare(o.configDir, s, opts.DryRun)
			if err != nil {
				return nil, fmt.Errorf("schema %q: sqlc: %w", s.Name, err)
			}
			if err := outputs.sqlcPackages(input, o.configDir, origin+" sqlc"); err != nil {
				return nil, err
			}
		}
		inputs = append(inputs, input)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	files, err := constGen.FilesForPackages(outputs.packages)
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		if _, err := outputs.file(file.Path, "constants for schemas ["+strings.Join(file.Schemas, ", ")+"]"); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := outputs.checkSQLCQueries(); err != nil {
		return nil, err
	}
	if cleanup != nil {
		if err := cleanup.plan(ctx, inputs, outputs); err != nil {
			return nil, fmt.Errorf("auto_clean: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &generationPlan{inputs: inputs, constants: files, cleanup: cleanup}, nil
}

func (o *Orchestrator) validateSchema(ctx context.Context, in *schemaInput, check *validator.Validate, opts GenerateOpts) error {
	s := in.schema
	eng, err := engine.New(s.Engine)
	if err != nil {
		return err
	}
	gen := crud.New(eng, s.Renames(), o.crudTemplateDir())
	in.crudPaths = make(map[string]string)
	for _, key := range slices.Sorted(maps.Keys(s.Tables)) {
		if err := ctx.Err(); err != nil {
			return err
		}
		columns := crud.GetTableColumns(in.catalog, key)
		if columns == nil {
			return fmt.Errorf("table %q not found in SQL schema", key)
		}
		if err := o.validateTable(in, key, columns, gen, opts); err != nil {
			return fmt.Errorf("table %q: %w", key, err)
		}
	}
	if o.shouldRun("crud", opts) {
		for i, q := range s.CustomQueries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := check.Struct(q); err != nil {
				return fmt.Errorf("custom_queries[%d]: %w", i, err)
			}
			if err := make(naming.Scope).Declare(q.Name, "custom query"); err != nil {
				return fmt.Errorf("custom_queries[%d].name: %w", i, err)
			}
			dir, field := q.OutputDir, "output_dir"
			if dir == "" {
				if q.Table == "" || in.catalog.FindTable(q.Table) == nil {
					return fmt.Errorf("custom_queries[%d].table %q not found: specify a table or output_dir", i, q.Table)
				}
				dir, field = s.ResolveQueriesDir(q.Table), "queries_dir"
			}
			if err := o.checkDirectory(field, dir); err != nil {
				return fmt.Errorf("custom_queries[%d] %q: %w", i, q.Name, err)
			}
			name := "custom_" + strings.ToLower(q.Name) + "_gen.sql"
			in.customPaths = append(in.customPaths, filepath.Join(o.resolvePath(dir), name))
		}
	}
	return nil
}

func (o *Orchestrator) validateTable(in *schemaInput, key string, columns []string, gen *crud.Generator, opts GenerateOpts) error {
	s := in.schema
	t := s.Tables[key]
	if err := gen.ValidateTableColumns(t, columns); err != nil {
		return err
	}

	sqlc := s.Sqlc != nil && o.shouldRun("sqlc", opts)
	constants := t.Constants != nil || (s.Defaults != nil && s.Defaults.Constants != nil && s.Defaults.Constants.IncludeColumnNames)
	methods := t.Crud != nil && len(t.Crud.Methods) > 0 && o.shouldRun("crud", opts)
	queries := s.ResolveQueriesDir(key)
	if methods {
		if err := o.checkDirectory("queries_dir", queries); err != nil {
			return err
		}
	} else if sqlc && strings.TrimSpace(queries) == "" {
		// A sqlc input can also be an individual file or a glob.
		return errors.New("queries_dir is required")
	}
	if sqlc || (constants && o.shouldRun("constants", opts)) {
		out := cmp.Or(t.OutputDir, s.ResolveOutputDir(config.ParseTableKey(key).GoName()))
		if err := o.checkDirectory("output_dir", out); err != nil {
			return err
		}
	}
	if methods {
		var defaults *config.CrudDefaultsConfig
		if s.Defaults != nil {
			defaults = s.Defaults.Crud
		}
		in.crudPaths[key] = filepath.Join(o.resolvePath(queries), config.ParseTableKey(key).GoName()+"_gen.sql")
		if err := gen.ValidateMethods(key, in.catalog.FindTable(key).Schema, t, defaults, columns); err != nil {
			return err
		}
		if _, enabled := t.Crud.Methods["batch_create"]; enabled && sqlc {
			if err := o.validateBatchCreate(s, key, columns, gen, defaults); err != nil {
				return fmt.Errorf("crud.methods.batch_create: %w", err)
			}
		}
	}
	return nil
}

func (o *Orchestrator) validateBatchCreate(s *config.SchemaConfig, key string, columns []string, gen *crud.Generator, defaults *config.CrudDefaultsConfig) error {
	driverErr := sqlcgen.CheckBatchDriver(s)
	if driverErr == nil || o.crudTemplateDir() == "" {
		return driverErr
	}
	// A custom template may implement a batch insert with :exec. Render
	// only that method to check its actual annotation before any writes.
	t := s.Tables[key]
	t.Crud = &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{"batch_create": t.Crud.Methods["batch_create"]}}
	parts := config.ParseTableKey(key)
	data, err := gen.GenerateTable(parts.SQLTableName(), parts.GoName(), t, defaults, columns, make(naming.Scope))
	if err != nil {
		return err
	}
	if sqlcgen.UsesCopyFrom(string(data), s.Engine) {
		return driverErr
	}
	return nil
}

// Output directories are created only during generation.
func (o *Orchestrator) checkDirectory(field, dir string) error {
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("%s is required", field)
	}
	info, err := os.Stat(o.resolvePath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s %q is not a directory", field, dir)
	}
	return nil
}

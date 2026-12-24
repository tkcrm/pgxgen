package codegen

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/go-playground/validator/v10"
	"github.com/tkcrm/pgxgen/internal/codegen/constants"
	"github.com/tkcrm/pgxgen/internal/codegen/crud"
	"github.com/tkcrm/pgxgen/internal/codegen/models"
	"github.com/tkcrm/pgxgen/internal/codegen/naming"
	sqlcgen "github.com/tkcrm/pgxgen/internal/codegen/sqlc"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/engine"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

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

func (o *Orchestrator) validateSchema(ctx context.Context, in *schemaInput, check *validator.Validate, opts GenerateOpts, constGen *constants.Generator) error {
	in.tables = in.schema.ResolvedTables()
	if err := o.resolvePrimaryKeys(ctx, in); err != nil {
		return err
	}
	s := in.schema
	if err := s.ValidateWriteFilters(); err != nil {
		return err
	}
	eng, err := engine.New(s.Engine)
	if err != nil {
		return err
	}
	in.generator = crud.New(eng, s.Renames(), o.crudTemplateDir())
	for _, settings := range in.tables {
		key := settings.Key
		if err := ctx.Err(); err != nil {
			return err
		}
		table := in.catalog.FindTable(key)
		if table == nil {
			return fmt.Errorf("table %q not found in SQL schema", key)
		}
		if err := o.validateTable(in, settings, table, opts); err != nil {
			return fmt.Errorf("table %q: %w", key, err)
		}
		if opts.includes("constants") {
			if err := constGen.AddTable(o.configDir, s, settings, table); err != nil {
				return fmt.Errorf("table %q constants: %w", key, err)
			}
		}
	}
	if opts.includes("crud") {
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
			name := q.Filename()
			in.queries = append(in.queries, queryInput{custom: &q, path: filepath.Join(o.resolvePath(dir), name)})
		}
	}
	return nil
}

func (o *Orchestrator) validateTable(in *schemaInput, settings config.TableSettings, table *catalog.Table, opts GenerateOpts) error {
	s, key := in.schema, settings.Key
	t := s.Tables[key]
	columns, gen := crud.TableColumns(table), in.generator.ForTable(in.catalog, table)
	if err := gen.ValidateTableColumns(t, columns); err != nil {
		return err
	}

	sqlc := s.Sqlc != nil && opts.includes("sqlc")
	methods := t.Crud != nil && len(t.Crud.Methods) > 0 && opts.includes("crud")
	if s.Engine == "sqlite" {
		if err := validateSQLiteKeyOverrides(s, settings, table, methods); err != nil {
			return err
		}
	}
	queries := settings.QueriesDir
	if methods {
		if err := o.checkDirectory("queries_dir", queries); err != nil {
			return err
		}
	} else if sqlc && strings.TrimSpace(queries) == "" {
		// A sqlc input can also be an individual file or a glob.
		return errors.New("queries_dir is required")
	}
	if sqlc || (settings.Constants && opts.includes("constants")) {
		if err := o.checkDirectory("output_dir", settings.OutputDir); err != nil {
			return err
		}
	}
	if methods {
		var defaults *config.CrudDefaultsConfig
		if s.Defaults != nil {
			defaults = s.Defaults.Crud
		}
		infer, skip := t.WriteColumnOptions(defaults)
		if infer || skip {
			for method := range t.Crud.Methods {
				insert := method == "create" || method == "batch_create"
				if insert || infer && (method == "update" || method == "delete" && t.SoftDelete != nil) {
					if _, err := in.catalog.PrimaryKeyColumns(key); err != nil && !errors.Is(err, catalog.ErrNoPrimaryKey) {
						return fmt.Errorf("cannot infer write columns: %w", err)
					}
					break
				}
			}
		}
		path := filepath.Join(o.resolvePath(queries), config.ParseTableKey(key).GoName()+"_gen.sql")
		prepared, err := gen.PrepareMethods(key, table.Schema, t, defaults, columns)
		if err != nil {
			return err
		}
		in.queries = append(in.queries, queryInput{table: key, path: path, methods: prepared})
		for _, method := range prepared {
			if !sqlc || method.Key != "batch_create" {
				continue
			}
			if err := o.validateBatchCreate(s, key, method, gen); err != nil {
				return fmt.Errorf("crud.methods.batch_create: %w", err)
			}
		}
	}
	return nil
}

func validateSQLiteKeyOverrides(s *config.SchemaConfig, settings config.TableSettings, table *catalog.Table, methods bool) error {
	var cursor []string
	if methods {
		if find := s.Tables[settings.Key].Crud.Methods["find"]; find != nil && find.Cursor != nil {
			cursor = find.Cursor.Columns
		}
	}
	for _, col := range table.Columns {
		var field string
		switch {
		case settings.InferPrimaryKey && col.IsPrimary:
			field = "infer_primary_key"
		case slices.Contains(cursor, col.Name):
			field = "crud.methods.find.cursor"
		default:
			continue
		}
		// SQLite assigns integer affinity to declarations containing INT.
		if strings.Contains(strings.ToUpper(col.Type), "INT") {
			if typ := models.SQLiteFloatOverride(s, table, col); typ != "" {
				return fmt.Errorf("%s: SQLite column %q can lose precision with the %s override. Use int64 for integer keys", field, col.Name, typ)
			}
		}
	}
	return nil
}

func (o *Orchestrator) validateBatchCreate(s *config.SchemaConfig, key string, method crud.Method, gen *crud.Generator) error {
	driverErr := sqlcgen.CheckBatchDriver(s)
	if driverErr == nil || o.crudTemplateDir() == "" {
		return driverErr
	}
	// A custom template may implement a batch insert with :exec.
	data, err := gen.RenderMethods(key, []crud.Method{method}, make(naming.Scope))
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

package codegen

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	sqlcgen "github.com/tkcrm/pgxgen/internal/codegen/sqlc"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func TestSQLCInputsFromLaterSchema(t *testing.T) {
	for _, name := range []string{"crud", "custom"} {
		t.Run(name, func(t *testing.T) {
			root, path := setupTestProject(t)
			cfg := newTestConfig(true)
			source := newTestConfig(false).Schemas[0]
			source.Name = "producer"
			consumer := &cfg.Schemas[0]
			table := consumer.Tables["users"]
			table.Crud = nil
			consumer.Tables["users"] = table
			want := "GetUser("
			if name == "custom" {
				source.Tables = nil
				source.CustomQueries = []config.CustomQueryConfig{{
					Name: "FindUser", Type: "many", SQL: "SELECT * FROM users;", OutputDir: "sql/queries/users",
				}}
				want = "FindUser("
			}
			cfg.Schemas = append(cfg.Schemas, source)
			o := NewOrchestrator(logger.New(), cfg, path)
			before := projectTree(t, root)
			require.NoError(t, o.ValidateContext(t.Context()))
			_, err := o.Generate(t.Context(), GenerateOpts{DryRun: true})
			require.NoError(t, err)
			require.Equal(t, before, projectTree(t, root))
			_, err = o.Generate(t.Context(), GenerateOpts{})
			require.NoError(t, err)
			require.Contains(t, projectTree(t, root)["internal/store/repos/users/querier.go"], want)
		})
	}
}

func TestRenderSamePlanTwice(t *testing.T) {
	root, o, s := cleanProject(t)
	s.Defaults.QueriesDirPrefix = "other"
	before := projectTree(t, root)
	opts := GenerateOpts{}
	plan, err := o.prepare(t.Context(), opts)
	require.NoError(t, err)
	snapshot, err := o.prepare(t.Context(), opts)
	require.NoError(t, err)
	first, err := o.render(t.Context(), plan)
	require.NoError(t, err)
	second, err := o.render(t.Context(), plan)
	require.NoError(t, err)
	require.Equal(t, first, second)
	require.True(t, slices.ContainsFunc(first, func(r GenerationResult) bool { return r.Action == ActionDelete }))
	require.Equal(t, snapshot, plan)
	require.Equal(t, before, projectTree(t, root))
}

func planProject(t *testing.T, shared, reverse bool) *config.V2Config {
	t.Helper()
	cfg := newTestConfig(true)
	s := &cfg.Schemas[0]
	s.Defaults.Constants = &config.ConstantsDefaultsConfig{IncludeColumnNames: true}
	s.Sqlc.Defaults.QueryParameterLimit = new(2)
	s.Models = &config.ModelsConfig{OutputDir: "models", PackageName: "models", PackagePath: "example.org/demo/models", SqlPackage: "database/sql"}
	s.Sqlc.Overrides = &config.SqlcOverridesConfig{Rename: map[string]string{"email": "EmailAddress"}}
	if shared {
		s.Defaults.OutputDirPrefix = ""
		s.Defaults.OutputDir = "store"
	}
	keys := []string{"orders", "users"}
	methods := []string{"get", "find"}
	if reverse {
		slices.Reverse(keys)
		slices.Reverse(methods)
	}
	s.Tables = map[string]config.TableConfig{}
	for _, key := range keys {
		table := config.TableConfig{PrimaryColumn: "id", Crud: &config.TableCrudConfig{Methods: map[string]*config.MethodConfig{}}}
		for _, name := range methods {
			table.Crud.Methods[name] = &config.MethodConfig{}
		}
		if key == "orders" {
			table.QueriesDir = "sales"
			table.Sqlc = &config.TableSqlcConfig{QueryParameterLimit: new(2)}
			table.Constants = &config.TableConstantsConfig{IncludeColumnNames: new(false)}
			table.Crud.Methods["get"].Name = "LookupOrder"
		}
		s.Tables[key] = table
	}
	s.CustomQueries = []config.CustomQueryConfig{{Name: "OrderCount", Table: "orders", Type: "one", SQL: "SELECT count(*) FROM orders;"}}
	cfg.Schemas = append(cfg.Schemas, config.SchemaConfig{
		Name: "backup", Engine: "sqlite", SchemaDir: "sql/migrations",
		Models: &config.ModelsConfig{OutputDir: "archive", PackageName: "archive"},
	})
	return cfg
}

func planRoot(t *testing.T) (string, string) {
	t.Helper()
	root, path := setupTestProject(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, "sql", "migrations", "002.sql"), []byte("CREATE TABLE orders (id INTEGER PRIMARY KEY);"), 0o600))
	return root, path
}

func TestGenerationPlan(t *testing.T) {
	for _, tc := range []struct {
		name                string
		shared              bool
		targets, steps      []string
		packages, constants int
	}{
		{"shared", true, nil, []string{"crud", "custom", "models", "models", "constants", "sqlc"}, 3, 1},
		{"per table", false, nil, []string{"crud", "custom", "models", "models", "constants", "sqlc"}, 4, 2},
		{"model only", true, []string{"models"}, []string{"models", "models"}, 2, 0},
		{"partial", true, []string{"constants", "crud"}, []string{"crud", "custom", "constants"}, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, path := planRoot(t)
			before := projectTree(t, root)
			prepare := func(reverse bool) *generationPlan {
				o := NewOrchestrator(logger.New(), planProject(t, tc.shared, reverse), path)
				plan, err := o.prepare(t.Context(), GenerateOpts{Targets: tc.targets})
				require.NoError(t, err)
				return plan
			}
			plan := prepare(false)
			require.Equal(t, plan, prepare(true))
			require.Len(t, plan.inputs, 2)
			require.Len(t, plan.packages, tc.packages)
			require.Len(t, plan.constants, tc.constants)
			stages := make([]string, 0, len(plan.steps))
			for _, step := range plan.steps {
				stages = append(stages, step.stage)
			}
			require.Equal(t, tc.steps, stages)
			in := plan.inputs[0]
			require.Len(t, in.files, 2)
			require.Equal(t, "orders", in.tables[0].Key)
			require.Equal(t, "sales", in.tables[0].QueriesDir)
			require.False(t, in.tables[0].IncludeColumnNames)
			require.True(t, in.tables[1].IncludeColumnNames)
			require.Equal(t, 2, *in.tables[1].QueryParameterLimit)
			if slices.Contains(tc.steps, "crud") {
				require.Equal(t, "LookupOrder", in.queries[0].methods[1].Data.MethodName)
				require.Equal(t, "WHERE id=?", in.queries[0].methods[1].Data.WhereClause)
				require.Contains(t, plan.owners[in.queries[0].dest], "orders")
				require.Equal(t, filepath.Join(root, "sales", "custom_ordercount_gen.sql"), in.queries[2].path)
			}
			if in.sqlc != nil {
				require.Len(t, in.sqlc.Outputs(root), tc.constants)
			}
			require.Equal(t, before, projectTree(t, root))
			require.NoDirExists(t, filepath.Join(root, ".pgxgen"))
		})
	}
}

func TestSharedPackageInvocationCount(t *testing.T) {
	root, path := planRoot(t)
	o := NewOrchestrator(logger.New(), planProject(t, true, false), path)
	projectCalls := 0
	render := o.renderSQLC
	o.renderSQLC = func(ctx context.Context, cfg *sqlcgen.PreparedConfig, overlay sqlcgen.QueryOverlay) ([]sqlcgen.File, error) {
		projectCalls++
		require.Len(t, cfg.Outputs(root), 1)
		require.Len(t, overlay, 3)
		return render(ctx, cfg, overlay)
	}
	before := projectTree(t, root)
	require.NoError(t, o.ValidateContext(t.Context()))
	preview, err := o.Generate(t.Context(), GenerateOpts{DryRun: true})
	require.NoError(t, err)
	require.Zero(t, projectCalls, "preview must use the read-only worker")
	require.True(t, slices.ContainsFunc(preview, func(r GenerationResult) bool {
		return r.Path == filepath.Join(root, "store", "querier.go") && strings.Contains(string(r.Content), "GetUser(")
	}))
	require.Equal(t, before, projectTree(t, root))
	_, err = o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	require.Equal(t, 1, projectCalls)
	files := projectTree(t, root)
	for _, marker := range []string{"LookupOrder(", "GetUser(", "OrderCount(", "example.org/demo/models"} {
		require.Contains(t, files["store/querier.go"], marker)
	}
	require.Contains(t, files["models/models.go"], "EmailAddress")
}

func TestPlanConditionalTemplate(t *testing.T) {
	for _, tc := range []struct {
		name, existing, wantErr string
		clean                   bool
	}{
		{"handwritten", "read.sql", "", false},
		{"existing output", "users_gen.sql", "", false},
		{"no queries", "", "no SQL queries", false},
		{"managed", "read.sql", "rendered no SQL", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, path := setupTestProject(t)
			cfg := newTestConfig(true)
			s := &cfg.Schemas[0]
			delete(s.Tables["users"].Crud.Methods, "delete")
			s.Defaults = &config.DefaultsConfig{QueriesDir: "q", OutputDir: "store", Crud: &config.CrudDefaultsConfig{AutoClean: tc.clean}}
			cfg.Templates = &config.TemplatesConfig{CrudDir: "templates"}
			dir := filepath.Join(root, "templates", "sqlite")
			require.NoError(t, os.MkdirAll(dir, 0o700))
			const tmpl = "{{if .SoftDeleteColumn}}SELECT * FROM users;{{end}}"
			require.NoError(t, os.WriteFile(filepath.Join(dir, "get.sql.tmpl"), []byte(tmpl), 0o600))
			const query = "-- name: ListUsers :many\nSELECT * FROM users;\n"
			if tc.existing != "" {
				require.NoError(t, os.Mkdir(filepath.Join(root, "q"), 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(root, "q", tc.existing), []byte(query), 0o600))
			}
			before := projectTree(t, root)
			o := NewOrchestrator(logger.New(), cfg, path)
			_, err := o.Generate(t.Context(), GenerateOpts{})
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				require.Equal(t, before, projectTree(t, root))
				return
			}
			require.NoError(t, err)
			after := projectTree(t, root)
			require.Contains(t, after["store/querier.go"], "ListUsers(")
			require.Equal(t, query, after["q/"+tc.existing])
			if tc.existing == "read.sql" {
				require.NotContains(t, after, "q/users_gen.sql")
				require.NotContains(t, after, "store/users_gen.sql.go")
			}
			_, err = o.Generate(t.Context(), GenerateOpts{})
			require.NoError(t, err)
			require.Equal(t, after, projectTree(t, root))
		})
	}
}

func TestPlanQueryPatternDiagnostic(t *testing.T) {
	root, path := setupTestProject(t)
	cfg := newTestConfig(true)
	cfg.Schemas[0].Tables["users"] = config.TableConfig{QueriesDir: "[", OutputDir: "store"}
	o := NewOrchestrator(logger.New(), cfg, path)
	before := projectTree(t, root)
	err := o.ValidateContext(t.Context())
	for _, part := range []string{`schema "main"`, `table "users"`, `queries_dir`, `"["`, filepath.ErrBadPattern.Error()} {
		require.ErrorContains(t, err, part)
	}
	require.Equal(t, before, projectTree(t, root))
}

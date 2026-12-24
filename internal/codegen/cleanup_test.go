package codegen

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

const (
	usersSQL = "sql/queries/users/users_gen.sql"
	usersGo  = "internal/store/repos/users/users_gen.sql.go"
)

func cleanProject(t *testing.T) (string, *Orchestrator, *config.SchemaConfig) {
	t.Helper()
	root, path := setupTestProject(t)
	cfg := newTestConfig(true)
	s := &cfg.Schemas[0]
	s.Defaults.Crud.AutoClean = true
	delete(s.Tables["users"].Crud.Methods, "get")
	o := NewOrchestrator(logger.New(), cfg, path)
	_, err := o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	tree := projectTree(t, root)
	require.Contains(t, tree[usersGo], "DeleteUser(")
	return root, o, s
}

func TestAutoClean(t *testing.T) {
	for _, tc := range []string{"last method", "table", "move", "handwritten"} {
		t.Run(tc, func(t *testing.T) {
			root, o, s := cleanProject(t)
			switch tc {
			case "last method":
				delete(s.Tables["users"].Crud.Methods, "delete")
			case "table":
				delete(s.Tables, "users")
			case "move":
				s.Defaults.QueriesDirPrefix = "newsql"
				s.Defaults.OutputDirPrefix = "newgo"
			case "handwritten":
				delete(s.Tables["users"].Crud.Methods, "delete")
				require.NoError(t, os.WriteFile(filepath.Join(root, "sql", "queries", "users", "find.sql"), []byte("-- name: FindUser :many\nSELECT * FROM users;\n"), 0o644))
			}
			before := projectTree(t, root)
			preview, err := o.Generate(t.Context(), GenerateOpts{DryRun: true})
			require.NoError(t, err)
			require.Equal(t, before, projectTree(t, root))
			_, err = o.Generate(t.Context(), GenerateOpts{})
			require.NoError(t, err)
			after := projectTree(t, root)
			require.NotContains(t, after, usersSQL)
			require.NotContains(t, after, usersGo)
			var removed []string
			for _, r := range preview {
				if r.Action == ActionDelete {
					removed = append(removed, r.Path)
				}
			}
			require.Contains(t, removed, filepath.Join(root, usersGo))
			require.Contains(t, removed, filepath.Join(root, usersSQL))
			switch tc {
			case "move":
				require.Contains(t, after["newsql/users/users_gen.sql"], "DeleteUser")
				require.Contains(t, after["newgo/users/users_gen.sql.go"], "DeleteUser(")
			case "handwritten":
				require.Contains(t, after["internal/store/repos/users/querier.go"], "FindUser(")
				require.NotContains(t, after["internal/store/repos/users/querier.go"], "DeleteUser(")
				require.Contains(t, after, "sql/queries/users/find.sql")
			default:
				require.NotContains(t, after, "internal/store/repos/users/db.go")
			}
			_, err = o.Generate(t.Context(), GenerateOpts{})
			require.NoError(t, err)
			require.Equal(t, after, projectTree(t, root))
		})
	}
}

func TestAutoCleanFirstRun(t *testing.T) {
	root, path := setupTestProject(t)
	cfg := newTestConfig(true)
	o := NewOrchestrator(logger.New(), cfg, path)
	s := &cfg.Schemas[0]
	original, err := o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	require.NoDirExists(t, filepath.Join(root, ".pgxgen"))
	legacy := "sql/queries/users/legacy_gen.sql"
	require.NoError(t, os.WriteFile(filepath.Join(root, legacy), []byte("-- handwritten\n"), 0o644))
	before := projectTree(t, root)
	s.Defaults.Crud.AutoClean = true
	// An identical legacy output might still belong to a different project.
	// Check both SQL and sqlc-only collisions before moving known files aside.
	saved := t.TempDir()
	for _, goOnly := range []bool{false, true} {
		for _, dry := range []bool{true, false} {
			_, err = o.Generate(t.Context(), GenerateOpts{DryRun: dry})
			require.ErrorContains(t, err, "untracked file")
			require.Equal(t, before, projectTree(t, root))
		}
		for _, result := range original {
			if (filepath.Ext(result.Path) == ".go") == goOnly {
				require.NoError(t, os.Rename(result.Path, filepath.Join(saved, filepath.Base(result.Path))))
			}
		}
		before = projectTree(t, root)
	}
	_, err = o.Generate(t.Context(), GenerateOpts{DryRun: true})
	require.NoError(t, err)
	require.Equal(t, before, projectTree(t, root))
	_, err = o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	live := projectTree(t, root)
	require.Contains(t, live[usersSQL], queryFooter)
	require.Contains(t, live, legacy)
	s.Defaults.Crud.AutoClean = false
	delete(s.Tables, "users")
	_, err = o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	require.Equal(t, live, projectTree(t, root))
	s.Defaults.Crud.AutoClean = true
	_, err = o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	require.Contains(t, projectTree(t, root), legacy)
}

func TestAutoCleanPreservesProject(t *testing.T) {
	for _, tc := range []string{"edited SQL", "edited Go", "unknown file", "symlink", "directory symlink", "manifest symlink", "bad manifest", "other config", "other schema", "sqlc failure", "missing source", "outside root"} {
		t.Run(tc, func(t *testing.T) {
			root, o, s := cleanProject(t)
			sql, goFile := filepath.Join(root, usersSQL), filepath.Join(root, usersGo)
			manifestPath := filepath.Join(root, ".pgxgen", manifestName(o.configName))
			delete(s.Tables["users"].Crud.Methods, "delete")
			switch tc {
			case "edited SQL":
				require.NoError(t, os.WriteFile(sql, []byte("-- manual\n"), 0o644))
			case "edited Go":
				require.NoError(t, os.WriteFile(goFile, []byte("package users\n"), 0o644))
			case "unknown file":
				s.Tables["users"].Crud.Methods["get"] = &config.MethodConfig{}
				s.Defaults.QueriesDirPrefix = "newsql"
				conflict := filepath.Join(root, "newsql", "users", "users_gen.sql")
				require.NoError(t, os.MkdirAll(filepath.Dir(conflict), 0o755))
				require.NoError(t, os.WriteFile(conflict, []byte("-- handwritten"), 0o644))
			case "symlink", "directory symlink", "manifest symlink":
				path := sql
				if tc == "directory symlink" {
					path = filepath.Dir(goFile)
				}
				if tc == "manifest symlink" {
					path = manifestPath
				}
				require.NoError(t, os.Rename(path, path+".saved"))
				require.NoError(t, os.Symlink(path+".saved", path))
			case "bad manifest":
				require.NoError(t, os.WriteFile(manifestPath, []byte("{}"), 0o644))
			case "other config":
				s.Tables["users"].Crud.Methods["delete"] = &config.MethodConfig{}
				o = NewOrchestrator(logger.New(), o.cfg, filepath.Join(root, "second.yaml"))
			case "other schema":
				s.Name = "second"
				s.Tables["users"].Crud.Methods["delete"] = &config.MethodConfig{}
			case "sqlc failure":
				require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(sql), "bad.sql"), []byte("-- name: Bad :many\nSELECT * FROM absent;\n"), 0o644))
			case "missing source":
				s.Defaults.QueriesDirPrefix = "never-seen"
			case "outside root":
				s.Tables["users"].Crud.Methods["get"] = &config.MethodConfig{}
				s.Defaults.QueriesDirPrefix = t.TempDir()
			}
			before := projectTree(t, root)
			_, err := o.Generate(t.Context(), GenerateOpts{})
			require.Error(t, err)
			require.Equal(t, before, projectTree(t, root))
		})
	}
}

func TestAutoCleanRejectsForgedHistory(t *testing.T) {
	for _, tc := range []string{"source.go", "db.go", "other_gen.sql", ".git/internal_gen.sql", "pgxgen.yaml", "sql/migrations/extra_gen.sql", "../outside_gen.sql"} {
		t.Run(strings.ReplaceAll(tc, "..", "traversal"), func(t *testing.T) {
			root, o, s := cleanProject(t)
			delete(s.Tables, "users")
			path := filepath.Join(root, ".pgxgen", manifestName(o.configName))
			m, err := decodeManifest(PrepareResult(path, nil))
			require.NoError(t, err)
			data := []byte("-- name: Handwritten :one\nSELECT 1;\n")
			stage := "crud"
			switch tc {
			case "source.go":
				stage = "models"
				data = []byte("package app\n")
			case "db.go":
				stage = "sqlc"
				data = []byte("package store\n")
			case "sql/migrations/extra_gen.sql":
				data = []byte("CREATE TABLE notes (id INTEGER);\n" + queryFooter)
			}
			if filepath.IsLocal(tc) {
				require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, tc)), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(root, tc), data, 0o644))
			}
			m.Outputs[tc] = artifact{Stage: stage, Schemas: []string{"main"}, SHA256: digest(data)}
			raw, err := m.encode()
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(path, raw, 0o644))
			before := projectTree(t, root)
			_, err = o.Generate(t.Context(), GenerateOpts{})
			require.Error(t, err)
			require.Equal(t, before, projectTree(t, root))
		})
	}
}

func TestAutoCleanPartialAndRollback(t *testing.T) {
	root, o, s := cleanProject(t)
	delete(s.Tables["users"].Crud.Methods, "delete")
	before := projectTree(t, root)
	_, err := o.Generate(t.Context(), GenerateOpts{Targets: []string{"models"}})
	require.NoError(t, err)
	require.Equal(t, before, projectTree(t, root))

	opts := GenerateOpts{}
	plan, err := o.prepare(t.Context(), opts)
	require.NoError(t, err)
	results, err := o.render(t.Context(), plan, opts)
	require.NoError(t, err)
	results, err = plan.cleanup.finish(results, false)
	require.NoError(t, err)
	err = applyResults(t.Context(), results, func(src, dst string) error {
		if filepath.Base(dst) == manifestName(o.configName) {
			return os.ErrPermission
		}
		return os.Rename(src, dst)
	})
	require.ErrorIs(t, err, os.ErrPermission)
	require.Equal(t, before, projectTree(t, root))

	_, err = o.Generate(t.Context(), GenerateOpts{Targets: []string{"crud"}})
	require.NoError(t, err)
	partial := projectTree(t, root)
	require.NotContains(t, partial, usersSQL)
	require.Equal(t, before[usersGo], partial[usersGo])
	require.NoError(t, o.Validate())
	_, err = o.Generate(t.Context(), opts)
	require.NoError(t, err)
	require.NotContains(t, projectTree(t, root), usersGo)
	// Tombstones do not own a new handwritten file at the old path.
	manual := "-- name: Lookup :many\nSELECT * FROM users;\n"
	require.NoError(t, os.WriteFile(filepath.Join(root, usersSQL), []byte(manual), 0o644))
	_, err = o.Generate(t.Context(), opts)
	require.NoError(t, err)
	tree := projectTree(t, root)
	require.Equal(t, manual, tree[usersSQL])
	require.Contains(t, tree[usersGo], "Lookup(")
}

func TestAutoCleanSharedPackage(t *testing.T) {
	root, path := setupTestProject(t)
	cfg := newTestConfig(true)
	s := &cfg.Schemas[0]
	s.Defaults.Crud.AutoClean = true
	s.Defaults.QueriesDirPrefix = ""
	s.Defaults.OutputDirPrefix = ""
	s.Defaults.QueriesDir = "queries"
	s.Defaults.OutputDir = "store"
	s.Defaults.Constants = &config.ConstantsDefaultsConfig{IncludeColumnNames: true}
	s.CustomQueries = []config.CustomQueryConfig{{Name: "ListUsers", Type: "many", SQL: "SELECT * FROM users;", Table: "users"}}
	s.Models = &config.ModelsConfig{OutputDir: "types", OutputFileName: "shared.go", PackageName: "types", PackagePath: "example.org/app/types", SqlPackage: "database/sql"}
	o := NewOrchestrator(logger.New(), cfg, path)
	_, err := o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	before := projectTree(t, root)
	_, err = o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	require.Equal(t, before, projectTree(t, root))
	s.CustomQueries = nil
	s.Defaults.Constants = nil
	s.Models = nil
	s.Sqlc.Defaults.EmitInterface = false
	_, err = o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	after := projectTree(t, root)
	for _, stale := range []string{"queries/custom_listusers_gen.sql", "store/custom_listusers_gen.sql.go", "types/shared.go", "store/constants_gen.go", "store/querier.go"} {
		require.Contains(t, before, stale)
		require.NotContains(t, after, stale)
	}
	require.Contains(t, after, "store/models.go")
	require.Contains(t, after, "store/users_gen.sql.go")
}

func TestAutoCleanPostgresHelpers(t *testing.T) {
	root, path := setupTestProject(t)
	cfg := newTestConfig(true)
	s := &cfg.Schemas[0]
	s.Engine = "postgresql"
	s.Defaults.Crud.AutoClean = true
	s.Sqlc.Defaults.SqlPackage = "pgx/v5"
	s.Tables["users"].Crud.Methods["batch_create"] = &config.MethodConfig{}
	require.NoError(t, os.WriteFile(filepath.Join(root, "sql", "migrations", "001_init.sql"), []byte("CREATE TABLE users (id INT PRIMARY KEY, email TEXT NOT NULL);"), 0o644))
	manual := filepath.Join(root, "sql", "queries", "users", "manual.sql")
	require.NoError(t, os.MkdirAll(filepath.Dir(manual), 0o755))
	require.NoError(t, os.WriteFile(manual, []byte("-- name: AddMany :batchexec\nINSERT INTO users (id,email) VALUES ($1,$2);\n"), 0o644))
	o := NewOrchestrator(logger.New(), cfg, path)
	_, err := o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	before := projectTree(t, root)
	delete(s.Tables["users"].Crud.Methods, "batch_create")
	require.NoError(t, os.Remove(manual))
	preview, err := o.Generate(t.Context(), GenerateOpts{DryRun: true})
	require.NoError(t, err)
	_, err = o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	after := projectTree(t, root)
	for _, stale := range []string{"internal/store/repos/users/batch.go", "internal/store/repos/users/copyfrom.go", "internal/store/repos/users/manual.sql.go"} {
		require.Contains(t, before, stale)
		require.NotContains(t, after, stale)
		require.True(t, slices.ContainsFunc(preview, func(r GenerationResult) bool { return r.Action == ActionDelete && r.Path == filepath.Join(root, stale) }))
	}
}

func TestAutoCleanSharedOwners(t *testing.T) {
	root, path := setupTestProject(t)
	cfg := newTestConfig(false)
	second := newTestConfig(false).Schemas[0]
	second.Name = "second"
	second.SchemaDir = "posts.sql"
	require.NoError(t, os.WriteFile(filepath.Join(root, second.SchemaDir), []byte("CREATE TABLE posts (id INTEGER PRIMARY KEY);"), 0o644))
	second.Tables = map[string]config.TableConfig{"posts": {}}
	cfg.Schemas = append(cfg.Schemas, second)
	for i := range cfg.Schemas {
		defaults := cfg.Schemas[i].Defaults
		defaults.OutputDirPrefix = ""
		defaults.OutputDir = "names"
		defaults.Crud.AutoClean = true
		defaults.Constants = &config.ConstantsDefaultsConfig{IncludeColumnNames: true}
	}
	o := NewOrchestrator(logger.New(), cfg, path)
	opts := GenerateOpts{Targets: []string{"constants"}}
	_, err := o.Generate(t.Context(), opts)
	require.NoError(t, err)
	before := projectTree(t, root)
	require.Contains(t, before["names/constants_gen.go"], "TableUsers")
	require.Contains(t, before["names/constants_gen.go"], "TablePosts")
	second.Defaults.Crud.AutoClean = false
	cfg.Schemas[0].Defaults.Constants = nil
	second.Defaults.Constants = nil
	_, err = o.Generate(t.Context(), opts)
	require.NoError(t, err)
	require.Equal(t, before, projectTree(t, root))
	second.Defaults.Crud.AutoClean = true
	_, err = o.Generate(t.Context(), opts)
	require.NoError(t, err)
	require.NotContains(t, projectTree(t, root), "names/constants_gen.go")
}

func TestAutoCleanAliasToUnselectedProducer(t *testing.T) {
	root, o, s := cleanProject(t)
	alias := filepath.Join(root, "alias")
	require.NoError(t, os.Symlink(filepath.Join(root, "sql", "queries"), alias))
	delete(s.Tables, "users")
	second := newTestConfig(false).Schemas[0]
	second.Name = "other"
	second.Defaults.QueriesDirPrefix = "alias"
	delete(second.Tables["users"].Crud.Methods, "get")
	o.cfg.Schemas = append(o.cfg.Schemas, second)
	before := projectTree(t, root)
	_, err := o.Generate(t.Context(), GenerateOpts{})
	require.ErrorContains(t, err, "aliases")
	require.Equal(t, before, projectTree(t, root))
}

func TestAutoCleanCompetingConfigs(t *testing.T) {
	for _, tc := range []string{"nested", "parent", "case alias", "hard link", "nested models"} {
		t.Run(tc, func(t *testing.T) {
			root, path := setupTestProject(t)
			inner := filepath.Join(root, "inner")
			require.NoError(t, os.Mkdir(inner, 0o755))
			a, b := newTestConfig(false), newTestConfig(false)
			x, y := &a.Schemas[0], &b.Schemas[0]
			x.Defaults.Crud.AutoClean = true
			y.Defaults.Crud.AutoClean = true
			first, second := path, filepath.Join(inner, "pgxgen.yaml")
			x.Defaults.QueriesDirPrefix = "inner/q"
			y.Defaults.QueriesDirPrefix = "q"
			y.SchemaDir = "../sql/migrations"
			switch tc {
			case "parent":
				first, second = second, first
				a, b = b, a
			case "case alias", "hard link":
				second = filepath.Join(root, "second.yaml")
				y.SchemaDir = x.SchemaDir
				y.Defaults.QueriesDirPrefix = "INNER/q"
			case "nested models":
				x.Tables = nil
				y.Tables = nil
				x.Models = &config.ModelsConfig{PackageName: "model", OutputDir: "inner/model"}
				y.Models = &config.ModelsConfig{PackageName: "model", OutputDir: "model"}
			}
			_, err := NewOrchestrator(logger.New(), a, first).Generate(t.Context(), GenerateOpts{})
			require.NoError(t, err)
			switch tc {
			case "case alias":
				if _, err := os.Stat(filepath.Join(root, "INNER")); os.IsNotExist(err) {
					t.Skip("case-sensitive volume")
				}
			case "hard link":
				y.Defaults.QueriesDirPrefix = "another"
				require.NoError(t, os.MkdirAll(filepath.Join(root, "another", "users"), 0o755))
				require.NoError(t, os.Link(filepath.Join(root, "inner", "q", "users", "users_gen.sql"), filepath.Join(root, "another", "users", "users_gen.sql")))
			}
			before := projectTree(t, root)
			for _, dry := range []bool{true, false} {
				_, err = NewOrchestrator(logger.New(), b, second).Generate(t.Context(), GenerateOpts{DryRun: dry})
				require.Error(t, err)
				require.Equal(t, before, projectTree(t, root))
			}
		})
	}
}

func TestAutoCleanUnselectedAlias(t *testing.T) {
	for _, tc := range []string{"symlink", "hard link", "disabled owner"} {
		t.Run(tc, func(t *testing.T) {
			root, o, s := cleanProject(t)
			alias := filepath.Join(root, "alias")
			dir := filepath.Join(root, "internal", "store", "repos", "users")
			if tc == "hard link" {
				require.NoError(t, os.Mkdir(alias, 0o755))
				require.NoError(t, os.Link(filepath.Join(dir, "db.go"), filepath.Join(alias, "db.go")))
			} else {
				require.NoError(t, os.Symlink(dir, alias))
			}
			second := newTestConfig(false).Schemas[0]
			second.Name = "other"
			second.Models = &config.ModelsConfig{PackageName: "users", OutputDir: "alias", OutputFileName: "db.go"}
			if tc == "disabled owner" {
				s.Defaults.Crud.AutoClean = false
			}
			o.cfg.Schemas = append(o.cfg.Schemas, second)
			before := projectTree(t, root)
			for _, dry := range []bool{true, false} {
				_, err := o.Generate(t.Context(), GenerateOpts{DryRun: dry, Targets: []string{"models"}})
				require.Error(t, err)
				require.Equal(t, before, projectTree(t, root))
			}
		})
	}
}

func TestAutoCleanLinkedSQL(t *testing.T) {
	for _, tc := range []string{"symlink", "hard link"} {
		t.Run(tc, func(t *testing.T) {
			root, o, s := cleanProject(t)
			link := os.Link
			if tc == "symlink" {
				link = os.Symlink
			}
			require.NoError(t, link(filepath.Join(root, usersSQL), filepath.Join(root, "sql", "queries", "users", "manual.sql")))
			delete(s.Tables["users"].Crud.Methods, "delete")
			before := projectTree(t, root)
			for _, opts := range []GenerateOpts{{DryRun: true}, {}, {DryRun: true, Targets: []string{"crud"}}, {Targets: []string{"crud"}}} {
				_, err := o.Generate(t.Context(), opts)
				require.ErrorContains(t, err, "manual.sql")
				require.Equal(t, before, projectTree(t, root))
			}
		})
	}
}

func TestAutoCleanReusePath(t *testing.T) {
	root, o, s := cleanProject(t)
	delete(s.Tables, "users")
	_, err := o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	cfg := newTestConfig(false)
	cfg.Schemas[0].Defaults.Crud.AutoClean = true
	_, err = NewOrchestrator(logger.New(), cfg, filepath.Join(root, "other.yaml")).Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	before := projectTree(t, root)
	_, err = o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	require.Equal(t, before, projectTree(t, root))
}

func TestAutoCleanMissingNestedClaim(t *testing.T) {
	for _, tc := range []string{"parent owns", "child owns", "overlap", "hardlink", "released", "linked manifest", "linked directory"} {
		t.Run(tc, func(t *testing.T) {
			root, path := setupTestProject(t)
			inner := filepath.Join(root, "inner")
			require.NoError(t, os.Mkdir(inner, 0o755))
			a, b := newTestConfig(false), newTestConfig(false)
			x, y := &a.Schemas[0], &b.Schemas[0]
			x.Defaults.Crud.AutoClean = true
			y.Defaults.Crud.AutoClean = true
			x.Defaults.QueriesDirPrefix = "inner/q"
			y.Defaults.QueriesDirPrefix = "q"
			y.SchemaDir = "../sql/migrations"
			first := NewOrchestrator(logger.New(), a, path)
			second := NewOrchestrator(logger.New(), b, filepath.Join(inner, "pgxgen.yaml"))
			if tc == "child owns" {
				first, second = second, first
			}
			_, err := first.Generate(t.Context(), GenerateOpts{})
			require.NoError(t, err)
			out := filepath.Join(inner, "q", "users", "users_gen.sql")
			saved := t.TempDir()
			require.NoError(t, os.Rename(out, filepath.Join(saved, "users_gen.sql")))
			want := "already owned"
			switch tc {
			case "released":
				delete(x.Tables, "users")
				_, err = first.Generate(t.Context(), GenerateOpts{})
				require.NoError(t, err)
				_, err = second.Generate(t.Context(), GenerateOpts{})
				require.NoError(t, err)
				before := projectTree(t, root)
				_, err = first.Generate(t.Context(), GenerateOpts{})
				require.NoError(t, err)
				require.Equal(t, before, projectTree(t, root))
				return
			case "linked manifest", "linked directory":
				original := filepath.Join(root, ".pgxgen")
				want = "without symlinks"
				if tc == "linked manifest" {
					original = filepath.Join(original, manifestName("pgxgen.yaml"))
					want = "regular manifest"
				}
				require.NoError(t, os.Rename(original, original+".saved"))
				require.NoError(t, os.Symlink(original+".saved", original))
			case "overlap", "hardlink":
				// Restore the first history after a second checkout already generated.
				old := filepath.Join(root, ".pgxgen", manifestName("pgxgen.yaml"))
				backup := filepath.Join(saved, "manifest")
				require.NoError(t, os.Rename(old, backup))
				if tc == "hardlink" {
					y.Defaults.QueriesDirPrefix = "alternate"
				}
				_, err = second.Generate(t.Context(), GenerateOpts{})
				require.NoError(t, err)
				if tc == "hardlink" {
					require.NoError(t, os.Link(filepath.Join(inner, "alternate", "users", "users_gen.sql"), out))
				}
				require.NoError(t, os.Rename(backup, old))
				delete(x.Tables, "users")
				second = first
			}
			before := projectTree(t, root)
			for _, dry := range []bool{true, false} {
				_, err = second.Generate(t.Context(), GenerateOpts{DryRun: dry})
				require.ErrorContains(t, err, want)
				require.Equal(t, before, projectTree(t, root))
			}
		})
	}
}

func TestAutoCleanIgnoreUnrelatedFiles(t *testing.T) {
	root, path := setupTestProject(t)
	cfg := newTestConfig(false)
	cfg.Schemas[0].Defaults.Crud.AutoClean = true
	for _, p := range []string{"outputs-legacy.json", "outputs-12345678901234567890123z.json"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, ".pgxgen"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, ".pgxgen", p), []byte("custom file"), 0o644))
	}
	other := filepath.Join(root, "unrelated", ".pgxgen")
	require.NoError(t, os.MkdirAll(other, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(other, manifestName("pgxgen.yaml")), []byte("broken"), 0o644))
	_, err := NewOrchestrator(logger.New(), cfg, path).Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
}

func TestAutoCleanMovedQueryAliases(t *testing.T) {
	for _, tc := range []string{"prefix", "file", "glob", "symlink", "custom", "missing", "outside"} {
		t.Run(tc, func(t *testing.T) {
			root, o, s := cleanProject(t)
			delete(s.Tables["users"].Crud.Methods, "delete")
			s.Defaults.QueriesDirPrefix = "incoming"
			dir := filepath.Join(root, "incoming", "users")
			if tc == "outside" {
				dir = filepath.Join(root, "elsewhere")
			}
			require.NoError(t, os.MkdirAll(dir, 0o755))
			link := os.Link
			switch tc {
			case "file", "glob":
				tbl := s.Tables["users"]
				tbl.QueriesDir = "incoming/users/manual.sql"
				if tc == "glob" {
					tbl.QueriesDir = "incoming/*/*.sql"
				}
				s.Tables["users"] = tbl
			case "symlink":
				link = os.Symlink
			case "custom":
				s.Defaults.QueriesDirPrefix = "elsewhere"
				s.CustomQueries = []config.CustomQueryConfig{{Name: "ListUsers", Type: "many", OutputDir: "incoming/users", SQL: "SELECT * FROM users;"}}
			case "missing":
				s.Defaults.QueriesDirPrefix = "not-yet-created"
			}
			require.NoError(t, link(filepath.Join(root, usersSQL), filepath.Join(dir, "manual.sql")))
			before := projectTree(t, root)
			for _, dry := range []bool{true, false} {
				_, err := o.Generate(t.Context(), GenerateOpts{DryRun: dry, Targets: []string{"crud"}})
				if tc == "missing" || tc == "outside" {
					require.NoError(t, err)
					if !dry {
						require.NoFileExists(t, filepath.Join(root, usersSQL))
					}
					continue
				}
				require.ErrorContains(t, err, "manual.sql")
				require.Equal(t, before, projectTree(t, root))
			}
		})
	}
}

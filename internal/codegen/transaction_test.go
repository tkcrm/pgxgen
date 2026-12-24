package codegen

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

// Include directories to detect a leaked staging directory even when empty.
func projectTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	root := os.DirFS(dir)
	require.NoError(t, fs.WalkDir(root, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			files[path], err = os.Readlink(filepath.Join(dir, path))
			return err
		}
		if entry.IsDir() {
			files[path+"/"] = ""
			return nil
		}
		b, err := fs.ReadFile(root, path)
		files[path] = string(b)
		return err
	}))
	return files
}

func TestGenerationFailurePreservesProject(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"sqlc", "run sqlc"},
		{"later sqlc", "run sqlc for schema later"},
		{"late conflict", "GetUser"},
		{"bad schema", "missing.sql"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, path := setupTestProject(t)
			cfg := newTestConfig(true)
			main := &cfg.Schemas[0]
			methods := main.Tables["users"].Crud.Methods
			delete(methods, "get")
			orch := NewOrchestrator(logger.New(), cfg, path)
			_, err := orch.Generate(t.Context(), GenerateOpts{})
			require.NoError(t, err)
			delete(methods, "delete")
			methods["get"] = &config.MethodConfig{}
			main.Defaults.Constants = &config.ConstantsDefaultsConfig{IncludeColumnNames: true}
			queries := filepath.Join(dir, "sql", "queries", "users")
			switch tc.name {
			case "sqlc":
				require.NoError(t, os.WriteFile(filepath.Join(queries, "manual.sql"), []byte("-- name: Bad :one\nSELECT missing FROM users;"), 0o600))
			case "later sqlc":
				require.NoError(t, os.WriteFile(filepath.Join(dir, "other.sql"), []byte("-- name: Bad :one\nSELECT missing FROM users;"), 0o600))
				cfg.Schemas = append(cfg.Schemas, config.SchemaConfig{
					Name: "later", Engine: "sqlite", SchemaDir: "sql/migrations", Sqlc: main.Sqlc,
					Tables: map[string]config.TableConfig{"users": {QueriesDir: "other.sql", OutputDir: "other"}},
				})
			case "late conflict":
				cfg.Schemas = append(cfg.Schemas, config.SchemaConfig{
					Name: "later", Engine: "sqlite", SchemaDir: "sql/migrations",
					CustomQueries: []config.CustomQueryConfig{{Name: "GetUser", Type: "one", OutputDir: queries, SQL: "SELECT 1;"}},
				})
			case "bad schema":
				cfg.Schemas = append(cfg.Schemas, config.SchemaConfig{Name: "later", Engine: "sqlite", SchemaDir: "missing.sql"})
			}
			before := projectTree(t, dir)
			_, err = orch.Generate(t.Context(), GenerateOpts{})
			require.ErrorContains(t, err, tc.want)
			require.Equal(t, before, projectTree(t, dir))
		})
	}
}

func TestGenerationPreservesSQLCFiles(t *testing.T) {
	dir, path := setupTestProject(t)
	cfg := newTestConfig(true)
	main := &cfg.Schemas[0]
	main.Defaults.QueriesDirPrefix = "query files"
	main.Defaults.OutputDirPrefix = "sub/store"
	main.Models = &config.ModelsConfig{OutputDir: "sub/domain", PackageName: "domain", SqlPackage: "database/sql"}
	main.Sqlc.KeepGeneratedConfig = true
	require.NoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sub", "go.mod"), []byte("module example.org/nested\n\ngo 1.27.0\n"), 0o644))
	orch := NewOrchestrator(logger.New(), cfg, path)
	_, err := orch.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	saved := projectTree(t, dir)
	require.Contains(t, saved["sub/store/users/users_gen.sql.go"], "example.org/nested/domain")
	for key, data := range saved {
		if filepath.Ext(key) == ".yaml" {
			require.Contains(t, data, "../query files/users")
			require.Contains(t, data, "../sub/store/users")
			require.NotContains(t, data, "stage-")
		}
	}
	goFile := filepath.Join(dir, "sub", "store", "users", "users_gen.sql.go")
	when := time.Unix(1000, 0)
	require.NoError(t, os.Chtimes(goFile, when, when))
	_, err = orch.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	info, err := os.Stat(goFile)
	require.NoError(t, err)
	require.Equal(t, when, info.ModTime())
	require.Equal(t, saved, projectTree(t, dir))
	cmd := exec.CommandContext(t.Context(), "go", "build", "./...")
	cmd.Dir = filepath.Join(dir, "sub")
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
}

func TestApplyRollback(t *testing.T) {
	for _, reason := range []string{"write failure", "cancel during", "cancel after last write", "concurrent edit", "concurrent create"} {
		t.Run(reason, func(t *testing.T) {
			root := t.TempDir()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			first := filepath.Join(root, "empty.txt")
			second := filepath.Join(root, "nested", "dir", "new.go")
			last := filepath.Join(root, "last.go")
			gone := filepath.Join(root, "gone.sql")
			for _, path := range []string{first, last, gone} {
				require.NoError(t, os.WriteFile(path, nil, 0o600))
			}
			require.NoError(t, os.WriteFile(gone, []byte("deleted on success"), 0o600))
			deletion := PrepareResult(gone, nil)
			deletion.Action = ActionDelete
			changes := []GenerationResult{
				PrepareResult(first, []byte("updated")),
				deletion,
				PrepareResult(second, []byte("new")),
				PrepareResult(last, []byte("changed")),
			}
			want := projectTree(t, root)
			n := 0
			err := applyResults(ctx, changes, func(src, dest string) error {
				n++
				if n == 3 && reason == "write failure" {
					return os.ErrPermission
				}
				if err := os.Rename(src, dest); err != nil {
					return err
				}
				switch {
				case n == 2 && reason == "cancel during", n == 3 && reason == "cancel after last write":
					cancel()
				case n == 2 && reason == "concurrent edit":
					require.NoError(t, os.WriteFile(last, []byte("mine"), 0o600))
					want["last.go"] = "mine"
				case n == 1 && reason == "concurrent create":
					require.NoError(t, os.WriteFile(second, []byte("mine"), 0o600))
					want["nested/"] = ""
					want["nested/dir/"] = ""
					want["nested/dir/new.go"] = "mine"
				}
				return nil
			})
			require.Error(t, err)
			require.Positive(t, n)
			if ctx.Err() != nil {
				require.ErrorIs(t, err, context.Canceled)
			}
			require.Equal(t, want, projectTree(t, root))
			info, err := os.Stat(first)
			require.NoError(t, err)
			require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		})
	}
}

func TestRollbackConflictRetainsBackup(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "users.sql")
	last := filepath.Join(root, "new.go")
	require.NoError(t, os.WriteFile(first, []byte("old"), 0o600))
	results := []GenerationResult{PrepareResult(first, []byte("new")), PrepareResult(last, []byte("x"))}
	err := applyResults(t.Context(), results, func(src, dest string) error {
		if filepath.Base(dest) == "users.sql" {
			return os.Rename(src, dest)
		}
		require.NoError(t, os.WriteFile(first, []byte("user edit"), 0o600))
		return errors.New("write failed")
	})
	require.ErrorContains(t, err, "write failed")
	require.ErrorContains(t, err, "rollback")
	require.ErrorContains(t, err, ".pgxgen-write-")
	files, err := filepath.Glob(filepath.Join(root, ".pgxgen-write-*", "before", "users.sql"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	data, err := os.ReadFile(files[0])
	require.NoError(t, err)
	require.Equal(t, "old", string(data))
	data, err = os.ReadFile(first)
	require.NoError(t, err)
	require.Equal(t, "user edit", string(data))
	require.NoFileExists(t, last)
}

func TestApplySymlink(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "original.sql")
	link := filepath.Join(root, "linked.sql")
	require.NoError(t, os.WriteFile(target, nil, 0o600))
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	r := PrepareResult(link, []byte("new"))
	require.NoError(t, WriteResults([]GenerationResult{r}, false))
	got, err := os.Readlink(link)
	require.NoError(t, err)
	require.Equal(t, target, got)
	data, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "new", string(data))

	r = PrepareResult(link, []byte("newer"))
	other := filepath.Join(root, "other.sql")
	require.NoError(t, os.WriteFile(other, data, 0o600))
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink(other, link))
	require.ErrorContains(t, WriteResults([]GenerationResult{r}, false), "changed")
	gotData, err := os.ReadFile(other)
	require.NoError(t, err)
	require.Equal(t, data, gotData)
}

func TestStagedQuerySources(t *testing.T) {
	dir, path := setupTestProject(t)
	cfg := newTestConfig(true)
	s := &cfg.Schemas[0]
	s.Tables["users"] = config.TableConfig{QueriesDir: "query files/*.sql", OutputDir: "store"}
	s.CustomQueries = []config.CustomQueryConfig{{Name: "FindOne", Type: "one", SQL: "SELECT id FROM users LIMIT 1;", OutputDir: "query files"}}
	orch := NewOrchestrator(logger.New(), cfg, path)
	_, err := orch.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	require.Contains(t, projectTree(t, dir)["store/querier.go"], "FindOne(")
	manual := filepath.Join(dir, "query files", "lookup[1].sql")
	require.NoError(t, os.WriteFile(manual, []byte("-- name: FindAll :many\nSELECT id FROM users;"), 0o600))
	s.CustomQueries[0].SQL = "SELECT email FROM users LIMIT 1;"
	_, err = orch.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	tree := projectTree(t, dir)
	require.Contains(t, tree["store/querier.go"], "FindAll(")
	require.Contains(t, tree["store/custom_findone_gen.sql.go"], "SELECT email")
	require.Contains(t, tree["store/lookup[1].sql.go"], "FindAll(")
	require.NoDirExists(t, filepath.Join(dir, ".pgxgen"))
}

func TestCreateThroughChangedDirectoryLink(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(root, "output")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	path := filepath.Join(link, "db.go")
	result := PrepareResult(path, []byte("new"))
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink(t.TempDir(), link))
	require.ErrorContains(t, WriteResults([]GenerationResult{result}, false), "changed")
	require.NoFileExists(t, path)
}

func TestStagedSnapshotOverlappingInputs(t *testing.T) {
	root, path := setupTestProject(t)
	cfg := newTestConfig(true)
	require.NoError(t, os.WriteFile(filepath.Join(root, "sql", "migrations", "002.sql"), []byte("CREATE TABLE visitors (id INTEGER PRIMARY KEY);"), 0o600))
	s := &cfg.Schemas[0]
	s.Sqlc.KeepGeneratedConfig = true
	s.Tables["visitors"] = config.TableConfig{QueriesDir: "sql/queries/users/*.sql", OutputDir: "internal/store/repos/users"}
	orch := NewOrchestrator(logger.New(), cfg, path)
	_, err := orch.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	first := projectTree(t, root)
	_, err = orch.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	second := projectTree(t, root)
	require.Len(t, second, len(first))
	require.Equal(t, first, second)
}

func TestReplacedOutputDirectory(t *testing.T) {
	for _, what := range []string{"parent", "scratch", "child"} {
		t.Run(what, func(t *testing.T) {
			root := t.TempDir()
			result := PrepareResult(filepath.Join(root, "nested", "new.go"), []byte("new"))
			var user string
			err := applyResults(t.Context(), []GenerationResult{result}, func(src, dest string) error {
				dir := filepath.Dir(dest)
				if what == "scratch" {
					dir = filepath.Dir(filepath.Dir(src))
				}
				if what == "child" {
					dir = filepath.Dir(src)
				}
				require.NoError(t, os.Rename(dir, dir+".moved"))
				user = dir
				if what != "parent" {
					require.NoError(t, os.Mkdir(dir, 0o700))
					user = filepath.Join(dir, "mine")
				}
				require.NoError(t, os.WriteFile(user, []byte("mine"), 0o600))
				return os.ErrPermission
			})
			require.ErrorIs(t, err, os.ErrPermission)
			data, err := os.ReadFile(user)
			require.NoError(t, err)
			require.Equal(t, "mine", string(data))
		})
	}
}

func TestRollbackVerifiesOwnership(t *testing.T) {
	for _, what := range []string{"parent link", "new inode", "new permissions", "delete parent", "backup"} {
		t.Run(what, func(t *testing.T) {
			root := t.TempDir()
			pkg := filepath.Join(root, "pkg")
			other := t.TempDir()
			require.NoError(t, os.Mkdir(pkg, 0o700))
			first := filepath.Join(pkg, "db.go")
			content := []byte("new")
			if what == "delete parent" || what == "backup" {
				require.NoError(t, os.WriteFile(first, []byte("original"), 0o600))
			}
			initial := PrepareResult(first, content)
			if what == "delete parent" {
				initial.Action = ActionDelete
			}
			results := []GenerationResult{initial, PrepareResult(filepath.Join(root, "last.go"), content)}
			err := applyResults(t.Context(), results, func(src, dest string) error {
				if filepath.Base(dest) == "db.go" {
					return os.Rename(src, dest)
				}
				switch what {
				case "parent link", "delete parent":
					require.NoError(t, os.Rename(pkg, pkg+".moved"))
					if err := os.Symlink(other, pkg); err != nil {
						t.Skipf("symlink unavailable: %v", err)
					}
					if what == "parent link" {
						require.NoError(t, os.WriteFile(first, content, 0o644))
					}
				case "new inode":
					require.NoError(t, os.Rename(first, first+".moved"))
					require.NoError(t, os.WriteFile(first, content, 0o644))
				case "new permissions":
					require.NoError(t, os.Chmod(first, 0o400))
				case "backup":
					paths, err := filepath.Glob(filepath.Join(pkg, ".pgxgen-write-*", "before", "db.go"))
					require.NoError(t, err)
					require.Len(t, paths, 1)
					require.NoError(t, os.WriteFile(paths[0], []byte("mine"), 0o600))
				}
				return os.ErrPermission
			})
			require.ErrorIs(t, err, os.ErrPermission)
			if what == "delete parent" {
				require.NoFileExists(t, first)
			} else {
				got, err := os.ReadFile(first)
				require.NoError(t, err)
				require.Equal(t, content, got)
			}
			require.ErrorContains(t, err, "rollback")
		})
	}
}

func TestStagedGlobWithDirectorySymlink(t *testing.T) {
	for _, tc := range []struct {
		output, pattern string
		manual          bool
	}{
		{"queries/alias", "queries/*/*.sql", true},
		{"actual", "queries/*/*.sql", true},
		{"actual", "queries/*/*.sql", false},
		{"actual", "queries/*", false},
		{"actual/sub", "queries/*/sub/*.sql", false},
	} {
		t.Run(tc.output+"_"+tc.pattern, func(t *testing.T) {
			root, path := setupTestProject(t)
			require.NoError(t, os.Mkdir(filepath.Join(root, "actual"), 0o700))
			require.NoError(t, os.Mkdir(filepath.Join(root, "queries"), 0o700))
			if err := os.Symlink("../actual", filepath.Join(root, "queries", "alias")); err != nil {
				t.Skipf("symlink unavailable: %v", err)
			}
			if tc.manual {
				require.NoError(t, os.WriteFile(filepath.Join(root, "actual", "read.sql"), []byte("-- name: Read :many\nSELECT id FROM users;"), 0o600))
			}
			cfg := newTestConfig(true)
			s := &cfg.Schemas[0]
			s.Tables["users"] = config.TableConfig{QueriesDir: tc.pattern, OutputDir: "store"}
			s.CustomQueries = []config.CustomQueryConfig{{Name: "Find", Type: "one", SQL: "SELECT id FROM users LIMIT 1;", OutputDir: tc.output}}
			orch := NewOrchestrator(logger.New(), cfg, path)
			require.NoError(t, orch.Validate())
			_, err := orch.Generate(t.Context(), GenerateOpts{})
			require.NoError(t, err)
			first := projectTree(t, root)
			require.Contains(t, first["store/querier.go"], "Find(")
			_, err = orch.Generate(t.Context(), GenerateOpts{})
			require.NoError(t, err)
			require.Equal(t, first, projectTree(t, root))
		})
	}
}

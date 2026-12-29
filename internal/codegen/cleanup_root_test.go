package codegen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func TestAutoCleanRoot(t *testing.T) {
	root, _ := setupTestProject(t)
	path := filepath.Join(root, "sql", "pgxgen.yaml")
	const body = `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: migrations
    sqlc: {defaults: {sql_package: database/sql}}
    defaults:
      queries_dir_prefix: queries
      output_dir_prefix: ../internal/store/repos
      crud: {auto_clean: true}
    tables:
      users: {primary_column: id, crud: {methods: {get: {}}}}
`
	load := func(data string) *Orchestrator {
		require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
		cfg, err := config.LoadV2Config(path)
		require.NoError(t, err)
		return NewOrchestrator(logger.New(), cfg, path)
	}
	_, err := load(body).Generate(t.Context(), GenerateOpts{DryRun: true})
	require.ErrorContains(t, err, "unsafe auto_clean output")

	o := load(body + "auto_clean_root: ..\n")
	history := ".pgxgen/" + manifestName("sql/pgxgen.yaml")
	changes, err := checkReadOnly(t, root, o)
	require.NoError(t, err)
	require.Contains(t, changes, Drift{"../" + history, "missing"})
	previewAndGenerate(t, root, o)
	tree := projectTree(t, root)
	require.Contains(t, tree[history], usersSQL)
	require.Contains(t, tree[history], usersGo)
	require.FileExists(t, filepath.Join(root, usersGo))

	delete(o.cfg.Schemas[0].Tables, "users")
	changes, err = checkReadOnly(t, root, o)
	require.NoError(t, err)
	require.Contains(t, changes, Drift{"../" + usersGo, "obsolete"})
	require.Contains(t, changes, Drift{"../" + history, "modified"})
	previewAndGenerate(t, root, o)
	require.NoFileExists(t, filepath.Join(root, usersGo))
	require.NoFileExists(t, filepath.Join(root, usersSQL))
	changes, err = checkReadOnly(t, root, o)
	require.NoError(t, err)
	require.Empty(t, changes)
}

func TestAutoCleanRootBoundaries(t *testing.T) {
	for _, tc := range []string{"absolute", "sibling", "filesystem root", "escape", "config symlink", "symlink", "edited", "untracked"} {
		t.Run(tc, func(t *testing.T) {
			root, _ := setupTestProject(t)
			cfg := newTestConfig(false)
			cfg.AutoCleanRoot = ".."
			s := &cfg.Schemas[0]
			s.SchemaDir = "migrations"
			s.Defaults.Crud.AutoClean = true
			s.Defaults.QueriesDirPrefix = "../shared"
			o := NewOrchestrator(logger.New(), cfg, filepath.Join(root, "sql", "pgxgen.yaml"))
			output := filepath.Join(root, "shared", "users", "users_gen.sql")
			want := "auto_clean_root"
			switch tc {
			case "absolute":
				cfg.AutoCleanRoot = root
			case "sibling":
				cfg.AutoCleanRoot = "../shared"
			case "filesystem root":
				cfg.AutoCleanRoot = strings.Repeat("../", 100) + ".."
			case "escape":
				s.Defaults.QueriesDirPrefix = "../../outside"
				want = "unsafe auto_clean output"
			case "config symlink":
				require.NoError(t, os.Symlink("sql", filepath.Join(root, "alias")))
				o = NewOrchestrator(logger.New(), cfg, filepath.Join(root, "alias", "pgxgen.yaml"))
				want = "without symlinks"
			case "symlink":
				require.NoError(t, os.Mkdir(filepath.Join(root, "other"), 0o700))
				require.NoError(t, os.Symlink("other", filepath.Join(root, "shared")))
				want = "unsafe auto_clean output"
			case "edited", "untracked":
				want = "untracked file"
				if tc == "edited" {
					_, err := o.Generate(t.Context(), GenerateOpts{})
					require.NoError(t, err)
					delete(s.Tables, "users")
					want = "modified or unrecognized"
				}
				require.NoError(t, os.MkdirAll(filepath.Dir(output), 0o700))
				require.NoError(t, os.WriteFile(output, []byte("-- handwritten"), 0o600))
			}
			before := projectTree(t, root)
			for _, dry := range []bool{true, false} {
				_, err := o.Generate(t.Context(), GenerateOpts{DryRun: dry})
				require.ErrorContains(t, err, want)
				require.Equal(t, before, projectTree(t, root))
			}
		})
	}
}

func TestAutoCleanRootClaims(t *testing.T) {
	root, _ := setupTestProject(t)
	nested := func(dir string) *Orchestrator {
		require.NoError(t, os.MkdirAll(filepath.Join(root, dir), 0o700))
		cfg := newTestConfig(false)
		cfg.AutoCleanRoot = "../.."
		s := &cfg.Schemas[0]
		s.SchemaDir = "../../sql/migrations"
		s.Defaults.Crud.AutoClean = true
		s.Defaults.QueriesDirPrefix = "../../shared"
		return NewOrchestrator(logger.New(), cfg, filepath.Join(root, dir, "pgxgen.yaml"))
	}
	first, second := nested("configs/a"), nested("configs/b")
	_, err := first.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(root, ".pgxgen", manifestName("configs/a/pgxgen.yaml")))
	require.NoError(t, os.Remove(filepath.Join(root, "shared", "users", "users_gen.sql")))
	before := projectTree(t, root)
	for _, setting := range []string{"../..", ""} {
		second.cfg.AutoCleanRoot = setting
		second.cfg.Schemas[0].Defaults.Crud.AutoClean = setting != ""
		_, err = second.Generate(t.Context(), GenerateOpts{})
		require.ErrorContains(t, err, "already owned")
		require.Equal(t, before, projectTree(t, root))
	}
}

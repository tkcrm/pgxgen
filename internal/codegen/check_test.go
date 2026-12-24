package codegen

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

// Include the timestamps of every directory. Creating a file inside the
// project and removing it before returning would still change its parent.
func unchangedProject(t *testing.T, root string) func() {
	t.Helper()
	before := projectTree(t, root)
	times := make(map[string]time.Time, len(before))
	for name := range before {
		info, err := os.Stat(filepath.Join(root, name))
		require.NoError(t, err)
		times[name] = info.ModTime()
	}
	return func() {
		t.Helper()
		require.Equal(t, before, projectTree(t, root))
		for name, want := range times {
			info, statErr := os.Stat(filepath.Join(root, name))
			require.NoError(t, statErr)
			require.Equal(t, want, info.ModTime(), name)
		}
	}
}

func checkReadOnly(t *testing.T, root string, o *Orchestrator) ([]Drift, error) {
	t.Helper()
	untouched := unchangedProject(t, root)
	changes, err := o.Check(t.Context())
	untouched()
	return changes, err
}

func TestCheckManagedProject(t *testing.T) {
	root, o, s := cleanProject(t)
	dir := filepath.Join(root, ".pgxgen")
	manifest := ".pgxgen/" + manifestName(o.configName)
	s.Sqlc.KeepGeneratedConfig = true
	// Missing debug snapshots and unrelated files are not generated-code drift.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mine.yaml"), []byte("# notes"), 0o600))
	changes, err := checkReadOnly(t, root, o)
	require.NoError(t, err)
	require.Empty(t, changes)

	require.NoError(t, os.WriteFile(filepath.Join(root, usersSQL), []byte("-- handwritten"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, usersGo), []byte("package users"), 0o600))
	changes, err = checkReadOnly(t, root, o)
	require.NoError(t, err)
	require.Equal(t, []Drift{{usersGo, "modified"}, {usersSQL, "modified"}}, changes)
	_, err = o.Generate(t.Context(), GenerateOpts{})
	require.ErrorContains(t, err, "refusing to change modified")
	untouched := unchangedProject(t, root)
	results, err := o.Generate(t.Context(), GenerateOpts{DryRun: true})
	require.ErrorContains(t, err, "refusing to change modified")
	require.Empty(t, results)
	untouched()

	delete(s.Tables["users"].Crud.Methods, "delete")
	changes, err = checkReadOnly(t, root, o)
	require.NoError(t, err)
	require.Contains(t, changes, Drift{manifest, "modified"})
	require.Contains(t, changes, Drift{usersGo, "obsolete"})
	require.Contains(t, changes, Drift{usersSQL, "obsolete"})
	_, err = o.Generate(t.Context(), GenerateOpts{})
	require.ErrorContains(t, err, "refusing to change modified")

	require.NoError(t, os.WriteFile(filepath.Join(root, manifest), []byte("{}"), 0o600))
	changes, err = checkReadOnly(t, root, o)
	require.ErrorContains(t, err, "manifest")
	require.Empty(t, changes)
}

func TestCheckReadOnly(t *testing.T) {
	root, path := setupTestProject(t)
	cfg := newTestConfig(true)
	s := &cfg.Schemas[0]
	s.Defaults.Crud.AutoClean = true
	s.Sqlc.KeepGeneratedConfig = true
	o := NewOrchestrator(logger.New(), cfg, path)
	changes, err := checkReadOnly(t, root, o)
	require.NoError(t, err)
	require.Contains(t, changes, Drift{usersGo, "missing"})
	require.Contains(t, changes, Drift{usersSQL, "missing"})
	require.Contains(t, changes, Drift{".pgxgen/" + manifestName(o.configName), "missing"})

	_, err = o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	snapshots, err := filepath.Glob(filepath.Join(root, ".pgxgen", "sqlc-*.yaml"))
	require.NoError(t, err)
	require.Len(t, snapshots, 1)
	require.NoError(t, os.WriteFile(snapshots[0], []byte("# user edits"), 0o600))
	changes, err = checkReadOnly(t, root, o)
	require.NoError(t, err)
	require.Empty(t, changes)

	require.NoError(t, os.WriteFile(filepath.Join(root, filepath.Dir(usersSQL), "bad.sql"), []byte("-- name: Bad :many\nSELECT * FROM missing;"), 0o600))
	changes, err = checkReadOnly(t, root, o)
	require.ErrorContains(t, err, "run sqlc")
	untouched := unchangedProject(t, root)
	results, err := o.Generate(t.Context(), GenerateOpts{DryRun: true})
	require.ErrorContains(t, err, "run sqlc")
	require.Empty(t, results)
	untouched()
	require.Empty(t, changes)
}

func TestCheckCanceled(t *testing.T) {
	root, path := setupTestProject(t)
	cfg := newTestConfig(true)
	o := NewOrchestrator(logger.New(), cfg, path)
	before := projectTree(t, root)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	changes, err := o.Check(ctx)
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, changes)
	require.Equal(t, before, projectTree(t, root))
}

func TestCheckTemporaryPath(t *testing.T) {
	root, path := setupTestProject(t)
	cfg := newTestConfig(true)
	cfg.Schemas[0].Sqlc.Defaults.EmitInterface = false
	require.NoError(t, os.WriteFile(filepath.Join(root, "sql", "migrations", "001_init.sql"), []byte("-- +goose Up\n"+testSchemaSQL+"-- +goose Down\nDROP TABLE users;"), 0o600))
	o := NewOrchestrator(logger.New(), cfg, path)
	dir := filepath.Join(root, filepath.Dir(usersSQL))
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "manual.sql"), []byte("-- name: Manual :many\nSELECT id FROM users;"), 0o600))
	_, err := o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	require.NoError(t, os.Remove(filepath.Join(root, usersGo)))
	names := []string{"scratch[1]", "scratch["}
	if filepath.Separator == '/' {
		names = append(names, "scratch*", "scratch?")
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			temp := filepath.Join(t.TempDir(), name)
			require.NoError(t, os.Mkdir(temp, 0o700))
			for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
				t.Setenv(key, temp)
			}
			changes, err := checkReadOnly(t, root, o)
			require.NoError(t, err)
			require.Equal(t, []Drift{{usersGo, "missing"}}, changes)
			files, err := os.ReadDir(temp)
			require.NoError(t, err)
			require.Empty(t, files)
		})
	}
}

func TestCheckProjectGlob(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "project[1]")
	require.NoError(t, os.Mkdir(root, 0o700))
	cfg := newTestConfig(true)
	s := &cfg.Schemas[0]
	s.SchemaDir = "schema.sql"
	s.Tables["users"] = config.TableConfig{QueriesDir: "q", OutputDir: "store"}
	for dir, name := range map[string]string{"project[1]": "Wanted", "project1": "Other"} {
		q := filepath.Join(parent, dir, "q")
		require.NoError(t, os.MkdirAll(q, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(parent, dir, "schema.sql"), []byte(testSchemaSQL), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(q, "manual.sql"), []byte("-- name: "+name+" :many\nSELECT id FROM users;"), 0o600))
	}
	o := NewOrchestrator(logger.New(), cfg, filepath.Join(root, "pgxgen.yaml"))
	require.ErrorContains(t, o.Validate(), "config directory")
	_, err := o.Generate(t.Context(), GenerateOpts{})
	require.ErrorContains(t, err, "config directory")
	_, err = checkReadOnly(t, root, o)
	require.ErrorContains(t, err, "config directory")
	require.NoDirExists(t, filepath.Join(root, "store"))
	_, err = o.Generate(t.Context(), GenerateOpts{Targets: []string{"crud"}})
	require.NoError(t, err)
}

func TestCheckEscapedTempWithBackslash(t *testing.T) {
	if filepath.Separator != '/' {
		t.Skip("literal backslash in file name")
	}
	root, path := setupTestProject(t)
	cfg := newTestConfig(true)
	s := &cfg.Schemas[0]
	s.Sqlc.Defaults.EmitInterface = false
	table := s.Tables["users"]
	table.QueriesDir, table.OutputDir = "q", "store"
	table.Crud.Methods = map[string]*config.MethodConfig{"get": {Name: "GetUsers"}}
	s.Tables = map[string]config.TableConfig{`u\sers`: table}
	require.NoError(t, os.WriteFile(filepath.Join(root, "sql", "migrations", "001_init.sql"), []byte(`CREATE TABLE "u\sers" (id INTEGER PRIMARY KEY);`), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(root, "q"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "q", "manual.sql"), []byte("-- name: Manual :many\n"+`SELECT id FROM "u\sers";`), 0o600))
	o := NewOrchestrator(logger.New(), cfg, path)
	_, err := o.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	const missing = `store/u\sers_gen.sql.go`
	require.NoError(t, os.Remove(filepath.Join(root, missing)))
	temp := filepath.Join(t.TempDir(), "scratch[1]")
	require.NoError(t, os.Mkdir(temp, 0o700))
	t.Setenv("TMPDIR", temp)
	changes, err := checkReadOnly(t, root, o)
	require.NoError(t, err)
	require.Equal(t, []Drift{{missing, "missing"}}, changes)
}

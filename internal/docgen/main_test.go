package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/cli"
)

func TestDocsCheckReadOnly(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "docs")
	require.NoError(t, os.Mkdir(dir, 0o755))
	for _, guide := range guides {
		require.NoError(t, os.WriteFile(filepath.Join(dir, guide.source), []byte("# Test\n"), 0o644))
	}
	require.Error(t, syncDocs(root, true))
	require.NoDirExists(t, filepath.Join(dir, "examples"))
	require.NoDirExists(t, filepath.Join(root, "skills"))

	require.NoError(t, syncDocs(root, false))
	require.NoError(t, syncDocs(root, true))
	example := filepath.Join(dir, "examples", "mysql.yaml")
	ref := filepath.Join(root, "skills", "pgxgen", "references", "config.md")
	require.NoError(t, os.WriteFile(example, []byte("stale"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "configuration.md"), []byte("# New\n"), 0o644))
	err := syncDocs(root, true)
	require.ErrorContains(t, err, example)
	require.ErrorContains(t, err, ref)
	require.Equal(t, "stale", string(readFile(t, example)))
	require.Contains(t, string(readFile(t, ref)), "# Test")
	require.NoError(t, syncDocs(root, false))
	require.Contains(t, string(readFile(t, ref)), "# New")
	require.NoError(t, syncDocs(root, true))
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return data
}

func TestPublishedExamples(t *testing.T) {
	repo := filepath.Join("..", "..")
	examples := filepath.Join(repo, "docs", "examples")
	for _, engine := range engines {
		t.Run(engine, func(t *testing.T) {
			// Compare the published file to the actual CLI output before using it.
			data := readFile(t, filepath.Join(examples, engine+".yaml"))
			var stdout bytes.Buffer
			app := cli.NewApp("test")
			app.Writer = &stdout
			require.NoError(t, app.Run(t.Context(), []string{"pgxgen", "example", "--engine", engine}))
			require.Equal(t, stdout.String(), string(data), "run make docs")

			// Reuse the pinned Go module graph so pgx/v5 builds offline.
			dir := t.TempDir()
			for _, file := range []string{"go.mod", "go.sum"} {
				require.NoError(t, os.WriteFile(filepath.Join(dir, file), readFile(t, filepath.Join(repo, file)), 0o644))
			}
			migrations := filepath.Join(dir, "sql", "migrations", engine)
			require.NoError(t, os.MkdirAll(migrations, 0o755))
			ddl := readFile(t, filepath.Join(examples, engine+".sql"))
			require.NoError(t, os.WriteFile(filepath.Join(migrations, "001_users.sql"), ddl, 0o644))
			path := filepath.Join(dir, "pgxgen.yaml")
			require.NoError(t, os.WriteFile(path, data, 0o644))
			for _, command := range []string{"validate", "generate", "check"} {
				require.NoError(t, cli.NewApp("test").Run(t.Context(), []string{"pgxgen", "--config", path, command}))
			}
			require.FileExists(t, filepath.Join(dir, "sql", "queries", engine, "users", "users_gen.sql"))
			require.FileExists(t, filepath.Join(dir, "internal", "models", "models_gen.go"))
			store := filepath.Join(dir, "internal", "store", "repos", "users")
			require.FileExists(t, filepath.Join(store, "users_gen.sql.go"))
			require.FileExists(t, filepath.Join(store, "constants_gen.go"))

			cmd := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "./...")
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
			output, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", output)
		})
	}
}

//go:build unix

package cli_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/cli"
)

func TestCheckInterrupt(t *testing.T)          { testInterrupt(t, "check", true) }
func TestGenerateInterrupt(t *testing.T)       { testInterrupt(t, "generate", false) }
func TestGenerateDryRunInterrupt(t *testing.T) { testInterrupt(t, "generate --dry-run", true) }
func TestWatchInterrupt(t *testing.T)          { testInterrupt(t, "watch", false) }

func TestWatchAutoCleanInterrupt(t *testing.T) { testInterrupt(t, "watch", true) }

func testInterrupt(t *testing.T, command string, autoClean bool) {
	t.Helper()
	if os.Getenv("PGXGEN_TEST_INTERRUPT") == "child" {
		args := []string{"pgxgen"}
		if autoClean {
			args = append(args, "--config", os.Getenv("PGXGEN_TEST_CONFIG"))
		}
		args = append(args, strings.Fields(command)...)
		err := cli.NewApp("test").Run(t.Context(), args)
		if command == "watch" {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, context.Canceled)
		}
		return
	}

	root := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(data), 0o600))
	}
	project := fmt.Sprintf(`version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    defaults: {crud: {auto_clean: %t}}
    models: {output_dir: models, package_name: models, package_path: example.org/project/models, sql_package: database/sql}
    sqlc: {defaults: {sql_package: database/sql}}
    tables: {users: {queries_dir: queries.sql, output_dir: store}}
`, autoClean)
	write("schema.sql", "CREATE TABLE users (id INTEGER PRIMARY KEY);")
	configName := "pgxgen.yaml"
	if autoClean {
		configName = "external.yaml"
		// Seed a real manifest with a query output the next run must retire.
		write("old.sql", "-- name: Previous :one\nSELECT id FROM users LIMIT 1;\n")
		write(configName, strings.Replace(project, "queries.sql", "old.sql", 1))
		err := cli.NewApp("test").Run(t.Context(), []string{"pgxgen", "--config", filepath.Join(root, configName), "generate"})
		require.NoError(t, err)
		require.FileExists(t, filepath.Join(root, "store", "old.sql.go"))
	} else {
		require.NoError(t, os.Mkdir(filepath.Join(root, "store"), 0o700))
		write("store/db.go", "package store\n")
		require.NoError(t, os.Mkdir(filepath.Join(root, "models"), 0o700))
		write("models/models.go", "package models\n")
	}
	write(configName, project)
	snapshot := func() map[string]string {
		t.Helper()
		files := make(map[string]string)
		for _, dir := range []string{"store", "models", ".pgxgen"} {
			paths, err := filepath.Glob(filepath.Join(root, dir, "*"))
			require.NoError(t, err)
			for _, path := range paths {
				data, err := os.ReadFile(path)
				require.NoError(t, err)
				files[path] = string(data)
			}
		}
		return files
	}
	before := snapshot()
	var queries strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&queries, "-- name: Read%d :one\nSELECT id FROM users LIMIT 1;\n", i)
	}
	write("queries.sql", queries.String())

	// Signal only the subprocess. Wait until watch has registered the
	// schema, then interrupt a real sqlc run and verify cleanup on exit.
	exe, err := os.Executable()
	require.NoError(t, err)
	log, err := os.CreateTemp(root, "interrupt-*.log")
	require.NoError(t, err)
	defer func() { require.NoError(t, log.Close()) }()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^"+t.Name()+"$")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PGXGEN_TEST_INTERRUPT=child")
	if autoClean {
		// Launch from outside the project with a non-default config filename.
		cmd.Dir = t.TempDir()
		path := filepath.Join(root, configName)
		cmd.Env = append(cmd.Env, "PGXGEN_TEST_CONFIG="+path)
	}
	workerParent := root
	if command == "check" || command == "generate --dry-run" {
		tmp := t.TempDir()
		cmd.Env = append(cmd.Env, "TMPDIR="+tmp)
		workerParent = filepath.Join(tmp, "pgxgen-check-*")
		defer func() {
			files, err := os.ReadDir(tmp)
			require.NoError(t, err)
			require.Empty(t, files)
		}()
	}
	cmd.Stdout, cmd.Stderr = log, log
	require.NoError(t, cmd.Start())
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
	}()
	if command == "watch" {
		require.Eventually(t, func() bool {
			output, _ := os.ReadFile(log.Name())
			return strings.Contains(string(output), "watching for changes")
		}, 5*time.Second, 10*time.Millisecond)
		if autoClean {
			write("changed.sql", "CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT);")
			write(configName, strings.Replace(project, "schema.sql", "changed.sql", 1))
		} else {
			write("schema.sql", "CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT);")
		}
	}
	require.Eventually(t, func() bool {
		files, _ := filepath.Glob(filepath.Join(workerParent, ".pgxgen", "sqlc-run-*.yaml"))
		return len(files) == 1
	}, 10*time.Second, time.Millisecond)
	require.NoError(t, cmd.Process.Signal(os.Interrupt))
	err = cmd.Wait()
	output, readErr := os.ReadFile(log.Name())
	require.NoError(t, readErr)
	require.NoError(t, err, "%s", output)
	if command == "watch" {
		require.Contains(t, string(output), "watcher stopped")
	}
	if !autoClean {
		require.NoDirExists(t, filepath.Join(root, ".pgxgen"))
	}
	require.Equal(t, before, snapshot())
}

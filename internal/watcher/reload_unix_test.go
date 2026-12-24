//go:build unix

package watcher

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWatchRejectsFIFO(t *testing.T) {
	for _, input := range []string{"migration", "query"} {
		t.Run(input, func(t *testing.T) {
			root := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.test/project\n\ngo 1.23\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(root, "users.sql"), []byte("CREATE TABLE users(id INTEGER);"), 0o600))
			config := filepath.Join(root, "pgxgen.yaml")
			require.NoError(t, os.WriteFile(config, []byte(reloadConfig("users.sql")), 0o600))
			require.NoError(t, os.Mkdir(filepath.Join(root, "input"), 0o700))
			fifo := filepath.Join(root, "pipe")
			require.NoError(t, syscall.Mkfifo(fifo, 0o600))
			require.NoError(t, os.Symlink(fifo, filepath.Join(root, "input", "001.sql")))
			log := startWatch(t, root, "users.sql")
			// Release a blocked reader if the regression returns.
			t.Cleanup(func() {
				if f, err := os.OpenFile(fifo, os.O_RDWR|syscall.O_NONBLOCK, 0); err == nil {
					_ = f.Close()
				}
			})
			next := reloadConfig("input")
			if input == "query" {
				next = reloadConfig("users.sql") + "    tables: {users: {queries_dir: input, output_dir: store}}\n    sqlc: {defaults: {sql_package: database/sql}}\n"
			}
			require.NoError(t, os.WriteFile(config, []byte(next), 0o600))
			log.wait(t, "expected a regular")
			require.NoError(t, os.WriteFile(config, []byte(reloadConfig("users.sql")), 0o600))
			log.wait(t, "regeneration complete")
			require.Contains(t, readModels(t, root), "type User struct")
		})
	}
}

func TestWatchTemplateFIFO(t *testing.T) {
	p := sourceProject(t, sourceConfig)
	fifo := p.path(overridePath)
	require.NoError(t, os.MkdirAll(filepath.Dir(fifo), 0o700))
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))
	t.Cleanup(func() {
		if f, err := os.OpenFile(fifo, os.O_RDWR|syscall.O_NONBLOCK, 0); err == nil {
			_ = f.Close()
		}
	})
	p.log.wait(t, "expected a regular template file")
	require.NoError(t, os.Remove(fifo))
	p.wait()
	require.Contains(t, p.read("queries/users_gen.sql"), "SELECT *")
}

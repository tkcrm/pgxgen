package cli_test

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/cli"
	"github.com/tkcrm/pgxgen/internal/config"
	"gopkg.in/yaml.v3"
)

func runMigration(t *testing.T, path string, stdout, stderr io.Writer, args ...string) error {
	t.Helper()
	app := cli.NewApp("test")
	app.Writer, app.ErrWriter = stdout, stderr
	return app.Run(t.Context(), append([]string{"pgxgen", "--config", path, "migrate"}, args...))
}

func TestMigrateOutput(t *testing.T) {
	path := migrationFile(t, legacyConfig)
	root := filepath.Dir(path)
	migrations := filepath.Join(root, "migrations")
	require.NoError(t, os.Mkdir(migrations, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(migrations, "001.sql"), []byte("CREATE TABLE users (id INTEGER PRIMARY KEY);"), 0o600))

	var stdout, stderr bytes.Buffer
	require.NoError(t, runMigration(t, path, &stdout, &stderr))
	require.Empty(t, stderr.String())
	require.Equal(t, legacyConfig, readMigrationFile(t, path))
	require.NoFileExists(t, path+".v1.bak")

	decoder := yaml.NewDecoder(bytes.NewReader(stdout.Bytes()))
	decoder.KnownFields(true)
	var cfg config.V2Config
	require.NoError(t, decoder.Decode(&cfg))
	require.Equal(t, "2", cfg.Version)
	require.ErrorIs(t, decoder.Decode(&yaml.Node{}), io.EOF)

	preview := filepath.Join(root, "new.yaml")
	require.NoError(t, os.WriteFile(preview, stdout.Bytes(), 0o600))
	require.NoError(t, cli.NewApp("test").Run(t.Context(), []string{"pgxgen", "--config", preview, "validate"}))

	stdout.Reset()
	require.NoError(t, runMigration(t, path, &stdout, &stderr, "--in-place"))
	require.Empty(t, stdout.String())
	require.Contains(t, stderr.String(), path+".v1.bak")
	require.NotContains(t, stderr.String(), "delete your sqlc.yaml")
	require.Equal(t, readMigrationFile(t, preview), readMigrationFile(t, path))
}

type shortMigrationWriter struct{}

func (shortMigrationWriter) Write(p []byte) (int, error) {
	return len(p) / 2, nil
}

func TestMigrateOutputFailure(t *testing.T) {
	path := migrationFile(t, legacyConfig)
	reader, writer := io.Pipe()
	require.NoError(t, reader.Close())
	var stdout, stderr bytes.Buffer
	require.ErrorIs(t, runMigration(t, path, writer, &stderr), io.ErrClosedPipe)
	require.ErrorIs(t, runMigration(t, path, shortMigrationWriter{}, &stderr), io.ErrShortWrite)
	require.Empty(t, stderr.String())
	require.Equal(t, legacyConfig, readMigrationFile(t, path))
	require.NoFileExists(t, path+".v1.bak")

	// The diagnostic is written only after the replacement has succeeded.
	require.ErrorIs(t, runMigration(t, path, &stdout, writer, "--in-place"), io.ErrClosedPipe)
	require.Empty(t, stdout.String())
	require.Equal(t, legacyConfig, readMigrationFile(t, path+".v1.bak"))
	_, err := config.LoadV2Config(path)
	require.NoError(t, err)

	// Trying to migrate an already converted file must not print success.
	require.Error(t, runMigration(t, path, &stdout, &stderr))
	require.Error(t, runMigration(t, path, &stdout, &stderr, "--in-place"))
	require.Empty(t, stdout.String())
	require.Empty(t, stderr.String())
}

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

func TestV1MigrationGuidance(t *testing.T) {
	var help, diagnostics bytes.Buffer
	path := migrationFile(t, legacyConfig)
	require.NoError(t, runMigration(t, path, &help, &diagnostics, "--help"))
	for _, text := range []string{"v0.6.x", "No removal", "standard output", "--in-place", ".v1.bak", "validate"} {
		require.Contains(t, help.String(), text)
	}
	require.Empty(t, diagnostics.String())
	for _, input := range []string{legacyConfig, "sqlc: [{schema_dir: migrations}]"} {
		file := migrationFile(t, input)
		err := runProject(t, file, "validate")
		require.ErrorContains(t, err, file)
		require.ErrorContains(t, err, "pgxgen migrate --help")
		require.ErrorContains(t, err, "v0.6.x")
		require.Equal(t, input, readMigrationFile(t, file))
	}
}

func TestV1ProjectUpgrade(t *testing.T) {
	// Adapt the v0.3.14 README's models.move and CRUD example to the
	// repository's PostgreSQL authors fixture and a matching sqlc source.
	const source = `version: "1"
sqlc:
  - schema_dir: sql/migrations
    models:
      move:
        output_dir: internal/models
        output_file_name: models_gen.go
        package_name: models
        package_path: github.com/company/project/internal/models
    crud:
      tables:
        authors:
          output_dir: sql/queries/authors
          primary_column: id
          methods:
            get: {name: GetAuthorByID}
            delete: {}
    constants:
      tables:
        authors:
          output_dir: internal/store
          include_column_names: true
`
	const sqlc = `version: "2"
sql:
  - schema: sql/migrations
    queries: sql/queries/authors
    engine: postgresql
    gen:
      go: {sql_package: pgx/v5, out: internal/store, emit_interface: true}
`
	path := migrationFile(t, source)
	root := filepath.Dir(path)
	db := filepath.Join(root, "sql", "migrations")
	require.NoError(t, os.MkdirAll(db, 0o700))
	const migration = "000001_init_ddl.up.sql"
	ddl, err := os.ReadFile(filepath.Join("..", "..", "testdata", "sql", "migrations", "postgres", migration))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(db, migration), ddl, 0o600))
	sqlcPath := filepath.Join(root, "sqlc.yaml")
	require.NoError(t, os.WriteFile(sqlcPath, []byte(sqlc), 0o600))

	var stdout, stderr bytes.Buffer
	require.NoError(t, runMigration(t, path, &stdout, &stderr))
	preview := filepath.Join(root, "new.yaml")
	require.NoError(t, os.WriteFile(preview, stdout.Bytes(), 0o600))
	require.NoError(t, runProject(t, preview, "validate"))
	require.Equal(t, source, readMigrationFile(t, path))
	require.NoFileExists(t, path+".v1.bak")

	require.NoError(t, migrateFile(t, path))
	require.Equal(t, stdout.String(), readMigrationFile(t, path))
	require.Equal(t, source, readMigrationFile(t, path+".v1.bak"))
	require.NoError(t, runProject(t, path, "validate"))
	require.NoError(t, cli.NewApp("test").Run(t.Context(), []string{"pgxgen", "--config", path, "generate"}))
	require.Contains(t, readMigrationFile(t, filepath.Join(root, "internal", "store", "querier.go")), "GetAuthorByID")
	require.FileExists(t, filepath.Join(root, "internal", "models", "models_gen.go"))
	require.Contains(t, readMigrationFile(t, filepath.Join(root, "internal", "store", "constants_gen.go")), "ColumnAuthorsID")

	// Restoring v1 leaves the completed backup in place, so an accidental
	// second conversion cannot overwrite the recovery copy.
	require.NoError(t, os.WriteFile(path, []byte(readMigrationFile(t, path+".v1.bak")), 0o600))
	require.ErrorIs(t, migrateFile(t, path), os.ErrExist)
	require.Equal(t, source, readMigrationFile(t, path))
	require.Equal(t, source, readMigrationFile(t, path+".v1.bak"))
	require.Equal(t, sqlc, readMigrationFile(t, sqlcPath))
}

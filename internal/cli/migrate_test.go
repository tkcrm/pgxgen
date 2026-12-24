package cli_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/cli"
	"github.com/tkcrm/pgxgen/internal/config"
)

const legacyConfig = "# Preserve this comment.\r\nversion: \"1\"\r\nsqlc: [{schema_dir: migrations}]\r\n"

func migrateFile(t *testing.T, path string) error {
	t.Helper()
	return cli.NewApp("test").Run(t.Context(), []string{"pgxgen", "--config", path, "migrate", "--in-place", "--sqlc-config", ""})
}

func migrationFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pgxgen.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func readMigrationFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(data)
}

func TestMigrateInPlaceTwice(t *testing.T) {
	path := migrationFile(t, legacyConfig)
	backup := path + ".v1.bak"
	require.NoError(t, migrateFile(t, path))
	require.Equal(t, legacyConfig, readMigrationFile(t, backup))
	cfg, err := config.LoadV2Config(path)
	require.NoError(t, err)
	require.Len(t, cfg.Schemas, 1)
	require.Equal(t, "migrations", cfg.Schemas[0].SchemaDir)

	converted := readMigrationFile(t, path)
	err = migrateFile(t, path)
	require.Equal(t, legacyConfig, readMigrationFile(t, backup))
	require.Equal(t, converted, readMigrationFile(t, path))
	require.ErrorContains(t, err, `version "2"`)
	if runtime.GOOS != "windows" {
		for _, file := range []string{path, backup} {
			info, err := os.Stat(file)
			require.NoError(t, err)
			require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		}
	}
}

func TestMigrateInPlaceInvalidSource(t *testing.T) {
	for _, tc := range []struct {
		name, source string
	}{
		{"empty", ""},
		{"unrelated", "services: {users: {}}"},
		{"empty sqlc", "version: 1\nsqlc: []"},
		{"null sqlc entry", "version: 1\nsqlc: [{schema_dir: db}, null]"},
		{"empty sqlc entry", "sqlc:\n  -\n  - schema_dir: db"},
		{"null model entry", "generate: {models: [{schema_dir: db, output_dir: models, package_name: models}, null]}"},
		{"empty model entry", "generate:\n  models:\n    -\n    - {schema_dir: db, output_dir: models, package_name: models}"},
		{"missing path", "version: 1\nsqlc: [{schema_dir: db}, {}]"},
		{"blank path", "sqlc: [{schema_dir: '  '}]"},
		{"empty models", "generate: {models: [{}]}"},
		{"invalid output", "generate: {models: [{schema_dir: db, output_dir: models}]}"},
		{"invalid engine", "generate: {models: [{schema_dir: db, output_dir: models, package_name: models, engine: invalid}]}"},
		{"already v2", "version: 2\nschemas: []"},
		{"unknown version", "version: 9\nsqlc: [{schema_dir: db}]"},
		{"aliased version", "future: &1 2\nversion: *1\nsqlc: [{schema_dir: db}]"},
		{"empty version", "version: ''\nsqlc: [{schema_dir: db}]"},
		{"structured version", "version: [1]\nsqlc: [{schema_dir: db}]"},
		{"null version", "version: null\nsqlc: [{schema_dir: db}]"},
		{"mixed shapes", "schemas: []\nsqlc: [{schema_dir: db}]"},
		{"multiple documents", legacyConfig + "---\nversion: 2\n"},
		{"malformed", "version: 1\nsqlc: ["},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := migrationFile(t, tc.source)
			err := migrateFile(t, path)
			require.Equal(t, tc.source, readMigrationFile(t, path))
			files, readErr := os.ReadDir(filepath.Dir(path))
			require.NoError(t, readErr)
			require.Len(t, files, 1)
			require.Error(t, err)
		})
	}
}

func TestMigrateInPlaceExistingBackup(t *testing.T) {
	path := migrationFile(t, legacyConfig)
	backup := path + ".v1.bak"
	require.NoError(t, os.WriteFile(backup, []byte("first backup"), 0o600))
	err := migrateFile(t, path)
	require.Equal(t, "first backup", readMigrationFile(t, backup))
	require.Equal(t, legacyConfig, readMigrationFile(t, path))
	require.ErrorIs(t, err, os.ErrExist)
	require.ErrorContains(t, err, backup)
}

func TestMigrateInPlaceBackupFailure(t *testing.T) {
	path := migrationFile(t, legacyConfig)
	backup := path + ".v1.bak"
	require.NoError(t, os.Mkdir(backup, 0o700))
	require.ErrorContains(t, migrateFile(t, path), backup)
	require.DirExists(t, backup)
	require.Equal(t, legacyConfig, readMigrationFile(t, path))
	files, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	require.Len(t, files, 2)
}

func TestMigrateInPlaceSymlinks(t *testing.T) {
	path := migrationFile(t, legacyConfig)
	alias := filepath.Join(filepath.Dir(path), "linked.yaml")
	if err := os.Symlink(path, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	require.ErrorContains(t, migrateFile(t, alias), "regular file")
	require.NoFileExists(t, alias+".v1.bak")
	target, err := os.Readlink(alias)
	require.NoError(t, err)
	require.Equal(t, path, target)

	// A dangling backup symlink must not create its target.
	missing := filepath.Join(filepath.Dir(path), "missing")
	require.NoError(t, os.Symlink(missing, path+".v1.bak"))
	require.ErrorIs(t, migrateFile(t, path), os.ErrExist)
	require.NoFileExists(t, missing)
	require.Equal(t, legacyConfig, readMigrationFile(t, path))
}

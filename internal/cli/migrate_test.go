package cli_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/cli"
	"github.com/tkcrm/pgxgen/internal/config"
	"gopkg.in/yaml.v3"
)

const legacyConfig = "# Preserve this comment.\r\nversion: \"1\"\r\nsqlc: [{schema_dir: migrations}]\r\n"

func migrateFile(t *testing.T, path string) error {
	t.Helper()
	return cli.NewApp("test").Run(t.Context(), []string{"pgxgen", "--config", path, "migrate", "--in-place"})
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

func TestMigrateInPlaceRejectsUnfilteredWrites(t *testing.T) {
	for _, method := range []string{"update", "delete"} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			src := "sqlc: [{schema_dir: db, crud: {tables: {users: {methods: {" + method + ": {}}}}}}]"
			path := migrationFile(t, src)
			err := migrateFile(t, path)
			require.ErrorContains(t, err, "tables.users.crud.methods."+method)
			require.Equal(t, src, readMigrationFile(t, path))
			require.NoFileExists(t, path+".v1.bak")
			converted, err := config.MigrateV1ToV2(path, "")
			require.ErrorContains(t, err, "unfiltered write")
			require.Empty(t, converted)
		})
	}
}

func TestMigrateInPlaceKeepsWriteFilterDefaults(t *testing.T) {
	const src = `version: 1
sqlc:
  - schema_dir: db
    crud:
      default:
        methods:
          delete:
            where: {tenant_id: {}}
          update:
            where_additional: ["id IS NOT NULL"]
      tables:
        users:
          methods:
            delete: {}
            update: {name: UpdateActive}
`
	path := migrationFile(t, src)
	require.NoError(t, migrateFile(t, path))
	require.Equal(t, src, readMigrationFile(t, path+".v1.bak"))

	// The generated file should keep inheritance so later edits to defaults apply.
	var raw config.V2Config
	require.NoError(t, yaml.Unmarshal([]byte(readMigrationFile(t, path)), &raw))
	methods := raw.Schemas[0].Tables["users"].Crud.Methods
	require.Empty(t, methods["delete"].Where)
	require.Empty(t, methods["update"].WhereAdditional)

	effective, err := config.LoadV2Config(path)
	require.NoError(t, err)
	methods = effective.Schemas[0].Tables["users"].Crud.Methods
	require.Contains(t, methods["delete"].Where, "tenant_id")
	require.Equal(t, []string{"id IS NOT NULL"}, methods["update"].WhereAdditional)
	require.Equal(t, "UpdateActive", methods["update"].Name)
}

func TestMigrateDuplicateSchemaNames(t *testing.T) {
	const source = `version: "1"
sqlc:
  - schema_dir: a/migrations
    crud:
      auto_remove_generated_files: true
      tables: {users: {primary_column: id, output_dir: a/queries, methods: {get: {}}}}
  - schema_dir: b/migrations
    crud:
      auto_remove_generated_files: true
      tables: {users: {primary_column: id, output_dir: b/queries, methods: {get: {}}}}
generate:
  models:
    - {schema_dir: main_2, output_dir: c/models, package_name: models}
    - {schema_dir: d/sql, output_dir: d/models, package_name: models}
`
	path := migrationFile(t, source)
	for _, name := range []string{"a/migrations", "b/migrations", "main_2", "d/sql"} {
		dir := filepath.Join(filepath.Dir(path), name)
		require.NoError(t, os.MkdirAll(dir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "users.sql"), []byte("CREATE TABLE users (id INT PRIMARY KEY);"), 0o600))
	}

	preview, err := config.MigrateV1ToV2(path, "")
	require.NoError(t, err)
	require.NoError(t, migrateFile(t, path))
	require.Equal(t, source, readMigrationFile(t, path+".v1.bak"))
	require.Equal(t, string(preview), readMigrationFile(t, path))
	require.NoError(t, runProject(t, path, "validate"))
	cfg, err := config.LoadV2Config(path)
	require.NoError(t, err)
	names := make([]string, len(cfg.Schemas))
	for i, schema := range cfg.Schemas {
		names[i] = schema.Name
	}
	require.Equal(t, []string{"main", "main_3", "main_2", "main_4"}, names)
}

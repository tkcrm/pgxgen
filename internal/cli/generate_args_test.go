package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const generateProject = `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    defaults: {queries_dir: queries, output_dir: store, crud: {auto_clean: true}}
    tables: {users: {primary_column: id, crud: {methods: {get: {}}}}}
`

func TestGenerateArguments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.yaml")
	for _, args := range []string{"crdu", "sqlc", "all extra", "crud models", "models extra", "constants extra", "--dry-run crdu", "crud --debug extra"} {
		t.Run(args, func(t *testing.T) {
			err := runProject(t, path, "generate "+args)
			require.ErrorContains(t, err, "unexpected argument")
			require.NotErrorIs(t, err, os.ErrNotExist)
		})
	}
}

func TestGenerateTypoPreservesTrackedFiles(t *testing.T) {
	path := writeFilterProject(t, generateProject+"    sqlc: {defaults: {sql_package: database/sql}}\n")
	root := filepath.Dir(path)
	require.NoError(t, runProject(t, path, "generate"))
	manifests, err := filepath.Glob(filepath.Join(root, ".pgxgen", "outputs-*.json"))
	require.NoError(t, err)
	require.Len(t, manifests, 1)
	before, err := os.ReadFile(manifests[0])
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte(generateProject), 0o600))
	err = runProject(t, path, "generate crdu")
	for _, file := range []string{"db.go", "models.go", "users_gen.sql.go"} {
		require.FileExists(t, filepath.Join(root, "store", file))
	}
	require.ErrorContains(t, err, "crdu")
	after, err := os.ReadFile(manifests[0])
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestGenerateStageFlags(t *testing.T) {
	path := writeFilterProject(t, generateProject)
	root := filepath.Dir(path)
	for _, stage := range []string{"", "all", "crud", "models", "constants"} {
		for _, args := range []string{"generate " + stage + " --debug --dry-run", "generate --dry-run " + stage + " --debug"} {
			require.NoError(t, runProject(t, path, strings.TrimSpace(args)), args)
			require.NoDirExists(t, filepath.Join(root, "queries"), args)
			require.NoDirExists(t, filepath.Join(root, ".pgxgen"), args)
		}
	}
}

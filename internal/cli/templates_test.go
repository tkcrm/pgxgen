package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRetiredModelTemplates(t *testing.T) {
	path := writeFilterProject(t, `version: "2"
templates:
  models_dir: templates/models
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    models: {output_dir: models, package_name: models}
`)
	for _, command := range []string{"validate", "generate --dry-run", "generate models", "generate"} {
		err := runProject(t, path, command)
		require.ErrorContains(t, err, path)
		require.ErrorContains(t, err, "line 3")
		require.ErrorContains(t, err, "remove templates.models_dir")
		require.ErrorContains(t, err, "models.output_dir")
		require.NoDirExists(t, filepath.Join(filepath.Dir(path), "models"))
	}
}

func TestCRUDTemplatesAndModelOptions(t *testing.T) {
	path := writeFilterProject(t, `version: "2"
templates: {crud_dir: templates}
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    defaults: {queries_dir: queries, output_dir: store}
    tables: {users: {crud: {methods: {find: {}}}}}
    sqlc:
      overrides:
        rename: {user: Account, name: DisplayName, models_dir: ModelsDir}
    models:
      output_dir: domain
      package_name: domain
      package_path: example.org/demo/domain
      type_overrides: [{sql_type: text, go_type: "[]byte"}]
      emit_json_tags: true
      custom_tags: [{name: validate, format: required}]
`)
	dir := filepath.Dir(path)
	templates := filepath.Join(dir, "templates", "sqlite")
	require.NoError(t, os.MkdirAll(templates, 0o700))
	const find = "-- name: {{ .MethodName }} :many\nSELECT * FROM {{ .TableName }} ORDER BY name;"
	require.NoError(t, os.WriteFile(filepath.Join(templates, "find.sql.tmpl"), []byte(find), 0o600))
	for _, command := range []string{"validate", "generate"} {
		require.NoError(t, runProject(t, path, command))
	}
	sql, err := os.ReadFile(filepath.Join(dir, "queries", "users_gen.sql"))
	require.NoError(t, err)
	require.Contains(t, string(sql), "SELECT * FROM users ORDER BY name;")
	models, err := os.ReadFile(filepath.Join(dir, "domain", "models.go"))
	require.NoError(t, err)
	src := strings.Join(strings.Fields(string(models)), " ")
	require.Contains(t, src, "type Account struct")
	require.Contains(t, src, "DisplayName []byte")
	require.Contains(t, src, `json:"name"`)
	require.Contains(t, src, `validate:"required"`)
}

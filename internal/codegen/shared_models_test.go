package codegen_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/codegen"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

// Compile the generated packages together. Neither generator checks whether
// the other one chose the same names for types and fields.
func TestSharedModels(t *testing.T) {
	root := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		file := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
		require.NoError(t, os.WriteFile(file, []byte(data), 0o644))
	}
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, name))
		require.NoError(t, err)
		return string(data)
	}
	write("go.mod", "module example.org/shop\n\ngo 1.27.0\n")
	write("sql/pgxgen.yaml", `version: "2"
schemas:
  - name: shop
    engine: postgresql
    schema_dir: migrations
    models:
      output_dir: ../internal/domain
      output_file_name: models_gen.go
      package_name: entities
      sql_package: database/sql
      custom_types: [Code]
    sqlc:
      defaults:
        sql_package: database/sql
        emit_interface: true
        emit_result_struct_pointers: true
        emit_exact_table_names: true
      overrides:
        rename: {display_name: Label, user_status: AccountStatus, user_status_active: Enabled}
        columns:
          - column: users.code
            go_type: {type: Code}
          - column: users.alt
            go_type: {type: Code, pointer: true}
          - column: users.codes
            go_type: {type: '*Code'}
          - column: users.region
            go_type: example.org/shop/other/models.Region
    defaults:
      constants: {include_column_names: true}
      queries_dir_prefix: queries
      output_dir_prefix: ../internal/repos
    tables:
      users: {}
      posts: {}
`)
	write("sql/migrations/001.sql", `
CREATE TYPE user_status AS ENUM ('active', 'pending');
CREATE TABLE users (id bigint PRIMARY KEY, display_name text NOT NULL, code text NOT NULL, status user_status,
    group_ids text NOT NULL, alt text, codes text NOT NULL, region text NOT NULL);
CREATE TABLE posts (id bigint PRIMARY KEY, owner_id bigint NOT NULL REFERENCES users(id));
`)
	write("sql/queries/users/get.sql", `
-- name: GetByCode :one
SELECT * FROM users WHERE code = $1;
-- name: StatusForUser :one
SELECT status FROM users WHERE id = $1;
-- name: UserDetails :one
SELECT alt, codes, region FROM users WHERE id = $1;
`)
	write("sql/queries/posts/list.sql", `
-- name: ListOwners :many
SELECT users.* FROM users JOIN posts ON users.id = posts.owner_id;
`)
	write("other/models/region.go", "package models\n\ntype Region string\n")
	write("internal/domain/code.go", `package entities
type Code string
var _ *Code = Users{}.Alt
var _ *Code = Users{}.Codes
`)
	write("internal/repos/users/types.go", `package users
import models "example.org/shop/internal/domain"
var _ models.AccountStatus = models.Enabled
var _ TableName = TableUsers
var _ ColumnName = ColumnUsersID
var _ ColumnName = ColumnUsersLabel
var _ ColumnName = ColumnUsersGroupIds
var _ []string = UsersColumns().Strings()
var _ string = TableUsers.String()
var _ string = ColumnUsersID.String()
var _ *models.Code = UserDetailsRow{}.Codes
var _ *models.Code = UserDetailsRow{}.Alt
`)
	const handwritten = "package users\n\ntype Local struct { Value Code }\ntype Code int\n"
	write("internal/repos/users/models.go", handwritten)
	write("internal/repos/users/helper.go", "package users\n\nvar local Code\n")

	file := filepath.Join(root, "sql", "pgxgen.yaml")
	cfg, err := config.LoadV2Config(file)
	require.NoError(t, err)
	cfg.Schemas[0].Defaults.OutputDirPrefix = filepath.Join(root, "internal", "repos")
	orch := codegen.NewOrchestrator(logger.New(), cfg, file)
	_, err = orch.Generate(t.Context(), codegen.GenerateOpts{})
	require.NoError(t, err)
	require.Equal(t, handwritten, read("internal/repos/users/models.go"))
	require.Equal(t, "package users\n\nvar local Code\n", read("internal/repos/users/helper.go"))
	require.NoFileExists(t, filepath.Join(root, "internal", "repos", "posts", "models.go"))
	require.Contains(t, read("internal/repos/users/querier.go"), "models.Code")
	require.Contains(t, read("internal/repos/users/querier.go"), "models.NullAccountStatus")
	require.Contains(t, read("internal/repos/posts/querier.go"), "[]*models.Users")
	generated := read("internal/repos/users/get.sql.go")
	require.Contains(t, generated, `models "example.org/shop/internal/domain"`)
	require.Contains(t, generated, "*models.Code")
	require.Contains(t, generated, "externalmodels.Region")
	_, err = orch.Generate(t.Context(), codegen.GenerateOpts{Targets: []string{"sqlc"}})
	require.NoError(t, err)
	require.Equal(t, generated, read("internal/repos/users/get.sql.go"))

	// Standalone models must also declare the nullable enum used by User.Status.
	cfg.Schemas[0].Sqlc = nil
	cfg.Schemas[0].Models.OutputDir = "../internal/standalone"
	_, err = orch.Generate(t.Context(), codegen.GenerateOpts{Targets: []string{"models"}})
	require.NoError(t, err)
	write("internal/standalone/check.go", "package entities\nvar _ NullUserStatus = User{}.Status\n")

	cmd := exec.CommandContext(t.Context(), "go", "build", "./...")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
}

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

func TestSharedSkippedEnums(t *testing.T) {
	root := t.TempDir()
	write := func(path, text string) {
		t.Helper()
		file := filepath.Join(root, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
		require.NoError(t, os.WriteFile(file, []byte(text), 0o600))
	}
	write("go.mod", "module example.org/shop\n\ngo 1.27.0\n")
	write("pgxgen.yaml", `version: "2"
schemas:
  - name: app
    engine: postgresql
    schema_dir: schema.sql
    models:
      output_dir: models
      package_name: models
      sql_package: database/sql
      skip_enums: [status]
      custom_types: [NullAccountState, CustomState]
    sqlc:
      defaults: {sql_package: database/sql}
      overrides:
        rename: {status: AccountState, shop_status: OrderState}
        columns:
          - {column: users.explicit, go_type: {type: CustomState}}
    defaults: {queries_dir: queries, output_dir: store}
    tables: {users: {}}
`)
	write("schema.sql", `
CREATE TYPE status AS ENUM ('pending', 'active');
CREATE SCHEMA shop;
CREATE TYPE shop.status AS ENUM ('open', 'closed');
CREATE TABLE users (
    id bigint PRIMARY KEY,
    current_state status NOT NULL,
    previous status,
    history status[],
    order_state shop.status NOT NULL,
    explicit status NOT NULL
);
`)
	write("queries/get.sql", `
-- name: PreviousState :one
SELECT previous FROM users WHERE id = $1;
-- name: CurrentState :one
SELECT current_state FROM users WHERE id = $1;
-- name: ExplicitState :one
SELECT explicit FROM users WHERE id = $1;
`)
	write("models/status.go", `package models
import "database/sql"
type AccountState string
type OrderState string
type NullAccountState = sql.Null[AccountState]
type CustomState string
var _ AccountState = User{}.CurrentState
var _ NullAccountState = User{}.Previous
var _ []AccountState = User{}.History
var _ OrderState = User{}.OrderState
var _ CustomState = User{}.Explicit
`)
	write("store/check.go", `package store
import (
    "context"
    "example.org/shop/models"
)
func check(ctx context.Context,q *Queries) {
    var u models.User
    u.CurrentState,_ = q.CurrentState(ctx,1)
    u.Previous,_ = q.PreviousState(ctx,1)
    u.Explicit,_ = q.ExplicitState(ctx,1)
}
`)
	path := filepath.Join(root, "pgxgen.yaml")
	cfg, err := config.LoadV2Config(path)
	require.NoError(t, err)
	orch := codegen.NewOrchestrator(logger.New(), cfg, path)
	_, err = orch.Generate(t.Context(), codegen.GenerateOpts{})
	require.NoError(t, err)
	data, err := os.ReadFile(filepath.Join(root, "models", "models.go"))
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), "go", "build", "./...")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOSUMDB=off")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s\n%s", out, data)
	require.NotContains(t, string(data), "type NullOrderState")
	require.NotContains(t, string(data), "database/sql")
}

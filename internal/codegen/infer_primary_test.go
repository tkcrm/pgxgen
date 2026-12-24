package codegen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func TestInferPrimaryKeyRefresh(t *testing.T) {
	root, path := setupTestProject(t)
	require.NoError(t, os.WriteFile(path, []byte(`version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: sql/migrations
    defaults: {queries_dir: queries, crud: {infer_primary_key: true}}
    tables:
      users: {crud: {methods: {delete: {}}}}
`), 0o600))
	cfg, err := config.LoadV2Config(path)
	require.NoError(t, err)
	log := &cancelLog{Logger: logger.New()}
	orch := NewOrchestrator(log, cfg, path)
	require.NoError(t, orch.ValidateContext(t.Context()))
	require.Contains(t, strings.Join(log.later, "\n"), `schema "main": table "users": inferred primary_columns ["id"]`)
	_, err = orch.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	require.Nil(t, cfg.Schemas[0].Tables["users"].PrimaryColumns)
	require.ErrorContains(t, cfg.ValidateWriteFilters(), "unfiltered write")
	before := projectTree(t, root)
	ddl := filepath.Join(root, "sql", "migrations", "001_init.sql")
	require.NoError(t, os.WriteFile(ddl, []byte("CREATE TABLE users(id text);"), 0o600))
	_, err = orch.Generate(t.Context(), GenerateOpts{})
	require.ErrorContains(t, err, "no declared primary key")
	require.Equal(t, before["queries/users_gen.sql"], projectTree(t, root)["queries/users_gen.sql"])
	require.NoError(t, os.WriteFile(ddl, []byte("CREATE TABLE users(id text, code text PRIMARY KEY);"), 0o600))
	log.later = nil
	_, err = orch.Generate(t.Context(), GenerateOpts{DryRun: true})
	require.NoError(t, err)
	require.Contains(t, strings.Join(log.later, "\n"), `inferred primary_columns ["code"]`)
	_, err = orch.Generate(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	require.Contains(t, projectTree(t, root)["queries/users_gen.sql"], "WHERE code=?")
}

package models

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/sqlparser"
)

func TestSQLitePrimaryKeyFields(t *testing.T) {
	const ddl = `CREATE TABLE users (id TEXT PRIMARY KEY);
CREATE VIEW roster AS SELECT id FROM users;
CREATE TABLE required (id TEXT PRIMARY KEY NOT NULL);
CREATE TABLE strict_keys (id TEXT PRIMARY KEY) STRICT;
CREATE TABLE compact (id TEXT PRIMARY KEY) WITHOUT ROWID;
CREATE TABLE aliases (id INTEGER PRIMARY KEY);
CREATE TABLE descending (id INTEGER PRIMARY KEY DESC);
CREATE TABLE pairs (id INTEGER, code TEXT NOT NULL, PRIMARY KEY(id,code));`
	path := filepath.Join(t.TempDir(), "schema.sql")
	require.NoError(t, os.WriteFile(path, []byte(ddl), 0o600))
	parser, err := sqlparser.NewParser("sqlite")
	require.NoError(t, err)
	cat, err := parser.ParseSchema([]string{path})
	require.NoError(t, err)
	cfg := &config.SchemaConfig{
		Engine: "sqlite",
		Models: &config.ModelsConfig{
			PackageName: "models", SqlPackage: "database/sql",
			CustomTags: []config.CustomTagConfig{{Name: "validate", Format: "required"}},
		},
		Sqlc: &config.SqlcConfig{Overrides: &config.SqlcOverridesConfig{Types: []config.SqlcTypeOverride{
			{DbType: "text", GoType: "RequiredText"},
			{DbType: "text", Nullable: true, GoType: "NullableText"},
		}}},
	}
	data, err := Generate(cfg, cat)
	require.NoError(t, err)
	src := strings.Join(strings.Fields(string(data)), " ")
	const tag = " `validate:\"required\"`"
	for model, fields := range map[string]string{
		"User":       "ID NullableText",
		"Roster":     "ID NullableText",
		"Required":   "ID RequiredText" + tag,
		"StrictKey":  "ID RequiredText" + tag,
		"Compact":    "ID RequiredText" + tag,
		"Alias":      "ID int64" + tag,
		"Descending": "ID sql.NullInt64",
		"Pair":       "ID sql.NullInt64 Code RequiredText" + tag,
	} {
		require.Contains(t, src, "type "+model+" struct { "+fields+" }")
	}
}

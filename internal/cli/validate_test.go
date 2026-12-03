package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidate_SchemaQualifiedTables(t *testing.T) {
	const schemaSQL = `
CREATE SCHEMA iam;
CREATE TABLE iam.users (
	id uuid PRIMARY KEY,
	email text NOT NULL
);
CREATE TABLE public.orders (
	id uuid PRIMARY KEY
);
`

	tests := []struct {
		name    string
		tables  string
		wantErr string
	}{
		{name: "schema-qualified table", tables: "iam.users:\n        primary_column: id"},
		{name: "bare table in non-public schema", tables: "users:\n        primary_column: id"},
		{name: "public-qualified table", tables: "public.orders:\n        primary_column: id"},
		{name: "wrong schema", tables: "public.users:\n        primary_column: id", wantErr: `table "public.users" not found`},
		{name: "missing primary column", tables: "iam.users:\n        primary_column: uid", wantErr: `primary_column "uid" not found`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "migrations"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "migrations", "001_init.up.sql"), []byte(schemaSQL), 0o644))

			cfg := `version: "2"
schemas:
  - name: main
    engine: postgresql
    schema_dir: migrations
    tables:
      ` + tt.tables + "\n"
			cfgPath := filepath.Join(dir, "pgxgen.yaml")
			require.NoError(t, os.WriteFile(cfgPath, []byte(cfg), 0o644))

			err := NewApp("test").Run(t.Context(), []string{"pgxgen", "--config", cfgPath, "validate"})
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

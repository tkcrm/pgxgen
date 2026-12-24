package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"gopkg.in/yaml.v3"
)

func loadConfig(t *testing.T, data string) (*config.V2Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pgxgen.yaml")
	require.NoError(t, os.WriteFile(path, []byte(data), 0o644))
	return config.LoadV2Config(path)
}

func TestLoadV2ConfigMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pgxgen.yaml")
	cfg, err := config.LoadV2Config(path)
	require.Nil(t, cfg)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.ErrorContains(t, err, path)
}

func TestLoadV2ConfigUnknownFields(t *testing.T) {
	for _, tc := range []struct {
		name, body, path string
	}{
		{"root", "schemaz: []", "schemaz"},
		{"anchor", "schemas: [{tables: {users: &user {primary_colum: id}, others: *user}}]", "schemas[0].tables.users.primary_colum"},
		{"merged options", "schemas: [{tables: {users: {<<: {primary_colum: id}}}}]", "schemas[0].tables.users.primary_colum"},
		{"merge sequence", "schemas: [{tables: {users: {<<: [{primary_colum: id}, {output_dir: store}]}}}]", "schemas[0].tables.users.primary_colum"},
		{"alias value", "schemas: [{sqlc: {overrides: {rename: &opts {primary_colum: id}}}, tables: {users: *opts}}]", "schemas[0].tables.users.primary_colum"},
		{"alias key", "schemas: [{name: &k users, tables: {*k: {primary_colum: id}}}]", "schemas[0].tables.users.primary_colum"},
		{"shadowed option", "schemas: [{tables: {users: {<<: {crud: {skipped: true}}, crud: {methods: {delete: {}}}, primary_colum: id}}}]", "schemas[0].tables.users.primary_colum"},
		{"shadowed cycle", "schemas: [{tables: {users: {<<: {crud: &loop {<<: *loop}}, crud: {}, primary_colum: id}}}]", "schemas[0].tables.users.primary_colum"},
		{"after merge", "schemas: [{name: &k users, tables: {*k: {}, posts: {<<: {primary_column: id}, crdu: {}}}}]", "schemas[0].tables.posts.crdu"},
		{"schema", "schemas: [{}, {schema_dr: sql}]", "schemas[1].schema_dr"},
		{"where", "schemas: [{tables: {users: {crud: {methods: {find: {where: {name: {operatr: LIKE}}}}}}}}]", "schemas[0].tables.users.crud.methods.find.where.name.operatr"},
		{"override", "schemas: [{sqlc: {overrides: {columns: [{colum: users.id}]}}}]", "schemas[0].sqlc.overrides.columns[0].colum"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := loadConfig(t, "version: 2\n"+tc.body)
			require.Nil(t, cfg)
			var typeErr *yaml.TypeError
			require.ErrorAs(t, err, &typeErr)
			require.ErrorContains(t, err, "line 2")
			require.ErrorContains(t, err, tc.path)
		})
	}
}

func TestLoadV2ConfigDynamicKeys(t *testing.T) {
	cfg, err := loadConfig(t, `version: "2"
schemas:
  - sqlc:
      overrides:
        rename: {api_key: APIKey}
        types:
          - db_type: uuid
            go_type: {import: github.com/google/uuid, package: uuid, type: UUID, pointer: true}
        columns:
          - column: shop.users.name
            go_type: string
            go_struct_tag: 'validate:"required"'
    defaults:
      crud:
        methods:
          update: {column_values: {updated_at: CURRENT_TIMESTAMP}}
    tables:
      shop.users: &users
        primary_column: id
        crud:
          methods:
            update:
              where: {tenant_id: {value: "42"}}
      archived_users:
        <<: *users
---
# Empty trailing document.
`)
	require.NoError(t, err)
	schema := cfg.Schemas[0]
	require.Equal(t, "id", schema.Tables["archived_users"].PrimaryColumn)
	update := schema.Tables["shop.users"].Crud.Methods["update"]
	require.Equal(t, "42", update.Where["tenant_id"].Value)
	require.Equal(t, "CURRENT_TIMESTAMP", update.ColumnValues["updated_at"])
	overrides := schema.Sqlc.Overrides
	require.Equal(t, "APIKey", overrides.Rename["api_key"])
	require.Equal(t, "string", overrides.Columns[0].GoType)
	require.Equal(t, map[string]any{"import": "github.com/google/uuid", "package": "uuid", "type": "UUID", "pointer": true}, overrides.Types[0].GoType)
}

func TestLoadV2ConfigVersionDetection(t *testing.T) {
	for _, tc := range []struct {
		name, data, want string
	}{
		{"legacy", "version: 1\nlegacy: true", "pgxgen migrate"},
		{"missing", "legacy: true", "pgxgen migrate"},
		{"unsupported", "version: 3\nfuture: true", "unsupported config version: 3"},
		{"tagged extra mapping", "version: 2\n---\n!!null {unknown: true}", "single YAML document"},
		{"extra document", "version: 2\n---\nunknown: true", "single YAML document"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := loadConfig(t, tc.data)
			require.Nil(t, cfg)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestLoadV2ConfigMalformed(t *testing.T) {
	for _, tc := range []struct {
		name, data, want string
	}{
		{"invalid YAML", "version: [", "failed to parse config version"},
		{"wrong type", "version: 2\nschemas: true", "cannot unmarshal"},
		{"invalid trailing YAML", "version: 2\n---\n[", "failed to parse v2 config"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := loadConfig(t, tc.data)
			require.Nil(t, cfg)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestLoadV2ConfigRetiredTemplates(t *testing.T) {
	for _, body := range []string{
		"templates: {models_dir: old}",
		"templates: {crud_dir: sql, 'models_dir': null}",
		"schemas: [{sqlc: {overrides: {rename: &opts {models_dir: Name}}}}]\ntemplates: {<<: *opts}",
	} {
		cfg, err := loadConfig(t, "version: 2\n"+body)
		require.Nil(t, cfg)
		var typeErr *yaml.TypeError
		require.ErrorAs(t, err, &typeErr)
		require.ErrorContains(t, err, "remove templates.models_dir")
	}
}

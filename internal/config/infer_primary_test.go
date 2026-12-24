package config_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestInferPrimaryKeySettings(t *testing.T) {
	cfg, err := loadConfig(t, `version: 2
schemas:
- defaults: {crud: {infer_primary_key: true}}
  tables:
    inherited: &opts {crud: {methods: {delete: null}}}
    disabled: {<<: *opts, infer_primary_key: false}
    explicit: {<<: *opts, primary_column: id}
    list: {<<: *opts, primary_columns: [id]}
    read: {crud: {methods: {create: {}, batch_create: {}, find: {}, total: {}, exists: {}}}}
`)
	require.NoError(t, err)
	raw, err := yaml.Marshal(cfg)
	require.NoError(t, err)
	cfg, err = loadConfig(t, string(raw))
	require.NoError(t, err)
	tables := cfg.Schemas[0].ResolvedTables()
	require.Len(t, tables, 5)
	for _, table := range tables {
		require.Equal(t, table.Key == "inherited", table.InferPrimaryKey, table.Key)
	}
}

func TestInferPrimaryKeyStrictYAML(t *testing.T) {
	for _, body := range []string{
		"defaults: {crud: {infer_primary_key: yes}}",
		"defaults: {crud: {infer_primary_key: null}}",
		"tables: {roles: {infer_primary_key: on}}",
		"tables: {roles: {infer_primary_key: null}}",
		"defaults: {crud: {infer_primary_key: true}}, name: &empty '', tables: {roles: {primary_column: *empty, crud: {methods: {get: {}}}}}",
	} {
		_, err := loadConfig(t, "version: 2\nschemas: [{"+body+"}]")
		require.ErrorContains(t, err, "infer_primary_key", body)
	}
}

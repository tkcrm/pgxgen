package config_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestWriteColumnsSettings(t *testing.T) {
	cfg, err := loadConfig(t, `version: 2
schemas:
- defaults: {crud: {infer_write_columns: true, skip_default_columns: true}}
  tables:
    inherited: {}
    opt_out: {infer_write_columns: false}
    explicit: {skip_default_columns: false}
`)
	require.NoError(t, err)
	data, err := yaml.Marshal(cfg)
	require.NoError(t, err)
	cfg, err = loadConfig(t, string(data))
	require.NoError(t, err)
	s := cfg.Schemas[0]
	for name, table := range s.Tables {
		infer, skip := table.WriteColumnOptions(s.Defaults.Crud)
		require.Equal(t, name != "opt_out", infer)
		require.Equal(t, name != "explicit", skip)
	}
	for _, name := range []string{"infer_write_columns", "skip_default_columns"} {
		for _, raw := range []string{"tables: {docs: {" + name + ": null}}", "defaults: {crud: {" + name + ": yes}}"} {
			_, err := loadConfig(t, "version: 2\nschemas: [{"+raw+"}]")
			require.ErrorContains(t, err, name)
		}
	}
}

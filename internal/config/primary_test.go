package config_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestCompositeYAML(t *testing.T) {
	cfg, err := loadConfig(t, `version: 2
schemas:
 - tables:
     roles: &roles {primary_columns: &keys [user_id, role_id]}
     archived: {<<: *roles}
     copies: {primary_columns: *keys}
     users: {primary_column: id}
`)
	require.NoError(t, err)
	raw, err := yaml.Marshal(cfg)
	require.NoError(t, err)
	decoded, err := loadConfig(t, string(raw))
	require.NoError(t, err)
	tables := decoded.Schemas[0].Tables
	for _, name := range []string{"roles", "archived", "copies"} {
		require.Equal(t, []string{"user_id", "role_id"}, tables[name].PrimaryColumns)
	}
	require.Nil(t, tables["users"].PrimaryColumns)
	require.Equal(t, "id", tables["users"].PrimaryColumn)
}

func TestCompositeInvalidYAML(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"{<<: {primary_column: null}, primary_columns: [id]}", "only one"},
		{"{<<: {primary_columns: [user_id, null]}}", "primary_columns[1]"},
		{"{primary_columns: [user_id, 1]}", "primary_columns[1]"},
		{"{primary_columns: [user_id, &key null, *key]}", "primary_columns[1]"},
	} {
		_, err := loadConfig(t, "version: 2\nschemas: [{tables: {roles: "+tc.body+"}}]")
		require.ErrorContains(t, err, "schemas[0].tables.roles")
		require.ErrorContains(t, err, tc.want)
	}
}

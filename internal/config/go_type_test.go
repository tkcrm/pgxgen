package config_test

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoadV2ConfigOverrideGoTypes(t *testing.T) {
	const prefix = `version: "2"
schemas:
  - name: main
    engine: sqlite
    schema_dir: schema.sql
    models: {output_dir: models, package_name: models, package_path: example.org/demo/models}
    sqlc:
      overrides:
`
	for _, tc := range []struct{ name, override, path string }{
		{"typo", "columns: [{column: users.name, go_type: {type: string, pointr: true}}]", "columns[0].go_type.pointr"},
		{"merge", "types: [{db_type: TEXT, go_type: {type: string, <<: {slic: true}}}]", "types[0].go_type.slic"},
		{"quoted bool", "types: [{db_type: TEXT, go_type: {type: string, pointer: 'true'}}]", "types[0].go_type.pointer"},
		{"slice", "columns: [{column: users.id, go_type: {type: int64, slice: 1}}]", "columns[0].go_type.slice"},
		{"missing type", "types: [{db_type: TEXT, go_type: {pointer: true}}]", "types[0].go_type.type"},
		{"bad type", "columns: [{column: users.id, go_type: {type: false}}]", "columns[0].go_type.type"},
		{"empty type", "types: [{db_type: TEXT, go_type: {type: ' '}}]", "types[0].go_type.type"},
		{"import", "types: [{db_type: TEXT, go_type: {type: ID, import: 3}}]", "types[0].go_type.import"},
		{"package", "types: [{db_type: TEXT, go_type: {type: ID, package: test}}]", "types[0].go_type.package"},
		{"package alias", "types: [{db_type: TEXT, go_type: {type: ID, import: example.com/demo, package: 'foo-bar'}}]", "types[0].go_type.package"},
		{"import path", "types: [{db_type: TEXT, go_type: {type: ID, import: 'foo bar'}}]", "types[0].go_type.import"},
		{"empty scalar", "types: [{db_type: TEXT, go_type: '  '}]", "types[0].go_type"},
		{"missing", "types: [{db_type: INT, go_type: int64}, {db_type: TEXT}]", "types[1].go_type"},
		{"null", "columns: [{column: users.id, go_type: null, go_struct_tag: 'json:\"id\"'}]", "columns[0].go_type"},
		{"boolean", "columns: [{column: users.id, go_type: true}]", "columns[0].go_type"},
		{"number", "types: [{db_type: INT, go_type: 42}]", "types[0].go_type"},
		{"sequence", "types: [{db_type: TEXT, go_type: [string]}]", "types[0].go_type"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := loadConfig(t, prefix+"        "+tc.override+"\n")
			require.Nil(t, cfg)
			require.ErrorContains(t, err, "schemas[0].sqlc.overrides."+tc.path)
		})
	}

	cfg, err := loadConfig(t, prefix+`        types:
          - db_type: TEXT
            go_type: &custom {import: example.org/foo/v2, package: foo, type: Value, slice: true, pointer: true}
          - {db_type: INT, go_type: int64}
        columns:
          - {column: users.id, go_struct_tag: 'json:"uid"'}
          - {column: users.item, go_type: *custom}
          - {column: users.data, go_type: {type: 'map[string]time.Time'}}
          - {column: users.uid, go_type: github.com/google/uuid.UUID}
          - {column: users.optional, go_type: {import: database/sql, type: 'Null[int64]'}}
          - {column: users.other, go_type: 'database/sql.Null[float64]'}
`)
	require.NoError(t, err)
	o := cfg.Schemas[0].Sqlc.Overrides
	require.Nil(t, o.Columns[0].GoType)
	require.Equal(t, o.Types[0].GoType, o.Columns[1].GoType)
	require.Equal(t, "int64", o.Types[1].GoType)
}

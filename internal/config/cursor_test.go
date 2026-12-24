package config_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestCursorYAML(t *testing.T) {
	cfg, err := loadConfig(t, `version: "2"
schemas:
- defaults:
    crud:
      methods:
        find: {cursor: &page {columns: &cols [created_at, id], direction: ASC}}
  tables:
    posts: {crud: {methods: {find: {}}}}
    articles: {crud: {methods: {find: {cursor: *page}}}}
    comments: {crud: {methods: {find: {cursor: {columns: *cols}}}}}
`)
	require.NoError(t, err)
	raw, err := yaml.Marshal(cfg)
	require.NoError(t, err)
	cfg, err = loadConfig(t, string(raw))
	require.NoError(t, err)
	for _, name := range []string{"posts", "articles", "comments"} {
		c := cfg.Schemas[0].Tables[name].Crud.Methods["find"].Cursor
		require.NotNil(t, c)
		require.Equal(t, []string{"created_at", "id"}, c.Columns)
		if name == "comments" {
			require.Empty(t, c.Direction)
		} else {
			require.Equal(t, "ASC", c.Direction)
		}
	}
}

func TestCursorInvalidYAML(t *testing.T) {
	for _, tc := range []struct{ method, want string }{
		{"get: {cursor: {columns: [id]}}", "only valid on find"},
		{"find: {cursor: null}", "cursor.columns"},
		{"find: {cursor: {}}", "cursor.columns"},
		{"find: {cursor: {columns: []}}", "cursor.columns"},
		{"find: {cursor: {columns: [id, null]}}", "columns[1]"},
		{"find: {cursor: {columns: [1, id]}}", "columns[0]"},
		{"find: {cursor: {columns: [' ', id]}}", "columns[0]"},
		{"find: {cursor: {columns: [id], direction: null}}", "cursor.direction"},
		{"find: {cursor: {columns: [id], direction: 'ASC,DESC'}}", "cursor.direction"},
		{"find: {cursor: {columns: [id], directon: ASC}}", "cursor.directon"},
		{"find: {cursor: {columns: [id]}, offset: true}", "find.offset"},
	} {
		for _, src := range []string{"defaults: ", "tables: {items: "} {
			body := src + "{crud: {methods: {" + tc.method + "}}}"
			if src != "defaults: " {
				body += "}"
			}
			_, err := loadConfig(t, "version: 2\nschemas: [{"+body+"}]")
			require.ErrorContains(t, err, tc.want, body)
		}
	}
}

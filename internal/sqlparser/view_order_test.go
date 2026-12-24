package sqlparser

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/codegen/models"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

func viewColumnNames(view *catalog.View) []string {
	names := make([]string, 0, len(view.Columns))
	for _, c := range view.Columns {
		names = append(names, c.Name)
	}
	return names
}

func TestJoinedViewOrder(t *testing.T) {
	const sql = `
CREATE TABLE unrelated (second_field TEXT);
CREATE TABLE alpha (second_field INTEGER NOT NULL);
CREATE TABLE zeta (first_field TEXT NOT NULL, description TEXT);
CREATE VIEW totals AS SELECT * FROM zeta AS z CROSS JOIN alpha AS a;
CREATE VIEW mixed AS SELECT a.second_field AS head, z.*, a.*, z.description AS tail FROM zeta z JOIN alpha a ON a.second_field > 0;
CREATE VIEW nested AS SELECT * FROM totals;
CREATE VIEW explicit_names(one,two,three,four) AS SELECT z.*, a.second_field, z.description FROM zeta z CROSS JOIN alpha a;
CREATE VIEW repeated(one,two,three,four) AS SELECT * FROM zeta z CROSS JOIN zeta a;
CREATE VIEW ordered AS SELECT a.*, z.* FROM zeta z, alpha a;
CREATE VIEW renamed AS SELECT second_field AS value_col FROM alpha;
`
	for _, engine := range []string{"postgresql", "mysql", "sqlite"} {
		t.Run(engine, func(t *testing.T) {
			path := writeTemp(t, sql)
			parser, err := NewParser(engine)
			require.NoError(t, err)
			cfg := &config.SchemaConfig{Engine: engine, Models: &config.ModelsConfig{PackageName: "models", SqlPackage: "database/sql"}}
			var previous []byte
			for i := range 32 {
				cat, err := parser.ParseSchema([]string{path})
				require.NoError(t, err)
				schema := cat.Schemas[0]
				require.Len(t, schema.Views, 7)
				want := []string{"first_field", "description", "second_field"}
				require.Equal(t, want, viewColumnNames(schema.Views[0]))
				require.Equal(t, []string{"head", "first_field", "description", "second_field", "tail"}, viewColumnNames(schema.Views[1]))
				require.Equal(t, want, viewColumnNames(schema.Views[2]))
				require.Equal(t, []string{"one", "two", "three", "four"}, viewColumnNames(schema.Views[3]))
				require.Equal(t, []string{"one", "two", "three", "four"}, viewColumnNames(schema.Views[4]))
				require.Equal(t, []string{"second_field", "first_field", "description"}, viewColumnNames(schema.Views[5]))
				for _, col := range []*catalog.Column{schema.Views[0].Columns[2], schema.Views[1].Columns[0], schema.Views[2].Columns[2], schema.Views[3].Columns[2], schema.Views[6].Columns[0]} {
					require.Equal(t, schema.Tables[1].Columns[0].Type, col.Type)
					require.True(t, col.NotNull)
				}
				out, err := models.Generate(cfg, cat)
				require.NoError(t, err)
				if i == 0 {
					require.Regexp(t, `type Total struct \{\s*FirstField[^\n]*\s*Description[^\n]*\s*SecondField`, string(out))
				} else {
					require.Equal(t, string(previous), string(out))
				}
				previous = out
			}
		})
	}
}

func TestJoinedViewRepeatedStar(t *testing.T) {
	const sql = `CREATE TABLE alpha(second_field INTEGER); CREATE TABLE zeta(first_field TEXT);
CREATE VIEW totals AS SELECT * FROM zeta z CROSS JOIN alpha a;`
	for _, engine := range []string{"postgresql", "mysql", "sqlite"} {
		t.Run(engine, func(t *testing.T) {
			parser, err := NewParser(engine)
			require.NoError(t, err)
			path := writeTemp(t, sql)
			for range 64 {
				cat, err := parser.ParseSchema([]string{path})
				require.NoError(t, err)
				require.Equal(t, []string{"first_field", "second_field"}, viewColumnNames(cat.Schemas[0].Views[0]))
			}
		})
	}
}

func TestJoinedViewCommonColumns(t *testing.T) {
	const sql = `
CREATE TABLE zeta(first_field TEXT NOT NULL, key_a INTEGER NOT NULL, key_b TEXT);
CREATE TABLE alpha(second_field INTEGER NOT NULL, key_b TEXT, key_a INTEGER NOT NULL);
CREATE VIEW combined AS SELECT * FROM zeta z LEFT JOIN alpha a USING (key_b, key_a);
CREATE VIEW matched AS SELECT * FROM zeta z NATURAL JOIN alpha a;
CREATE VIEW specific AS SELECT a.*, z.first_field FROM zeta z LEFT JOIN alpha a USING (key_b, key_a);
`
	for _, engine := range []string{"postgresql", "mysql", "sqlite"} {
		t.Run(engine, func(t *testing.T) {
			parser, err := NewParser(engine)
			require.NoError(t, err)
			cat, err := parser.ParseSchema([]string{writeTemp(t, sql)})
			require.NoError(t, err)
			schema := cat.Schemas[0]
			require.Len(t, schema.Views, 3)
			want := []string{"key_a", "key_b", "first_field", "second_field"}
			if engine == "sqlite" {
				want = []string{"first_field", "key_a", "key_b", "second_field"}
			}
			require.Equal(t, want, viewColumnNames(schema.Views[1]))
			if engine == "postgresql" {
				want = []string{"key_b", "key_a", "first_field", "second_field"}
			}
			require.Equal(t, want, viewColumnNames(schema.Views[0]))
			require.Equal(t, []string{"second_field", "key_b", "key_a", "first_field"}, viewColumnNames(schema.Views[2]))
			require.False(t, schema.Views[0].Columns[3].NotNull)
			require.False(t, schema.Views[2].Columns[0].NotNull)
			require.True(t, schema.Views[1].Columns[3].NotNull)
			require.True(t, schema.Tables[1].Columns[0].NotNull)
		})
	}
}

func TestJoinedViewSchema(t *testing.T) {
	const sql = `
CREATE TABLE zeta.items(first_field TEXT);
CREATE TABLE alpha.items(second_field INTEGER);
CREATE VIEW zeta.mixed AS SELECT zeta.items.*, alpha.items.second_field AS other_field FROM zeta.items CROSS JOIN alpha.items;
`
	for _, engine := range []string{"postgresql", "mysql"} {
		t.Run(engine, func(t *testing.T) {
			parser, err := NewParser(engine)
			require.NoError(t, err)
			cat, err := parser.ParseSchema([]string{writeTemp(t, sql)})
			require.NoError(t, err)
			require.Len(t, cat.Schemas[1].Views, 1)
			view := cat.Schemas[1].Views[0]
			require.Equal(t, []string{"first_field", "other_field"}, viewColumnNames(view))
			require.Equal(t, cat.FindTable("alpha.items").Columns[0].Type, view.Columns[1].Type)
		})
	}
}

func TestPostgresViewJoinAlias(t *testing.T) {
	const sql = `
CREATE TABLE zeta (a TEXT[] NOT NULL);
CREATE TABLE alpha (b INTEGER);
CREATE VIEW combined AS SELECT j.*, (SELECT j.one) AS other FROM (zeta CROSS JOIN alpha) AS j(one, two);
`
	cat, err := newPostgresParser().ParseSchema([]string{writeTemp(t, sql)})
	require.NoError(t, err)
	view := cat.Schemas[0].Views[0]
	require.Equal(t, []string{"one", "two", "other"}, viewColumnNames(view))
	require.Equal(t, "a", cat.Schemas[0].Tables[0].Columns[0].Name)
	for _, col := range []*catalog.Column{view.Columns[0], view.Columns[2]} {
		require.True(t, col.IsArray)
		require.Equal(t, 1, col.ArrayDims)
		require.Equal(t, "text", col.Type)
	}
}

const nestedJoinSchema = `
CREATE TABLE xx (x INT NOT NULL);
CREATE TABLE aa (id INT NOT NULL, a TEXT NOT NULL);
CREATE TABLE bb (id BIGINT NOT NULL, b TEXT NOT NULL);
`

func TestJoinedViewHiddenAlias(t *testing.T) {
	const sql = nestedJoinSchema + `
CREATE VIEW v AS SELECT d.*, j.a FROM xx d CROSS JOIN (aa d CROSS JOIN bb) AS j;`
	cat, err := newPostgresParser().ParseSchema([]string{writeTemp(t, sql)})
	require.NoError(t, err)
	require.Equal(t, []string{"x", "a"}, viewColumnNames(cat.Schemas[0].Views[0]))
}

func TestJoinedViewNestedNulls(t *testing.T) {
	const sql = nestedJoinSchema + `
CREATE VIEW v AS SELECT b.*, x.x FROM xx x LEFT JOIN (aa a JOIN bb b USING(id)) ON TRUE;`
	for _, engine := range []string{"postgresql", "mysql", "sqlite"} {
		t.Run(engine, func(t *testing.T) {
			parser, err := NewParser(engine)
			require.NoError(t, err)
			cat, err := parser.ParseSchema([]string{writeTemp(t, sql)})
			require.NoError(t, err)
			v := cat.Schemas[0].Views[0]
			require.Equal(t, []string{"id", "b", "x"}, viewColumnNames(v))
			require.False(t, v.Columns[0].NotNull)
			require.False(t, v.Columns[1].NotNull)
			require.True(t, v.Columns[2].NotNull)
			require.True(t, cat.FindTable("bb").Columns[0].NotNull)
		})
	}
}

func TestJoinedViewSQLiteRight(t *testing.T) {
	const sql = `
CREATE TABLE aa ("iD" INT NOT NULL, a TEXT NOT NULL);
CREATE TABLE bb ("ID" BIGINT NOT NULL, b TEXT NOT NULL);
CREATE VIEW v AS SELECT * FROM aa RIGHT JOIN bb USING(id);
CREATE VIEW merged AS SELECT * FROM aa FULL JOIN bb USING(id);`
	parser, err := NewParser("sqlite")
	require.NoError(t, err)
	cat, err := parser.ParseSchema([]string{writeTemp(t, sql)})
	require.NoError(t, err)
	v := cat.Schemas[0].Views[0]
	require.Equal(t, []string{"iD", "a", "b"}, viewColumnNames(v))
	require.Equal(t, "any", cat.Schemas[0].Views[1].Columns[0].Type)
	require.Equal(t, cat.FindTable("bb").Columns[0].Type, v.Columns[0].Type)
	require.True(t, v.Columns[0].NotNull)
	require.False(t, v.Columns[1].NotNull)
	require.True(t, v.Columns[2].NotNull)
}

func TestJoinedViewMySQLCase(t *testing.T) {
	const sql = `
CREATE TABLE Items (a TEXT);
CREATE TABLE items (b INT);
CREATE VIEW v AS SELECT * FROM Items CROSS JOIN items;`
	cat, err := newMysqlParser().ParseSchema([]string{writeTemp(t, sql)})
	require.NoError(t, err)
	require.Equal(t, []string{"a", "b"}, viewColumnNames(cat.Schemas[0].Views[0]))
}

package catalog_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

func TestRenameColumnKeepsCrossSchemaReferencesSeparate(t *testing.T) {
	target := &catalog.Column{Name: "id", Type: "BIGINT", IsUnsigned: true, IsPrimary: true}
	users := &catalog.Table{
		Name: "users", Schema: "app",
		Columns:    []*catalog.Column{{Name: "tenant"}, target, {Name: "ID"}},
		PrimaryKey: &catalog.PrimaryKey{Columns: []string{"tenant", "id"}},
		Indexes:    []*catalog.Index{{Columns: []string{"id", "ID", "id"}, Expressions: map[int]bool{2: true}}},
	}
	linked := &catalog.ForeignKey{Columns: []string{"tenant", "id"}, RefSchema: "app", RefTable: "users", RefColumns: []string{"tenant", "id"}}
	local := &catalog.ForeignKey{Columns: []string{"id"}, RefTable: "users", RefColumns: []string{"id"}}
	cat := &catalog.Catalog{Schemas: []*catalog.Schema{
		{Name: "app", Tables: []*catalog.Table{users}},
		{Name: "other", Tables: []*catalog.Table{{Name: "users", Schema: "other", ForeignKeys: []*catalog.ForeignKey{linked, local}}}},
	}}
	exact := func(a, b string) bool { return a == b }
	col, err := cat.RenameColumn(users, "id", "user_id", exact)
	require.NoError(t, err)
	require.Same(t, target, col)
	require.Same(t, target, users.Columns[1])
	require.Equal(t, "user_id", target.Name)
	require.Equal(t, []string{"tenant", "user_id"}, users.PrimaryKey.Columns)
	require.Equal(t, []string{"user_id", "ID", "id"}, users.Indexes[0].Columns)
	require.Equal(t, []string{"tenant", "id"}, linked.Columns)
	require.Equal(t, []string{"tenant", "user_id"}, linked.RefColumns)
	require.Equal(t, []string{"id"}, local.RefColumns)
}

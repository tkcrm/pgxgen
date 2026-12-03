package catalog_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

func TestCatalogFindTable(t *testing.T) {
	cat := &catalog.Catalog{
		DefaultSchema: "public",
		Schemas: []*catalog.Schema{
			{Name: "public", Tables: []*catalog.Table{{Name: "users", Schema: "public"}}},
			{Name: "iam", Tables: []*catalog.Table{{Name: "users", Schema: "iam"}, {Name: "roles", Schema: "iam"}}},
		},
	}

	tests := []struct {
		name       string
		key        string
		wantSchema string
	}{
		{name: "bare name finds first schema", key: "users", wantSchema: "public"},
		{name: "bare name in non-default schema", key: "roles", wantSchema: "iam"},
		{name: "qualified name picks its schema", key: "iam.users", wantSchema: "iam"},
		{name: "qualified public name", key: "public.users", wantSchema: "public"},
		{name: "wrong schema", key: "public.roles"},
		{name: "unknown schema", key: "billing.users"},
		{name: "unknown table", key: "accounts"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := cat.FindTable(tt.key)
			if tt.wantSchema == "" {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, tt.wantSchema, got.Schema)
		})
	}
}

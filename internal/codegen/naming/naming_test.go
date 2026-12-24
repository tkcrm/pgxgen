package naming

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIdentifier(t *testing.T) {
	tests := map[string]string{
		"id":               "ID",
		"user_id":          "UserID",
		"note_id":          "NoteID",
		"created_at":       "CreatedAt",
		"full_name":        "FullName",
		"website_url":      "WebsiteUrl",
		"http_status":      "HttpStatus",
		"is_active":        "IsActive",
		"uuid":             "Uuid",
		"json_data":        "JsonData",
		"html_body":        "HtmlBody",
		"api_key":          "ApiKey",
		"workspace_id":     "WorkspaceID",
		"todo_status":      "TodoStatus",
		"role_ids":         "RoleIds",
		"identity":         "Identity",
		"idempotency_key":  "IdempotencyKey",
		"token_identifier": "TokenIdentifier",
		"shop.name":        "ShopName",
		"42_items":         "_42Items",
		"étiquette":        "Étiquette",
		"foo--bar__baz":    "FooBarBaz",
		"mixedCase":        "MixedCase",
		"___":              "",
	}
	for input, expected := range tests {
		t.Run(input, func(t *testing.T) {
			assert.Equal(t, expected, Identifier(input))
		})
	}
}

func TestSingular(t *testing.T) {
	for _, tt := range []struct{ table, name string }{
		{"campus", "campus"}, {"meta", "meta"}, {"metadata", "metadata"},
		{"calories", "calorie"}, {"waves", "wave"}, {"orders", "order"}, {"categories", "category"}, {"people", "person"},
	} {
		t.Run(tt.table, func(t *testing.T) {
			assert.Equal(t, tt.name, Singular(tt.table))
		})
	}
}

func TestQualified(t *testing.T) {
	tests := []struct {
		name, schema, defaultSchema, want string
	}{
		{"users", "public", "public", "users"},
		{"users", "", "public", "users"},
		{"orders", "shop", "public", "shop_orders"},
		{"items", "main", "main", "items"},
		{"items", "other", "main", "other_items"},
	}
	for _, tt := range tests {
		got := Qualified(tt.name, tt.schema, tt.defaultSchema)
		if got != tt.want {
			t.Errorf("Qualified(%q, %q, %q) = %q, want %q", tt.name, tt.schema, tt.defaultSchema, got, tt.want)
		}
	}
}

func TestEnumValues(t *testing.T) {
	renames := Renames{"order_status": "State", "order_status_in_progress": "Processing"}
	assert.Equal(t, []string{
		"Processing", "OrderStatusValue1", "OrderStatusValue2", "OrderStatusValue3", "OrderStatus42", "OrderStatusUserID",
	}, renames.EnumValues("order_status", []string{"in-progress", "in/progress", "", "---", "42", "user:id"}))
}

func TestExportedNames(t *testing.T) {
	scope := make(Scope)
	for _, name := range []string{"_", "type", "has space", "user", "_42Items"} {
		assert.Error(t, scope.DeclareExported(name, "users"))
	}
	renames := Renames{"42_items": "Items"}
	assert.NoError(t, scope.DeclareExported(renames.Resolve("42_items"), "42_items"))
	assert.ErrorContains(t, scope.DeclareExported("Items", "items"), "42_items")
}

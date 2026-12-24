package crud

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/sqlfmt/lexer"
)

// Resolve the explicit list to schema spellings before validating duplicates,
// comparing write options or quoting identifiers. The scalar setting retains
// its original UPDATE and WHERE behavior.
func (id identifiers) primaryColumns(t config.TableConfig) ([]string, error) {
	if t.PrimaryColumns == nil {
		return nil, nil
	}
	if t.PrimaryColumn != "" {
		return nil, errors.New("set only one of primary_column and primary_columns")
	}
	if len(t.PrimaryColumns) == 0 {
		return nil, errors.New("primary_columns must be a non-empty list")
	}
	keys := make([]string, 0, len(t.PrimaryColumns))
	for i, col := range t.PrimaryColumns {
		name := id.column(col)
		switch {
		case strings.TrimSpace(name) == "":
			return nil, fmt.Errorf("primary_columns[%d] cannot be blank", i)
		case !slices.Contains(id.columns, name):
			return nil, fmt.Errorf("primary_columns[%d] %q not found", i, col)
		case slices.Contains(keys, name):
			return nil, fmt.Errorf("primary_columns[%d] duplicate column %q", i, col)
		case t.SoftDelete != nil && id.column(t.SoftDelete.Column) == name:
			return nil, fmt.Errorf("soft_delete.column %q cannot be in primary_columns", name)
		}
		keys = append(keys, name)
	}
	return keys, nil
}

// A second automatic equality on the same key adds no constraint. Keep all
// other user filters and leave inherited method settings unchanged.
func (id identifiers) additionalFilters(where map[string]config.WhereParamConfig, keys []string) map[string]config.WhereParamConfig {
	result := maps.Clone(where)
	for name, param := range result {
		if param.Value != "" || (param.Operator != "" && param.Operator != "=") {
			continue
		}
		ref := id.referenceParts(id.referenceName(name))
		if len(ref) > 0 && id.checkReference(name, ref) == nil && slices.Contains(keys, ref[len(ref)-1]) {
			delete(result, name)
		}
	}
	return result
}

// A value for another column must not append a second assignment to SET.
// This only checks expression boundaries. SQL fragments remain trusted input.
func (id identifiers) validateUpdateValues(keys, columns []string, values map[string]string) error {
	for _, key := range keys {
		if _, ok := values[key]; ok {
			return fmt.Errorf("column_values.%s cannot update a primary_columns key", key)
		}
	}
	for _, col := range columns {
		value := values[col]
		if !strings.ContainsAny(value, ",;") {
			continue
		}
		depth := 0
		err := lexer.Walk(value, lexer.Dialect(id.dialect), func(kind lexer.TokenType, _, _ int) error {
			switch kind {
			case lexer.STARTPARENTHESIS, lexer.STARTBRACKET:
				depth++
			case lexer.ENDPARENTHESIS, lexer.ENDBRACKET:
				depth--
			case lexer.COMMA:
				if depth > 0 {
					return nil
				}
				fallthrough
			case lexer.SEMICOLON:
				return errors.New("expected a single SQL expression")
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("column_values.%s: %w", col, err)
		}
	}
	return nil
}

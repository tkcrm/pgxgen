package crud

import (
	"regexp"
	"slices"
	"strings"
)

var simpleReference = regexp.MustCompile(`^[\pL_][\pL\pN_$]*$`)

// ColumnReference splits a structured column reference into SQL identifiers.
// An exact catalog match wins even for names containing dots or punctuation.
// SQL expressions and literal values have no identifier components.
func ColumnReference(value string, columns []string) []string {
	if slices.Contains(columns, value) {
		return []string{value}
	}
	switch strings.ToUpper(value) {
	case "CURRENT_DATE", "CURRENT_TIME", "CURRENT_TIMESTAMP", "CURRENT_USER", "CURRENT_ROLE", "CURRENT_CATALOG", "CURRENT_SCHEMA",
		"LOCALTIME", "LOCALTIMESTAMP", "SESSION_USER", "SYSTEM_USER", "USER", "TRUE", "FALSE", "NULL", "DEFAULT":
		return nil
	}
	parts := strings.Split(value, ".")
	if len(parts) > 3 {
		return nil
	}
	for i, part := range parts {
		if !simpleReference.MatchString(part) && (i != len(parts)-1 || !slices.Contains(columns, part)) {
			return nil
		}
	}
	return parts
}

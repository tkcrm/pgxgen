// Package pgtypes resolves PostgreSQL type names using Oliphant's catalog.
package pgtypes

import (
	"strings"

	pg "github.com/sqlc-dev/oliphant"
)

// IsBuiltin reports whether pg_catalog already contains the exact name.
// Oliphant's SQL parser exposes syntax only. Its PL/pgSQL parser resolves
// DECLARE types against the bundled pg_type data, without a database.
// All built-in names in this catalog are lowercase ASCII identifiers.
func IsBuiltin(name string) bool {
	if name == "" || len(name) > 63 {
		return false
	}
	for _, r := range name {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' {
			continue
		}
		return false
	}
	_, err := pg.ParsePlPgSqlToJSON(`DO 'DECLARE x pg_catalog."` + name + `"; BEGIN NULL; END'`)
	// Pseudo-types exist, though PL/pgSQL disallows them for variables.
	return err == nil || strings.HasPrefix(err.Error(), `variable "x" has pseudo-type `)
}

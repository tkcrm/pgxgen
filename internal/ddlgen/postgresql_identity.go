package ddlgen

import (
	"fmt"
	"strings"

	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

func postgresIdentity(id *catalog.Identity) string {
	mode := "BY DEFAULT"
	if id.Always {
		mode = "ALWAYS"
	}
	clause := "GENERATED " + mode + " AS IDENTITY"
	var options []string
	if len(id.SequenceName) > 0 {
		parts := make([]string, len(id.SequenceName))
		for i, name := range id.SequenceName {
			parts[i] = pgQuoteIdent(name)
		}
		options = append(options, "SEQUENCE NAME "+strings.Join(parts, "."))
	}
	options = append(options, id.Options...)
	if len(options) > 0 {
		clause += " (" + strings.Join(options, " ") + ")"
	}
	return clause
}

func (g *postgresGenerator) writeIdentityChanges(buf *strings.Builder, table *catalog.Table) {
	for _, col := range table.Columns {
		if col.SerialType != "" {
			// CREATE ... serial installs the sequence and NOT NULL. Replay
			// later changes without losing the database-assigned default.
			target := g.qualified(table.Schema, table.Name)
			if col.FullType != col.SerialType {
				fmt.Fprintf(buf, "ALTER TABLE %s ALTER COLUMN %s TYPE %s;\n\n", target, pgQuoteIdent(col.Name), col.FullType)
			}
			if !col.NotNull {
				fmt.Fprintf(buf, "ALTER TABLE %s ALTER COLUMN %s DROP NOT NULL;\n\n", target, pgQuoteIdent(col.Name))
			}
		}
		if col.Identity == nil {
			continue
		}
		for _, change := range col.Identity.Changes {
			fmt.Fprintf(buf, "ALTER TABLE %s ALTER COLUMN %s %s;\n\n", g.qualified(table.Schema, table.Name), pgQuoteIdent(col.Name), change)
		}
	}
}

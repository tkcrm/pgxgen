package ddlgen

import (
	"fmt"
	"strings"

	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

// Generator converts a Catalog to consolidated DDL SQL text.
type Generator interface {
	Generate(cat *catalog.Catalog) (string, error)
}

// New creates a DDL generator for the given database engine.
func New(engine string) (Generator, error) {
	switch engine {
	case "postgresql":
		return &postgresGenerator{}, nil
	case "sqlite":
		return &sqliteGenerator{}, nil
	default:
		return nil, fmt.Errorf("ddlgen: unsupported engine %q", engine)
	}
}

func writeForeignKeyActions(sb *strings.Builder, fk *catalog.ForeignKey) {
	if fk.OnDelete != "" && fk.OnDelete != "NO ACTION" {
		sb.WriteString(" ON DELETE ")
		sb.WriteString(fk.OnDelete)
	}
	if fk.OnUpdate != "" && fk.OnUpdate != "NO ACTION" {
		sb.WriteString(" ON UPDATE ")
		sb.WriteString(fk.OnUpdate)
	}
}

func generatedClause(column *catalog.GeneratedColumn) string {
	kind := "VIRTUAL"
	if column.Stored {
		kind = "STORED"
	}
	return "GENERATED ALWAYS AS (" + column.Expression + ") " + kind
}

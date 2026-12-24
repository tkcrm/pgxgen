package ddlgen

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

type sqliteGenerator struct{}

func (g *sqliteGenerator) Generate(cat *catalog.Catalog) (string, error) {
	var buf strings.Builder

	for _, schema := range cat.Schemas {
		tables := topologicalSort(schema.Tables)
		for _, table := range tables {
			g.writeTable(&buf, table)
			g.writeIndexes(&buf, table)
		}

		for _, view := range schema.Views {
			g.writeView(&buf, view)
		}
	}

	return strings.TrimRight(buf.String(), "\n") + "\n", nil
}

func (g *sqliteGenerator) writeView(buf *strings.Builder, view *catalog.View) {
	fmt.Fprintf(buf, "CREATE VIEW %s", pgQuoteIdent(view.Name))
	if len(view.ExplicitColumns) > 0 {
		fmt.Fprintf(buf, " (%s)", joinQuoted(view.ExplicitColumns))
	}
	fmt.Fprintf(buf, " AS\n%s;\n\n", view.Query)
}

func (g *sqliteGenerator) writeTable(buf *strings.Builder, table *catalog.Table) {
	fmt.Fprintf(buf, "CREATE TABLE %s (\n", pgQuoteIdent(table.Name))

	var lines []string

	for _, col := range table.Columns {
		lines = append(lines, g.columnLine(col, table))
	}

	// Table-level PRIMARY KEY (composite)
	if table.PrimaryKey != nil && len(table.PrimaryKey.Columns) > 1 {
		line := fmt.Sprintf("    PRIMARY KEY (%s)", joinQuoted(table.PrimaryKey.Columns))
		if table.PrimaryKey.Name != "" {
			line = fmt.Sprintf("    CONSTRAINT %s PRIMARY KEY (%s)", pgQuoteIdent(table.PrimaryKey.Name), joinQuoted(table.PrimaryKey.Columns))
		}
		lines = append(lines, line)
	}

	// UNIQUE constraints
	for _, u := range table.Uniques {
		line := fmt.Sprintf("    UNIQUE (%s)", joinQuoted(u.Columns))
		if u.Name != "" {
			line = fmt.Sprintf("    CONSTRAINT %s UNIQUE (%s)", pgQuoteIdent(u.Name), joinQuoted(u.Columns))
		}
		lines = append(lines, line)
	}

	// FOREIGN KEY constraints (table-level: multi-column or named)
	for _, fk := range table.ForeignKeys {
		if fk.SQLiteOwner == nil && (len(fk.Columns) > 1 || fk.Name != "") {
			lines = append(lines, g.fkConstraintLine(fk))
		}
	}

	// CHECK constraints
	for _, c := range table.Checks {
		if c.SQLiteOwner == nil {
			lines = append(lines, "    "+sqliteCheck(c))
		}
	}

	for i, line := range lines {
		buf.WriteString(line)
		if i < len(lines)-1 {
			buf.WriteString(",")
		}
		buf.WriteString("\n")
	}

	buf.WriteString(")")
	var options []string
	if table.WithoutRowID {
		options = append(options, "WITHOUT ROWID")
	}
	if table.Strict {
		options = append(options, "STRICT")
	}
	if len(options) > 0 {
		buf.WriteByte(' ')
		buf.WriteString(strings.Join(options, ", "))
	}
	buf.WriteString(";\n\n")
}

func sqliteCheck(c *catalog.CheckConstraint) string {
	check := "CHECK (" + c.Expression + ")"
	if c.Name != "" {
		return "CONSTRAINT " + pgQuoteIdent(c.Name) + " " + check
	}
	return check
}

func (g *sqliteGenerator) columnLine(col *catalog.Column, table *catalog.Table) string {
	var parts []string
	parts = append(parts, "    "+pgQuoteIdent(col.Name))

	if !col.SQLiteUntyped {
		parts = append(parts, cmp.Or(col.FullType, col.Type))
	}

	if col.Generated != nil {
		parts = append(parts, generatedClause(col.Generated))
	}
	if !col.IsNullable() {
		parts = append(parts, "NOT NULL")
	}

	// Inline PRIMARY KEY for single-column PK
	if col.IsPrimary && table.PrimaryKey != nil && len(table.PrimaryKey.Columns) == 1 {
		parts = append(parts, "PRIMARY KEY")
		if col.PrimaryKeyDesc {
			parts = append(parts, "DESC")
		}
		if col.AutoIncrement {
			parts = append(parts, "AUTOINCREMENT")
		}
	}

	if col.Default != "" {
		parts = append(parts, "DEFAULT "+col.Default)
	}

	// Keep inline constraints on their owner so a subsequent DROP COLUMN
	// on this consolidated schema removes them as well.
	for _, c := range table.Checks {
		if c.SQLiteOwner == col {
			parts = append(parts, sqliteCheck(c))
		}
	}
	for _, fk := range table.ForeignKeys {
		if fk.SQLiteOwner == col || len(fk.Columns) == 1 && fk.Columns[0] == col.Name && fk.Name == "" {
			var ref strings.Builder
			if fk.Name != "" {
				fmt.Fprintf(&ref, "CONSTRAINT %s ", pgQuoteIdent(fk.Name))
			}
			ref.WriteString("REFERENCES ")
			ref.WriteString(pgQuoteIdent(fk.RefTable))
			if len(fk.RefColumns) > 0 {
				fmt.Fprintf(&ref, "(%s)", joinQuoted(fk.RefColumns))
			}
			writeForeignKeyActions(&ref, fk)
			parts = append(parts, ref.String())
		}
	}

	return strings.Join(parts, " ")
}

func (g *sqliteGenerator) fkConstraintLine(fk *catalog.ForeignKey) string {
	var sb strings.Builder
	sb.WriteString("    ")
	if fk.Name != "" {
		fmt.Fprintf(&sb, "CONSTRAINT %s ", pgQuoteIdent(fk.Name))
	}
	fmt.Fprintf(&sb, "FOREIGN KEY (%s) REFERENCES %s", joinQuoted(fk.Columns), pgQuoteIdent(fk.RefTable))
	if len(fk.RefColumns) > 0 {
		fmt.Fprintf(&sb, "(%s)", joinQuoted(fk.RefColumns))
	}
	writeForeignKeyActions(&sb, fk)
	return sb.String()
}

func (g *sqliteGenerator) writeIndexes(buf *strings.Builder, table *catalog.Table) {
	for _, idx := range table.Indexes {
		if idx.IsUnique {
			buf.WriteString("CREATE UNIQUE INDEX ")
		} else {
			buf.WriteString("CREATE INDEX ")
		}
		if idx.IfNotExists {
			buf.WriteString("IF NOT EXISTS ")
		}
		fmt.Fprintf(buf, "%s ON %s(", pgQuoteIdent(idx.Name), pgQuoteIdent(table.Name))
		for i, col := range idx.Columns {
			if i != 0 {
				buf.WriteString(", ")
			}
			if !idx.Expressions[i] {
				col = pgQuoteIdent(col)
			}
			buf.WriteString(col)
			buf.WriteString(idx.Modifiers[i])
		}
		buf.WriteByte(')')
		if idx.Where != "" {
			fmt.Fprintf(buf, " WHERE %s", idx.Where)
		}
		buf.WriteString(";\n")
	}
	if len(table.Indexes) > 0 {
		buf.WriteString("\n")
	}
}

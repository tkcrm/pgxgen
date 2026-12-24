package catalog

import (
	"cmp"
	"fmt"
)

// RenameColumn updates structured references without replacing the column or
// changing its position. The caller supplies the dialect's identifier comparison
// and handles SQL expressions (checks, partial indexes and expression indexes).
func (c *Catalog) RenameColumn(table *Table, oldName, newName string, equal func(string, string) bool) (*Column, error) {
	var target *Column
	for _, col := range table.Columns {
		if equal(col.Name, oldName) {
			target = col
		} else if equal(col.Name, newName) {
			return nil, fmt.Errorf("table %q already has column %q", table.Name, newName)
		}
	}
	if target == nil {
		return nil, fmt.Errorf("column %q not found in table %q", oldName, table.Name)
	}
	target.Name = newName
	rename := func(names []string) {
		for i, name := range names {
			if equal(name, oldName) {
				names[i] = newName
			}
		}
	}

	if table.PrimaryKey != nil {
		rename(table.PrimaryKey.Columns)
	}
	for _, unique := range table.Uniques {
		rename(unique.Columns)
	}
	for _, idx := range table.Indexes {
		for i, name := range idx.Columns {
			if !idx.Expressions[i] && equal(name, oldName) {
				idx.Columns[i] = newName
			}
		}
	}
	for _, fk := range table.ForeignKeys {
		rename(fk.Columns)
	}
	for _, fk := range c.referencesTo(table, equal) {
		rename(fk.RefColumns)
	}
	return target, nil
}

// RenameTable keeps incoming foreign keys resolvable by subsequent migrations.
func (c *Catalog) RenameTable(table *Table, newName string, equal func(string, string) bool) {
	for _, fk := range c.referencesTo(table, equal) {
		fk.RefTable = newName
	}
	table.Name = newName
}

func (c *Catalog) referencesTo(table *Table, equal func(string, string) bool) []*ForeignKey {
	var refs []*ForeignKey
	for _, schema := range c.Schemas {
		for _, other := range schema.Tables {
			for _, fk := range other.ForeignKeys {
				if equal(fk.RefTable, table.Name) && equal(cmp.Or(fk.RefSchema, schema.Name), table.Schema) {
					refs = append(refs, fk)
				}
			}
		}
	}
	return refs
}

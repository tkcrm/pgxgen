package sqlparser

import (
	"fmt"
	"slices"
	"strings"

	pcast "github.com/pingcap/tidb/pkg/parser/ast"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

// Resolve the effective key after all columns and constraints in the statement.
// Dropping a primary key leaves NOT NULL intact until the column is redefined.
func syncMySQLPrimaryKey(table *catalog.Table) {
	for _, col := range table.Columns {
		col.IsPrimary = table.PrimaryKey != nil && slices.Contains(table.PrimaryKey.Columns, col.Name)
		if col.IsPrimary {
			col.NotNull = true
		}
	}
}

func mysqlColumnKeys(table *catalog.Table, def *pcast.ColumnDef) {
	name := def.Name.String()
	for _, opt := range def.Options {
		switch opt.Tp {
		case pcast.ColumnOptionPrimaryKey:
			table.DeclarePrimaryKey(&catalog.PrimaryKey{Columns: []string{name}})
		case pcast.ColumnOptionUniqKey:
			table.Uniques = append(table.Uniques, &catalog.UniqueConstraint{Name: mysqlKeyName(table, "", def.Name.Name.O), Columns: []string{name}})
		}
	}
}

// Retain the structured column references used by Catalog.RenameColumn.
// SQL expressions are not column identifiers.
func mysqlKeyColumns(parts []*pcast.IndexPartSpecification) []string {
	var names []string
	for _, part := range parts {
		if part.Column != nil {
			names = append(names, part.Column.String())
		}
	}
	return names
}

// MySQL derives unnamed index names from the original first column and
// appends a suffix on collision. A column rename does not change this name.
func mysqlKeyName(table *catalog.Table, explicit, first string) string {
	if explicit != "" || first == "" {
		return explicit
	}
	name := first
	for i := 2; mysqlKeyExists(table, name) || strings.EqualFold(name, "PRIMARY"); i++ {
		name = fmt.Sprintf("%s_%d", first, i)
	}
	return name
}

func mysqlKeyExists(table *catalog.Table, name string) bool {
	return slices.ContainsFunc(table.Indexes, func(idx *catalog.Index) bool { return strings.EqualFold(idx.Name, name) }) ||
		slices.ContainsFunc(table.Uniques, func(key *catalog.UniqueConstraint) bool { return strings.EqualFold(key.Name, name) })
}

func mysqlConstraintName(table *catalog.Table, key *pcast.Constraint) string {
	if len(key.Keys) == 0 || key.Keys[0].Column == nil {
		return key.Name
	}
	return mysqlKeyName(table, key.Name, key.Keys[0].Column.Name.O)
}

func mysqlAddConstraint(table *catalog.Table, key *pcast.Constraint) {
	switch key.Tp {
	case pcast.ConstraintPrimaryKey:
		pk := &catalog.PrimaryKey{Name: key.Name, Columns: mysqlKeyColumns(key.Keys)}
		if len(pk.Columns) != len(key.Keys) {
			pk.Unresolved = "PRIMARY KEY contains a non-column part"
		}
		table.DeclarePrimaryKey(pk)
	case pcast.ConstraintUniq, pcast.ConstraintUniqIndex, pcast.ConstraintUniqKey:
		name := mysqlConstraintName(table, key)
		if !key.IfNotExists || !mysqlKeyExists(table, name) {
			table.Uniques = append(table.Uniques, &catalog.UniqueConstraint{Name: name, Columns: mysqlKeyColumns(key.Keys)})
		}
	case pcast.ConstraintKey, pcast.ConstraintIndex, pcast.ConstraintFulltext, pcast.ConstraintSpatial:
		mysqlAddIndex(table, mysqlConstraintName(table, key), key.Keys, false, key.IfNotExists)
	case pcast.ConstraintForeignKey:
		ref := key.Refer
		fk := &catalog.ForeignKey{
			Name:       key.Name,
			Columns:    mysqlKeyColumns(key.Keys),
			RefTable:   ref.Table.Name.String(),
			RefSchema:  ref.Table.Schema.String(),
			RefColumns: mysqlKeyColumns(ref.IndexPartSpecifications),
		}
		if ref.OnDelete != nil {
			fk.OnDelete = ref.OnDelete.ReferOpt.String()
		}
		if ref.OnUpdate != nil {
			fk.OnUpdate = ref.OnUpdate.ReferOpt.String()
		}
		table.ForeignKeys = append(table.ForeignKeys, fk)
	}
}

func mysqlAddIndex(table *catalog.Table, name string, parts []*pcast.IndexPartSpecification, unique, ifNotExists bool) {
	if ifNotExists && mysqlKeyExists(table, name) {
		return
	}
	table.Indexes = append(table.Indexes, &catalog.Index{
		Name:        name,
		Columns:     mysqlKeyColumns(parts),
		IsUnique:    unique,
		IfNotExists: ifNotExists,
	})
}

func mysqlDropIndex(table *catalog.Table, name string) {
	if strings.EqualFold(name, "PRIMARY") {
		table.PrimaryKey = nil
		syncMySQLPrimaryKey(table)
		return
	}
	table.Indexes = slices.DeleteFunc(table.Indexes, func(idx *catalog.Index) bool { return strings.EqualFold(idx.Name, name) })
	table.Uniques = slices.DeleteFunc(table.Uniques, func(key *catalog.UniqueConstraint) bool { return strings.EqualFold(key.Name, name) })
}

// MySQL removes a dropped column from each index before its name can be reused.
func mysqlDropColumnKeys(table *catalog.Table, name string) {
	remove := func(column string) bool { return column == name }
	if pk := table.PrimaryKey; pk != nil {
		pk.Columns = slices.DeleteFunc(pk.Columns, remove)
		if len(pk.Columns) == 0 {
			table.PrimaryKey = nil
		}
	}
	table.Indexes = slices.DeleteFunc(table.Indexes, func(idx *catalog.Index) bool {
		idx.Columns = slices.DeleteFunc(idx.Columns, remove)
		return len(idx.Columns) == 0
	})
	table.Uniques = slices.DeleteFunc(table.Uniques, func(key *catalog.UniqueConstraint) bool {
		key.Columns = slices.DeleteFunc(key.Columns, remove)
		return len(key.Columns) == 0
	})
}

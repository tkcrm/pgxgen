package sqlparser

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

	pg "github.com/sqlc-dev/oliphant"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
	"google.golang.org/protobuf/reflect/protopath"
	"google.golang.org/protobuf/reflect/protorange"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// PostgreSQL represents RENAME separately from the other ALTER TABLE commands.
func (p *postgresParser) handleRename(cat *catalog.Catalog, n *pg.RenameStmt) error {
	if n.GetRenameType() == pg.ObjectType_OBJECT_SCHEMA {
		p.invalidateSchemaKeys(cat, n.Subname, "ALTER SCHEMA RENAME")
		return nil
	}
	if n == nil || n.Relation == nil {
		return nil
	}
	schema := cmp.Or(n.Relation.Schemaname, cat.DefaultSchema)
	switch n.RenameType {
	case pg.ObjectType_OBJECT_SEQUENCE, pg.ObjectType_OBJECT_MATVIEW, pg.ObjectType_OBJECT_FOREIGN_TABLE:
		dropPostgresIndex(cat, schema, n.Relation.Relname)
		return nil
	case pg.ObjectType_OBJECT_INDEX:
		p.renameKeyIndex(cat, schema, n.Relation.Relname, n.Newname)
		return nil
	}
	table := p.findTable(cat, schema, n.Relation.Relname)
	if table == nil {
		return nil
	}

	// Oliphant has already folded unquoted identifiers to lower case.
	equal := func(a, b string) bool { return a == b }
	switch n.RenameType {
	case pg.ObjectType_OBJECT_TABCONSTRAINT:
		if p.primaryKeyMatches(table.PrimaryKey, n.Subname) {
			table.PrimaryKey.Name = n.Newname
		}
		for _, unique := range table.Uniques {
			if p.uniqueName(unique) == n.Subname {
				unique.Name = n.Newname
			}
		}
		return nil
	case pg.ObjectType_OBJECT_TABLE:
		cat.RenameTable(table, n.Newname, equal)
	case pg.ObjectType_OBJECT_COLUMN:
		if _, err := cat.RenameColumn(table, n.Subname, n.Newname, equal); err != nil {
			return err
		}
	default:
		return nil
	}
	for _, col := range table.Columns {
		if col.Generated != nil {
			if err := renamePostgresExpr(&col.Generated.Expression, n, table); err != nil {
				return fmt.Errorf("cannot safely rename in generated column %q: %w", col.Name, err)
			}
		}
	}
	for _, check := range table.Checks {
		if err := renamePostgresExpr(&check.Expression, n, table); err != nil {
			return fmt.Errorf("cannot safely rename in CHECK %q on %q: %w", check.Name, table.Name, err)
		}
	}
	for _, idx := range table.Indexes {
		for i := range idx.Columns {
			if idx.Expressions[i] {
				if err := renamePostgresExpr(&idx.Columns[i], n, table); err != nil {
					return fmt.Errorf("cannot safely rename in index %q: %w", idx.Name, err)
				}
			}
		}
		if idx.Where != "" {
			if err := renamePostgresExpr(&idx.Where, n, table); err != nil {
				return fmt.Errorf("cannot safely rename in predicate of index %q: %w", idx.Name, err)
			}
		}
	}
	return nil
}

func renamePostgresExpr(expr *string, n *pg.RenameStmt, table *catalog.Table) error {
	changed := false
	var ambiguous bool
	node, err := visitPostgresExpr(*expr, table.Schema, n.Relation.Relname, func(fields []*pg.Node) {
		last := len(fields) - 1
		if last == 0 && pgStringVal(fields[0]) == n.Relation.Relname {
			// A bare relation name denotes its whole row unless a column
			// shadows it. A rename must not introduce such shadowing.
			if n.RenameType == pg.ObjectType_OBJECT_TABLE {
				if slices.ContainsFunc(table.Columns, func(c *catalog.Column) bool { return c.Name == n.Relation.Relname }) {
					return
				}
				if slices.ContainsFunc(table.Columns, func(c *catalog.Column) bool { return c.Name == n.Newname }) {
					ambiguous = true
					return
				}
			} else if n.Newname == table.Name && n.Subname != n.Newname {
				ambiguous = true
				return
			}
		}
		if n.RenameType == pg.ObjectType_OBJECT_TABLE {
			if last > 0 {
				last--
			} else if pgStringVal(fields[0]) != n.Relation.Relname {
				return
			}
		} else if pgStringVal(fields[last]) != n.Subname {
			return
		}
		fields[last].GetString_().Sval = n.Newname
		changed = true
	})
	if err != nil {
		return err
	}
	if ambiguous {
		return errors.New("rename would shadow a whole-row reference")
	}
	if changed {
		sql := deparseExpr(node)
		if sql == "" {
			return errors.New("unsupported expression")
		}
		*expr = sql
	}
	return nil
}

// CHECK constraints, index expressions and predicates may refer only to the
// owning row. Function names, type names and literals are not ColumnRefs.
func visitPostgresExpr(expr, schema, table string, visit func([]*pg.Node)) (*pg.Node, error) {
	tree, err := pg.Parse("SELECT (" + expr + ")")
	if err != nil {
		return nil, err
	}
	if len(tree.Stmts) != 1 {
		return nil, errors.New("expected one expression")
	}
	targets := tree.Stmts[0].Stmt.GetSelectStmt().GetTargetList()
	if len(targets) != 1 {
		return nil, errors.New("expected one expression")
	}
	node := targets[0].GetResTarget().GetVal()
	if node == nil {
		return nil, errors.New("missing expression")
	}

	err = protorange.Range(node.ProtoReflect(), func(v protopath.Values) error {
		msg, ok := v.Index(-1).Value.Interface().(protoreflect.Message)
		if !ok {
			return nil
		}
		switch ref := msg.Interface().(type) {
		case *pg.SubLink:
			return errors.New("subquery has its own column scope")
		case *pg.ColumnRef:
			fields := ref.Fields
			last := len(fields) - 1
			if last < 0 || last > 2 || (last >= 1 && pgStringVal(fields[last-1]) != table) || (last == 2 && pgStringVal(fields[0]) != schema) {
				return fmt.Errorf("ambiguous column reference in %q", expr)
			}
			visit(fields)
			return protorange.Break
		}
		return nil
	})
	return node, err
}

func (p *postgresParser) dropPostgresColumn(cat *catalog.Catalog, table *catalog.Table, name string, cascade bool) error {
	column := slices.IndexFunc(table.Columns, func(c *catalog.Column) bool { return c.Name == name })
	if column < 0 {
		return nil
	}
	var visitErr error
	references := func(expr string) bool {
		if visitErr != nil {
			return false
		}
		found := false
		_, visitErr = visitPostgresExpr(expr, table.Schema, table.Name, func(fields []*pg.Node) {
			if pgStringVal(fields[len(fields)-1]) == name {
				found = true
			}
		})
		return found
	}
	// DROP CASCADE also removes computed columns derived from the target,
	// including their own indexes and primary keys. A later ADD can reuse
	// a removed name with completely different write semantics.
	var dependent []string
	if cascade {
		for _, col := range table.Columns {
			if col.Generated != nil && references(col.Generated.Expression) {
				dependent = append(dependent, col.Name)
			}
		}
	}
	table.Checks = slices.DeleteFunc(table.Checks, func(check *catalog.CheckConstraint) bool { return references(check.Expression) })
	table.Indexes = slices.DeleteFunc(table.Indexes, func(idx *catalog.Index) bool {
		if slices.Contains(p.indexes[idx].included, table.Columns[column]) {
			return true
		}
		for i, col := range idx.Columns {
			if idx.Expressions[i] {
				if references(col) {
					return true
				}
			} else if col == name {
				return true
			}
		}
		return idx.Where != "" && references(idx.Where)
	})
	if visitErr != nil {
		return fmt.Errorf("cannot safely determine expression dependencies: %w", visitErr)
	}
	dropped := table.Columns[column]
	table.Columns = slices.Delete(table.Columns, column, column+1)
	table.Uniques = slices.DeleteFunc(table.Uniques, func(u *catalog.UniqueConstraint) bool {
		return slices.Contains(u.Columns, name) || slices.Contains(p.indexes[u].included, dropped)
	})
	pk := table.PrimaryKey
	dropsPrimary := pk != nil && (slices.Contains(pk.Columns, name) || slices.Contains(p.indexes[pk].included, dropped))
	if dropsPrimary {
		table.PrimaryKey = nil
	}
	for _, schema := range cat.Schemas {
		for _, owner := range schema.Tables {
			owner.ForeignKeys = slices.DeleteFunc(owner.ForeignKeys, func(fk *catalog.ForeignKey) bool {
				if owner == table && slices.Contains(fk.Columns, name) {
					return true
				}
				return fk.RefTable == table.Name && fk.RefSchema == table.Schema && (slices.Contains(fk.RefColumns, name) || len(fk.RefColumns) == 0 && dropsPrimary)
			})
		}
	}
	for _, column := range dependent {
		// PostgreSQL generated columns cannot reference other generated columns.
		if err := p.dropPostgresColumn(cat, table, column, false); err != nil {
			return err
		}
	}
	return nil
}

package sqlparser

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	pcast "github.com/pingcap/tidb/pkg/parser/ast"
	"github.com/pingcap/tidb/pkg/parser/format"
	"github.com/pingcap/tidb/pkg/parser/mysql"
	"github.com/pingcap/tidb/pkg/parser/types"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"

	tidbparser "github.com/pingcap/tidb/pkg/parser"
	_ "github.com/pingcap/tidb/pkg/parser/test_driver"
)

type mysqlParser struct{}

func newMysqlParser() *mysqlParser {
	return &mysqlParser{}
}

func (p *mysqlParser) ParseSchema(files []string) (*catalog.Catalog, error) {
	cat := &catalog.Catalog{
		DefaultSchema: "public",
		Schemas: []*catalog.Schema{
			{Name: "public"},
		},
	}

	for _, file := range files {
		data, _, err := ReadMigration(file, "mysql")
		if err != nil {
			return nil, err
		}

		parser := tidbparser.New()
		stmts, _, err := parser.Parse(data, "", "")
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", file, err)
		}

		for _, stmt := range stmts {
			switch n := stmt.(type) {
			case *pcast.CreateTableStmt:
				p.handleCreateTable(cat, n)
			case *pcast.AlterTableStmt:
				if err := p.handleAlterTable(cat, n); err != nil {
					return nil, fmt.Errorf("alter table %q in %s: %w", n.Table.Name.String(), file, err)
				}
			case *pcast.CreateIndexStmt:
				if table := p.findTable(cat, n.Table); table != nil {
					mysqlAddIndex(table, n.IndexName, n.IndexPartSpecifications, n.KeyType == pcast.IndexKeyTypeUnique, n.IfNotExists)
				}
			case *pcast.DropIndexStmt:
				if table := p.findTable(cat, n.Table); table != nil {
					mysqlDropIndex(table, n.IndexName)
				}
			case *pcast.RenameTableStmt:
				for _, pair := range n.TableToTables {
					if table := p.findTable(cat, pair.OldTable); table != nil {
						if err := mysqlRenameTable(cat, table, pair.NewTable); err != nil {
							return nil, fmt.Errorf("rename table in %s: %w", file, err)
						}
					}
				}
			case *pcast.DropTableStmt:
				if n.IsView {
					p.handleDropView(cat, n)
				} else {
					p.handleDropTable(cat, n)
				}
			case *pcast.CreateViewStmt:
				p.handleCreateView(cat, n)
			}
		}
	}

	return cat, nil
}

func (p *mysqlParser) handleCreateTable(cat *catalog.Catalog, n *pcast.CreateTableStmt) {
	schemaName := cmp.Or(n.Table.Schema.String(), cat.DefaultSchema)
	tableName := n.Table.Name.String()

	schema := p.getOrCreateSchema(cat, schemaName)

	// Check if table already exists (IF NOT EXISTS)
	if n.IfNotExists {
		for _, t := range schema.Tables {
			if t.Name == tableName {
				return
			}
		}
	}

	table := &catalog.Table{
		Name:   tableName,
		Schema: schemaName,
	}

	// Extract table comment
	for _, opt := range n.Options {
		if opt.Tp == pcast.TableOptionComment {
			table.Comment = opt.StrValue
		}
	}

	for _, def := range n.Cols {
		table.Columns = append(table.Columns, p.convertColumnDef(def))
		mysqlColumnKeys(table, def)
	}
	for _, key := range n.Constraints {
		mysqlAddConstraint(table, key)
	}

	syncMySQLPrimaryKey(table)
	schema.Tables = append(schema.Tables, table)
}

func (p *mysqlParser) convertColumnDef(def *pcast.ColumnDef) *catalog.Column {
	col := &catalog.Column{
		Name:         def.Name.String(),
		OriginalName: def.Name.Name.O,
		FullType:     def.Tp.String(),
		Type:         types.TypeToStr(def.Tp.GetType(), def.Tp.GetCharset()),
		IsUnsigned:   mysql.HasUnsignedFlag(def.Tp.GetFlag()),
	}

	if length := def.Tp.GetFlen(); length >= 0 {
		col.Length = new(length)
	}

	for _, opt := range def.Options {
		switch opt.Tp {
		case pcast.ColumnOptionAutoIncrement:
			col.AutoIncrement = true
		case pcast.ColumnOptionGenerated:
			col.Generated = &catalog.GeneratedColumn{Expression: mysqlRestoreNode(opt.Expr), Stored: opt.Stored}
		case pcast.ColumnOptionNotNull:
			col.NotNull = true
		case pcast.ColumnOptionDefaultValue:
			col.Default = mysqlRestoreNode(opt.Expr)
		case pcast.ColumnOptionComment:
			if value, ok := opt.Expr.(interface{ GetString() string }); ok {
				col.Comment = value.GetString()
			}
		}
	}

	return col
}

// TiDB already lowercases column names. Keep schema and table names case-sensitive.
func mysqlNameEqual(a, b string) bool { return a == b }

func mysqlRenameTable(cat *catalog.Catalog, table *catalog.Table, target *pcast.TableName) error {
	if target.Schema.O != "" && target.Schema.O != table.Schema {
		return fmt.Errorf("unsupported cross-schema RENAME TABLE from %q to %q", table.Schema, target.Schema.O)
	}
	cat.RenameTable(table, target.Name.O, mysqlNameEqual)
	return nil
}

func (p *mysqlParser) handleAlterTable(cat *catalog.Catalog, n *pcast.AlterTableStmt) error {
	table := p.findTable(cat, n.Table)

	// sqlc returns only the first RENAME node from a compound ALTER.
	renames, changes := 0, 0
	for _, spec := range n.Specs {
		switch spec.Tp {
		case pcast.AlterTableRenameColumn:
			renames++
		case pcast.AlterTableAddColumns, pcast.AlterTableDropColumn, pcast.AlterTableChangeColumn, pcast.AlterTableModifyColumn, pcast.AlterTableRenameTable:
			changes++
		}
	}
	if renames > 0 && renames+changes > 1 {
		return errors.New("unsupported combined RENAME COLUMN: use separate ALTER TABLE statements for column and table changes")
	}
	if table == nil {
		if renames > 0 {
			return fmt.Errorf("table %q not found", n.Table.Name.O)
		}
		return nil
	}

	for _, spec := range n.Specs {
		switch spec.Tp {
		case pcast.AlterTableRenameColumn:
			oldName, newName := spec.OldColumnName.String(), spec.NewColumnName.String()
			if oldName == newName {
				return fmt.Errorf("sqlc does not support case-only RENAME COLUMN from %q to %q", spec.OldColumnName.Name.O, spec.NewColumnName.Name.O)
			}
			col, err := cat.RenameColumn(table, oldName, newName, mysqlNameEqual)
			if err != nil {
				return err
			}
			col.OriginalName = spec.NewColumnName.Name.O
		case pcast.AlterTableAddColumns:
			for _, def := range spec.NewColumns {
				if !slices.ContainsFunc(table.Columns, func(col *catalog.Column) bool { return col.Name == def.Name.String() }) {
					table.Columns = append(table.Columns, p.convertColumnDef(def))
					mysqlColumnKeys(table, def)
				}
			}
			for _, key := range spec.NewConstraints {
				mysqlAddConstraint(table, key)
			}
		case pcast.AlterTableDropColumn:
			name := spec.OldColumnName.String()
			table.Columns = slices.DeleteFunc(table.Columns, func(col *catalog.Column) bool { return col.Name == name })
			mysqlDropColumnKeys(table, name)
		case pcast.AlterTableAlterColumn:
			for _, def := range spec.NewColumns {
				for _, col := range table.Columns {
					if col.Name == def.Name.String() {
						col.Default = ""
						if len(def.Options) > 0 {
							col.Default = mysqlRestoreNode(def.Options[0].Expr)
						}
					}
				}
			}
		case pcast.AlterTableChangeColumn, pcast.AlterTableModifyColumn:
			for _, def := range spec.NewColumns {
				name := def.Name.String()
				if spec.OldColumnName != nil && spec.OldColumnName.String() != name {
					if _, err := cat.RenameColumn(table, spec.OldColumnName.String(), name, mysqlNameEqual); err != nil {
						return err
					}
				}
				for i, col := range table.Columns {
					if col.Name == name {
						replacement := p.convertColumnDef(def)
						if spec.Tp == pcast.AlterTableModifyColumn {
							replacement.OriginalName = col.OriginalName
						}
						table.Columns[i] = replacement
						mysqlColumnKeys(table, def)
						break
					}
				}
			}
		case pcast.AlterTableRenameTable:
			if spec.NewTable != nil {
				if err := mysqlRenameTable(cat, table, spec.NewTable); err != nil {
					return err
				}
			}
		case pcast.AlterTableAddConstraint:
			mysqlAddConstraint(table, spec.Constraint)
		case pcast.AlterTableDropIndex:
			mysqlDropIndex(table, spec.Name)
		case pcast.AlterTableDropForeignKey:
			table.ForeignKeys = slices.DeleteFunc(table.ForeignKeys, func(fk *catalog.ForeignKey) bool { return strings.EqualFold(fk.Name, spec.Name) })
		case pcast.AlterTableDropCheck:
			// TiDB uses this node for both DROP CONSTRAINT and DROP CHECK.
			// Never retain a key that DROP CONSTRAINT may have removed.
			if spec.Constraint != nil && strings.EqualFold(spec.Constraint.Name, "PRIMARY") {
				table.PrimaryKey = nil
			}
		case pcast.AlterTableDropPrimaryKey:
			table.PrimaryKey = nil
		case pcast.AlterTableRenameIndex:
			for _, idx := range table.Indexes {
				if strings.EqualFold(idx.Name, spec.FromKey.O) {
					idx.Name = spec.ToKey.O
				}
			}
			for _, key := range table.Uniques {
				if strings.EqualFold(key.Name, spec.FromKey.O) {
					key.Name = spec.ToKey.O
				}
			}
		}
	}
	syncMySQLPrimaryKey(table)
	return nil
}

func (p *mysqlParser) handleDropTable(cat *catalog.Catalog, n *pcast.DropTableStmt) {
	for _, t := range n.Tables {
		schemaName := cmp.Or(t.Schema.String(), cat.DefaultSchema)
		tableName := t.Name.String()

		for _, s := range cat.Schemas {
			if s.Name == schemaName {
				for i, tbl := range s.Tables {
					if strings.EqualFold(tbl.Name, tableName) {
						s.Tables = append(s.Tables[:i], s.Tables[i+1:]...)
						break
					}
				}
			}
		}
	}
}

func (p *mysqlParser) getOrCreateSchema(cat *catalog.Catalog, name string) *catalog.Schema {
	for _, s := range cat.Schemas {
		if s.Name == name {
			return s
		}
	}
	s := &catalog.Schema{Name: name}
	cat.Schemas = append(cat.Schemas, s)
	return s
}

func (p *mysqlParser) findTable(cat *catalog.Catalog, name *pcast.TableName) *catalog.Table {
	schemaName := cmp.Or(name.Schema.String(), cat.DefaultSchema)
	tableName := name.Name.String()
	for _, s := range cat.Schemas {
		if s.Name == schemaName {
			for _, t := range s.Tables {
				if t.Name == tableName {
					return t
				}
			}
		}
	}
	return nil
}

func (p *mysqlParser) handleCreateView(cat *catalog.Catalog, n *pcast.CreateViewStmt) {
	if n == nil || n.ViewName == nil {
		return
	}

	schemaName := cmp.Or(n.ViewName.Schema.String(), cat.DefaultSchema)
	viewName := n.ViewName.Name.String()

	schema := p.getOrCreateSchema(cat, schemaName)

	// Handle CREATE OR REPLACE
	for i, v := range schema.Views {
		if v.Name == viewName {
			if n.OrReplace {
				schema.Views = append(schema.Views[:i], schema.Views[i+1:]...)
				break
			}
			return
		}
	}

	// Deparse the SELECT query
	query := mysqlRestoreNode(n.Select)

	// Resolve columns
	var names []string
	for _, name := range n.Cols {
		names = append(names, name.String())
	}
	columns := viewNames(p.resolveViewColumns(cat, n), names)

	schema.Views = append(schema.Views, &catalog.View{
		Name:            viewName,
		Schema:          schemaName,
		Columns:         columns,
		Query:           query,
		ExplicitColumns: names,
	})
}

func (p *mysqlParser) resolveViewColumns(cat *catalog.Catalog, n *pcast.CreateViewStmt) []*catalog.Column {
	sel, ok := n.Select.(*pcast.SelectStmt)
	if !ok || sel.Fields == nil {
		return nil
	}
	sources := newViewSources("mysql")
	if sel.From != nil && sel.From.TableRefs != nil {
		sources = mysqlViewRange(cat, sel.From.TableRefs)
	}

	var columns []*catalog.Column
	for _, field := range sel.Fields.Fields {
		if star := field.WildCard; star != nil {
			columns = append(columns, sources.expand(star.Schema.String(), star.Table.String())...)
			continue
		}
		col := &catalog.Column{Type: "any"}
		if cne, ok := field.Expr.(*pcast.ColumnNameExpr); ok && cne.Name != nil {
			ref := cne.Name
			if source := sources.column(ref.Schema.String(), ref.Table.String(), ref.Name.String()); source != nil {
				col = source
			}
			col.Name = ref.Name.String()
		}
		if alias := field.AsName.String(); alias != "" {
			col.Name = alias
			col.SQLCName = ""
		}
		if col.Name == "" {
			col.Name = fmt.Sprintf("column%d", len(columns)+1)
		}
		columns = append(columns, col)
	}
	return columns
}

func mysqlViewRange(cat *catalog.Catalog, node pcast.ResultSetNode) *viewSources {
	switch n := node.(type) {
	case *pcast.Join:
		left := mysqlViewRange(cat, n.Left)
		right := mysqlViewRange(cat, n.Right)
		using := make([]string, 0, len(n.Using))
		for _, c := range n.Using {
			using = append(using, c.Name.String())
		}
		left.join(right, using, n.NaturalJoin,
			n.Tp == pcast.RightJoin || n.Tp == pcast.FullJoin,
			n.Tp == pcast.LeftJoin || n.Tp == pcast.FullJoin)
		return left
	case *pcast.TableSource:
		if table, ok := n.Source.(*pcast.TableName); ok {
			return viewRelation("mysql", cat, table.Schema.String(), table.Name.String(), n.AsName.String())
		}
		return mysqlViewRange(cat, n.Source)
	case *pcast.TableName:
		return viewRelation("mysql", cat, n.Schema.String(), n.Name.String(), "")
	}
	return newViewSources("mysql")
}

func (p *mysqlParser) handleDropView(cat *catalog.Catalog, n *pcast.DropTableStmt) {
	for _, t := range n.Tables {
		schemaName := cmp.Or(t.Schema.String(), cat.DefaultSchema)
		viewName := t.Name.String()

		for _, s := range cat.Schemas {
			if s.Name == schemaName {
				for i, v := range s.Views {
					if strings.EqualFold(v.Name, viewName) {
						s.Views = append(s.Views[:i], s.Views[i+1:]...)
						break
					}
				}
			}
		}
	}
}

func mysqlRestoreNode(node pcast.Node) string {
	var sb strings.Builder
	ctx := format.NewRestoreCtx(format.DefaultRestoreFlags, &sb)
	if err := node.Restore(ctx); err != nil {
		return ""
	}
	return sb.String()
}

package sqlparser

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	pg "github.com/sqlc-dev/oliphant"
	pgparser "github.com/sqlc-dev/oliphant/parser"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

const postgresDefaultSchema = "public"

type postgresParser struct {
	implicitKeyTables map[*catalog.PrimaryKey]string
	indexes           map[any]postgresIndexInfo // keyed by *catalog.Index or the constraint that owns it
	parents           map[*catalog.Table][]*catalog.Table
	implicitEnums     map[*pg.TypeName]string
	builtins          map[string]bool
}

func newPostgresParser() *postgresParser {
	return &postgresParser{}
}

func postgresSyntaxError(data string, err error) error {
	var syntax *pgparser.Error
	if errors.As(err, &syntax) && syntax.Cursorpos > 0 {
		line, pos := 1, syntax.Cursorpos
		for _, r := range data {
			if pos == 1 {
				break
			}
			if r == '\n' {
				line++
			}
			pos--
		}
		return fmt.Errorf("line %d: %w", line, err)
	}
	return err
}

func (p postgresParser) ParseSchema(files []string) (*catalog.Catalog, error) {
	p.indexes = make(map[any]postgresIndexInfo)
	cat := &catalog.Catalog{
		DefaultSchema: postgresDefaultSchema,
		Schemas: []*catalog.Schema{
			{Name: postgresDefaultSchema},
		},
	}

	// Collect the parsed statements before replay so an enum used before the
	// first CREATE SCHEMA is still qualified in a multi-schema dump.
	type migration struct {
		path       string
		statements []*pg.RawStmt
	}
	migrations := make([]migration, 0, len(files))
	multiSchema := false
	for _, file := range files {
		data, _, err := ReadMigration(file, "postgresql")
		if err != nil {
			return nil, err
		}

		result, err := pg.Parse(data)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", file, postgresSyntaxError(data, err))
		}

		migrations = append(migrations, migration{file, result.Stmts})
		multiSchema = multiSchema || slices.ContainsFunc(result.Stmts, postgresNonPublicObject)
	}

	viewQueries := make(map[*catalog.View]*pg.Node)
	for _, m := range migrations {
		file := m.path
		for _, stmt := range m.statements {
			if stmt.Stmt == nil {
				continue
			}
			if multiSchema && len(cat.Schemas[0].Enums) > 0 {
				if err := p.qualifyPostgresEnums(stmt.Stmt, cat.Schemas[0].Enums); err != nil {
					return nil, fmt.Errorf("resolve enum in %s: %w", file, err)
				}
			}
			switch n := stmt.Stmt.Node.(type) {
			case *pg.Node_CreateStmt:
				if err := p.handleCreateTable(cat, n.CreateStmt); err != nil {
					return nil, fmt.Errorf("create table in %s: %w", file, err)
				}
			case *pg.Node_CreateForeignTableStmt:
				p.createInheritance(cat, nil, n.CreateForeignTableStmt.BaseStmt)
			case *pg.Node_CreateEnumStmt:
				p.handleCreateEnum(cat, n.CreateEnumStmt)
			case *pg.Node_CommentStmt:
				p.handleComment(cat, n.CommentStmt)
			case *pg.Node_CreateSchemaStmt:
				p.handleCreateSchema(cat, n.CreateSchemaStmt)
			case *pg.Node_AlterTableStmt:
				if err := p.handleAlterTable(cat, n.AlterTableStmt); err != nil {
					return nil, fmt.Errorf("alter table in %s: %w", file, err)
				}
			case *pg.Node_AlterObjectSchemaStmt:
				move := n.AlterObjectSchemaStmt
				if move.ObjectType == pg.ObjectType_OBJECT_TABLE {
					if table := p.relationTable(cat, move.Relation); table != nil {
						p.invalidateTableKey(table, "SET SCHEMA")
					}
				}
			case *pg.Node_AlterEnumStmt:
				p.handleAlterEnum(cat, n.AlterEnumStmt)
			case *pg.Node_DropStmt:
				p.handleDrop(cat, n.DropStmt)
			case *pg.Node_IndexStmt:
				p.handleCreateIndex(cat, n.IndexStmt)
			case *pg.Node_CreateExtensionStmt:
				p.handleCreateExtension(cat, n.CreateExtensionStmt)
			case *pg.Node_ViewStmt:
				if view := p.handleCreateView(cat, n.ViewStmt); view != nil {
					viewQueries[view] = n.ViewStmt.Query
				}
			case *pg.Node_RenameStmt:
				if err := p.handleRename(cat, n.RenameStmt); err != nil {
					return nil, fmt.Errorf("rename in %s: %w", file, err)
				}
			}
		}
	}

	p.checkInheritedKeys(cat)
	for _, schema := range cat.Schemas {
		for _, table := range schema.Tables {
			markGeneratedDependencies(table)
		}
	}
	if err := finishPostgresViews(cat, viewQueries); err != nil {
		return nil, err
	}
	return cat, nil
}

func (p *postgresParser) handleCreateSchema(cat *catalog.Catalog, n *pg.CreateSchemaStmt) {
	if n == nil {
		return
	}
	// Nested CREATE statements are not replayed into the catalog, but
	// their tables can inherit from parents in other schemas.
	for _, elem := range n.SchemaElts {
		if child := elem.GetCreateStmt(); child != nil {
			p.createInheritance(cat, nil, child)
		}
	}
	name := n.Schemaname
	for _, s := range cat.Schemas {
		if s.Name == name {
			return
		}
	}
	cat.Schemas = append(cat.Schemas, &catalog.Schema{Name: name})
}

func (p *postgresParser) handleCreateTable(cat *catalog.Catalog, n *pg.CreateStmt) error {
	if n == nil || n.Relation == nil {
		return nil
	}

	schemaName := cmp.Or(n.Relation.Schemaname, cat.DefaultSchema)
	tableName := n.Relation.Relname

	schema := p.getOrCreateSchema(cat, schemaName)

	// Check if table already exists (IF NOT EXISTS)
	for _, t := range schema.Tables {
		if t.Name == tableName {
			// Reusing a name after a schema change can create a new
			// child even though the catalog still has the old entry.
			if t.KeyScopeError != "" || !n.IfNotExists {
				p.createInheritance(cat, nil, n)
			}
			return nil
		}
	}

	table := &catalog.Table{
		Name:   tableName,
		Schema: schemaName,
	}

	for _, elt := range n.TableElts {
		if def := elt.GetColumnDef(); def != nil {
			if err := p.addColumn(cat, table, def); err != nil {
				return err
			}
		}
	}
	// INCLUDE can reference a column declared after the constraint.
	for _, elt := range n.TableElts {
		if constraint := elt.GetConstraint(); constraint != nil {
			p.handleTableConstraint(cat, table, constraint)
		}
	}

	p.createInheritance(cat, table, n)
	syncPostgresPrimaryKey(table)
	schema.Tables = append(schema.Tables, table)
	return nil
}

// A table constraint may appear before its columns or replace an old key.
func syncPostgresPrimaryKey(table *catalog.Table) {
	for _, col := range table.Columns {
		col.IsPrimary = table.PrimaryKey != nil && slices.Contains(table.PrimaryKey.Columns, col.Name)
		if col.IsPrimary {
			col.NotNull = true
		}
	}
}

// Inline constraints need the same structured references for both CREATE
// TABLE and ALTER TABLE ADD COLUMN as their table-level equivalents.
func (p *postgresParser) addColumn(cat *catalog.Catalog, table *catalog.Table, def *pg.ColumnDef) error {
	col := p.convertColumnDef(def)
	if col == nil {
		return nil
	}
	if len(def.TypeName.GetNames()) == 1 {
		if typ, _ := postgresSerialType(col.Type); typ != "" {
			if col.IsArray {
				return fmt.Errorf("column %q.%q: array of %s is not supported", table.Name, col.Name, col.Type)
			}
			col.TypeRef = catalog.TypeRef{Schema: "pg_catalog", Name: typ}
			col.SerialType = col.FullType
			col.NotNull = true
		}
	}
	table.Columns = append(table.Columns, col)
	for _, node := range def.Constraints {
		c := node.GetConstraint()
		if c == nil {
			continue
		}
		switch c.Contype {
		case pg.ConstrType_CONSTR_GENERATED:
			expression := deparseExpr(c.RawExpr)
			if expression == "" {
				return fmt.Errorf("generated column %q.%q has an unsupported expression", table.Name, col.Name)
			}
			col.Generated = &catalog.GeneratedColumn{Expression: expression, Stored: c.GeneratedKind == "s"}
		case pg.ConstrType_CONSTR_IDENTITY:
			if err := addPostgresIdentity(col, c); err != nil {
				return fmt.Errorf("identity column %q.%q: %w", table.Name, col.Name, err)
			}
		case pg.ConstrType_CONSTR_FOREIGN:
			if fk := p.convertForeignKey(c); fk != nil {
				fk.Columns = []string{col.Name}
				table.ForeignKeys = append(table.ForeignKeys, fk)
			}
		case pg.ConstrType_CONSTR_PRIMARY:
			p.declarePrimaryKey(table, &catalog.PrimaryKey{Name: c.Conname, Columns: []string{col.Name}})
		case pg.ConstrType_CONSTR_UNIQUE:
			p.declareUnique(table, &catalog.UniqueConstraint{Name: c.Conname, Columns: []string{col.Name}}, postgresIndexInfo{})
		case pg.ConstrType_CONSTR_CHECK:
			p.handleTableConstraint(cat, table, c)
		}
	}
	return nil
}

// handleTableConstraint processes a table-level constraint node.
func (p *postgresParser) handleTableConstraint(cat *catalog.Catalog, table *catalog.Table, n *pg.Constraint) {
	if n == nil {
		return
	}
	switch n.Contype {
	case pg.ConstrType_CONSTR_PRIMARY, pg.ConstrType_CONSTR_UNIQUE:
		name := cmp.Or(n.Conname, n.Indexname)
		var columns []string
		var unresolved string
		var info postgresIndexInfo
		if n.Indexname != "" {
			idx, reason := p.adoptIndex(cat, table, n.Indexname)
			unresolved = reason
			if idx != nil {
				columns = slices.Clone(idx.Columns)
				info = p.indexes[idx]
			}
		} else {
			for _, key := range n.Keys {
				columns = append(columns, pgStringVal(key))
			}
			for _, col := range n.Including {
				info.include(table, pgStringVal(col))
			}
		}
		if n.Contype == pg.ConstrType_CONSTR_PRIMARY {
			pk := &catalog.PrimaryKey{Name: name, Columns: columns, Unresolved: unresolved}
			p.indexes[pk] = info
			p.declarePrimaryKey(table, pk)
		} else {
			p.declareUnique(table, &catalog.UniqueConstraint{Name: name, Columns: columns}, info)
		}
	case pg.ConstrType_CONSTR_FOREIGN:
		fk := p.convertForeignKey(n)
		if fk != nil {
			// Table-level FK: columns from FkAttrs
			for _, attr := range n.FkAttrs {
				fk.Columns = append(fk.Columns, pgStringVal(attr))
			}
			table.ForeignKeys = append(table.ForeignKeys, fk)
		}
	case pg.ConstrType_CONSTR_CHECK:
		cc := &catalog.CheckConstraint{Name: n.Conname}
		if n.RawExpr != nil {
			cc.Expression = deparseExpr(n.RawExpr)
		}
		table.Checks = append(table.Checks, cc)
	}
}

func (p *postgresParser) convertColumnDef(n *pg.ColumnDef) *catalog.Column {
	if n == nil {
		return nil
	}

	col := &catalog.Column{
		Name:    n.Colname,
		NotNull: n.IsNotNull,
	}

	if n.TypeName != nil {
		p.setColumnType(col, n.TypeName)
	}

	// Check constraints for NOT NULL / PRIMARY KEY / DEFAULT
	for _, c := range n.Constraints {
		if constraint, ok := c.Node.(*pg.Node_Constraint); ok {
			switch constraint.Constraint.Contype {
			case pg.ConstrType_CONSTR_NOTNULL:
				col.NotNull = true
			case pg.ConstrType_CONSTR_PRIMARY:
				col.NotNull = true
				col.IsPrimary = true
			case pg.ConstrType_CONSTR_DEFAULT:
				if constraint.Constraint.RawExpr != nil {
					col.Default = deparseExpr(constraint.Constraint.RawExpr)
				}
			}
		}
	}

	return col
}

// convertForeignKey extracts FK details from a Constraint node.
func (p *postgresParser) convertForeignKey(n *pg.Constraint) *catalog.ForeignKey {
	if n == nil || n.Pktable == nil {
		return nil
	}
	fk := &catalog.ForeignKey{
		Name:     n.Conname,
		RefTable: n.Pktable.Relname,
		// Unqualified references use the same default search path as other
		// relations, independently of the schema declaring the foreign key.
		RefSchema: cmp.Or(n.Pktable.Schemaname, postgresDefaultSchema),
	}
	for _, attr := range n.PkAttrs {
		fk.RefColumns = append(fk.RefColumns, pgStringVal(attr))
	}
	fk.OnDelete = pgFKAction(n.FkDelAction)
	fk.OnUpdate = pgFKAction(n.FkUpdAction)
	return fk
}

func (p *postgresParser) handleCreateEnum(cat *catalog.Catalog, n *pg.CreateEnumStmt) {
	if n == nil {
		return
	}

	schemaName, enumName := pgParseTypeName(n.TypeName)
	schemaName = cmp.Or(schemaName, cat.DefaultSchema)

	schema := p.getOrCreateSchema(cat, schemaName)

	enum := &catalog.Enum{
		Name:   enumName,
		Schema: schemaName,
	}
	for _, val := range n.Vals {
		if s, ok := val.Node.(*pg.Node_String_); ok {
			enum.Values = append(enum.Values, s.String_.Sval)
		}
	}

	// A same-named built-in takes precedence over an unqualified public
	// enum even in a single-schema project, where no DDL rewriting runs.
	if schemaName == cat.DefaultSchema {
		p.builtinType(enumName)
	}
	schema.Enums = append(schema.Enums, enum)
}

func (p *postgresParser) handleAlterEnum(cat *catalog.Catalog, n *pg.AlterEnumStmt) {
	if n == nil {
		return
	}

	schemaName, enumName := pgParseTypeName(n.TypeName)
	schemaName = cmp.Or(schemaName, cat.DefaultSchema)

	var enum *catalog.Enum
	for _, s := range cat.Schemas {
		if s.Name != schemaName {
			continue
		}
		for _, e := range s.Enums {
			if e.Name == enumName {
				enum = e
				break
			}
		}
		if enum != nil {
			break
		}
	}
	if enum == nil {
		return
	}

	// RENAME VALUE: OldVal is set.
	if n.OldVal != "" {
		for i, v := range enum.Values {
			if v == n.OldVal {
				enum.Values[i] = n.NewVal
				return
			}
		}
		return
	}

	// ADD VALUE: skip duplicates regardless of IF NOT EXISTS — the catalog
	// represents the resulting set of values, not the replayed DDL stream.
	if slices.Contains(enum.Values, n.NewVal) {
		return
	}

	if n.NewValNeighbor != "" {
		for i, v := range enum.Values {
			if v != n.NewValNeighbor {
				continue
			}
			insertAt := i
			if n.NewValIsAfter {
				insertAt = i + 1
			}
			enum.Values = append(
				enum.Values[:insertAt],
				append([]string{n.NewVal}, enum.Values[insertAt:]...)...,
			)
			return
		}
	}

	enum.Values = append(enum.Values, n.NewVal)
}

func (p *postgresParser) handleComment(cat *catalog.Catalog, n *pg.CommentStmt) {
	if n == nil || n.Object == nil {
		return
	}

	comment := n.Comment

	switch n.Objtype {
	case pg.ObjectType_OBJECT_TABLE:
		// Object is a list of names [schema, table]
		if list, ok := n.Object.Node.(*pg.Node_List); ok {
			schemaName, tableName := pgParseQualifiedName(list.List)
			schemaName = cmp.Or(schemaName, cat.DefaultSchema)
			for _, s := range cat.Schemas {
				if s.Name == schemaName {
					for _, t := range s.Tables {
						if t.Name == tableName {
							t.Comment = comment
							return
						}
					}
				}
			}
		}

	case pg.ObjectType_OBJECT_VIEW:
		if list, ok := n.Object.Node.(*pg.Node_List); ok {
			schemaName, viewName := pgParseQualifiedName(list.List)
			schemaName = cmp.Or(schemaName, cat.DefaultSchema)
			for _, s := range cat.Schemas {
				if s.Name == schemaName {
					for _, v := range s.Views {
						if v.Name == viewName {
							v.Comment = comment
							return
						}
					}
				}
			}
		}

	case pg.ObjectType_OBJECT_COLUMN:
		// Object is a list of names [schema, table, column]
		if list, ok := n.Object.Node.(*pg.Node_List); ok {
			items := list.List.Items
			var schemaName, tableName, colName string
			switch len(items) {
			case 3:
				schemaName = pgStringVal(items[0])
				tableName = pgStringVal(items[1])
				colName = pgStringVal(items[2])
			case 2:
				schemaName = cat.DefaultSchema
				tableName = pgStringVal(items[0])
				colName = pgStringVal(items[1])
			}
			for _, s := range cat.Schemas {
				if s.Name == schemaName {
					for _, t := range s.Tables {
						if t.Name == tableName {
							for _, c := range t.Columns {
								if c.Name == colName {
									c.Comment = comment
									return
								}
							}
						}
					}
				}
			}
		}
	}
}

func (p *postgresParser) handleAlterTable(cat *catalog.Catalog, n *pg.AlterTableStmt) error {
	if n == nil || n.Relation == nil {
		return nil
	}

	schemaName := cmp.Or(n.Relation.Schemaname, cat.DefaultSchema)
	tableName := n.Relation.Relname

	table := p.findTable(cat, schemaName, tableName)
	for _, cmd := range n.Cmds {
		altCmd, ok := cmd.Node.(*pg.Node_AlterTableCmd)
		if !ok {
			continue
		}
		c := altCmd.AlterTableCmd
		if c.Subtype == pg.AlterTableType_AT_AddInherit || c.Subtype == pg.AlterTableType_AT_DropInherit {
			p.inherit(cat, table, c.Def.GetRangeVar(), c.Subtype == pg.AlterTableType_AT_AddInherit)
		}
		if table == nil {
			continue
		}
		switch c.Subtype {
		case pg.AlterTableType_AT_AddColumn:
			if def := c.Def.GetColumnDef(); def != nil && !slices.ContainsFunc(table.Columns, func(col *catalog.Column) bool { return col.Name == def.Colname }) {
				if err := p.addColumn(cat, table, def); err != nil {
					return err
				}
			}
		case pg.AlterTableType_AT_AddIdentity, pg.AlterTableType_AT_SetIdentity, pg.AlterTableType_AT_DropIdentity:
			if err := alterPostgresIdentity(table, c); err != nil {
				return fmt.Errorf("identity column %q.%q: %w", table.Name, c.Name, err)
			}
		case pg.AlterTableType_AT_DropColumn:
			if err := p.dropPostgresColumn(cat, table, c.Name, c.Behavior == pg.DropBehavior_DROP_CASCADE); err != nil {
				return fmt.Errorf("drop column %q.%q: %w", table.Name, c.Name, err)
			}
		case pg.AlterTableType_AT_SetNotNull:
			for _, col := range table.Columns {
				if col.Name == c.Name {
					col.NotNull = true
					break
				}
			}
		case pg.AlterTableType_AT_DropNotNull:
			for _, col := range table.Columns {
				if col.Name == c.Name {
					col.NotNull = false
					break
				}
			}
		case pg.AlterTableType_AT_AlterColumnType:
			typ := c.Def.GetColumnDef().GetTypeName()
			for _, col := range table.Columns {
				if col.Name != c.Name || typ == nil {
					continue
				}
				// Sequence bounds may only fit the new type after
				// earlier SET and RESTART commands have run.
				if id := col.Identity; id != nil && id.InitialType == "" {
					id.InitialType = col.FullType
				}
				p.setColumnType(col, typ)
				// A consolidated CREATE must not turn this enum into a serial column.
				if len(typ.Names) == 1 && col.TypeRef.Schema == postgresDefaultSchema {
					if base, _ := postgresSerialType(col.Type); base != "" {
						col.FullType = postgresDefaultSchema + "." + col.FullType
					}
				}
				if id := col.Identity; id != nil {
					id.Changes = append(id.Changes, "TYPE "+col.FullType)
				}
				break
			}
		case pg.AlterTableType_AT_SetExpression, pg.AlterTableType_AT_DropExpression:
			for _, col := range table.Columns {
				if col.Name != c.Name {
					continue
				}
				if c.Subtype == pg.AlterTableType_AT_DropExpression {
					col.Generated = nil
				} else {
					expression := deparseExpr(c.Def)
					if col.Generated == nil || expression == "" {
						return fmt.Errorf("cannot set generation expression for %q.%q", table.Name, col.Name)
					}
					col.Generated.Expression = expression
				}
				break
			}
		case pg.AlterTableType_AT_ColumnDefault:
			for _, col := range table.Columns {
				if col.Name == c.Name {
					clearPostgresSerial(col)
					if c.Def != nil {
						col.Default = deparseExpr(c.Def)
					} else {
						col.Default = ""
					}
					break
				}
			}
		case pg.AlterTableType_AT_AddConstraint:
			if constraint, ok := c.Def.Node.(*pg.Node_Constraint); ok {
				p.handleTableConstraint(cat, table, constraint.Constraint)
			}
		case pg.AlterTableType_AT_DropConstraint:
			p.dropConstraint(table, c.Name)
		}
	}
	if table != nil {
		syncPostgresPrimaryKey(table)
	}
	return nil
}

func (p *postgresParser) handleCreateIndex(cat *catalog.Catalog, n *pg.IndexStmt) {
	if n == nil || n.Relation == nil {
		return
	}

	schemaName := cmp.Or(n.Relation.Schemaname, cat.DefaultSchema)

	table := p.findTable(cat, schemaName, n.Relation.Relname)
	if table == nil {
		return
	}

	var info postgresIndexInfo
	idx := &catalog.Index{
		Name:        n.Idxname,
		IsUnique:    n.Unique,
		IfNotExists: n.IfNotExists,
	}

	// Extract column names from index params
	for _, param := range n.IndexParams {
		if elem, ok := param.Node.(*pg.Node_IndexElem); ok {
			if elem.IndexElem.Name != "" {
				idx.Columns = append(idx.Columns, elem.IndexElem.Name)
			} else if elem.IndexElem.Expr != nil {
				if idx.Expressions == nil {
					idx.Expressions = make(map[int]bool)
				}
				idx.Expressions[len(idx.Columns)] = true
				idx.Columns = append(idx.Columns, deparseExpr(elem.IndexElem.Expr))
			}
		}
	}

	// INCLUDE columns do not participate in the key, but dropping one drops
	// the index. Keep column pointers so renames preserve that dependency.
	for _, param := range n.IndexIncludingParams {
		info.include(table, param.GetIndexElem().GetName())
	}

	// Partial index WHERE clause
	if n.WhereClause != nil {
		idx.Where = deparseExpr(n.WhereClause)
	}

	if idx.Name == "" {
		info.implicitName = info.defaultName(table.Name, idx.Columns, "_idx")
	} else if idx.IfNotExists {
		prev, matches, uncertain := p.lookupIndex(cat, schemaName, idx.Name)
		if matches != 0 {
			p.checkRepeatedIndex(table, prev, idx, info)
			return
		}
		info.ambiguous = uncertain
	}
	p.indexes[idx] = info
	table.Indexes = append(table.Indexes, idx)
}

// An untracked relation (e.g. a serial sequence) could have blocked the
// first conditional CREATE and disappeared before this one. Identical
// replays are safe whichever declaration took effect.
func (p *postgresParser) checkRepeatedIndex(table *catalog.Table, prev, next *catalog.Index, info postgresIndexInfo) {
	if prev == nil || !prev.IfNotExists {
		return
	}
	old := p.indexes[prev]
	if slices.Contains(table.Indexes, prev) && slices.Equal(prev.Columns, next.Columns) &&
		slices.Equal(old.included, info.included) && maps.Equal(prev.Expressions, next.Expressions) &&
		prev.IsUnique == next.IsUnique && prev.Where == next.Where {
		return
	}
	old.ambiguous = true
	p.indexes[prev] = old
}

func (p *postgresParser) handleCreateExtension(cat *catalog.Catalog, n *pg.CreateExtensionStmt) {
	if n == nil {
		return
	}

	schema := p.getOrCreateSchema(cat, cat.DefaultSchema)

	// Avoid duplicates
	if slices.Contains(schema.Extensions, n.Extname) {
		return
	}
	schema.Extensions = append(schema.Extensions, n.Extname)
}

func (p *postgresParser) handleDrop(cat *catalog.Catalog, n *pg.DropStmt) {
	if n == nil {
		return
	}

	switch n.RemoveType {
	case pg.ObjectType_OBJECT_SCHEMA:
		for _, obj := range n.Objects {
			p.invalidateSchemaKeys(cat, pgStringVal(obj), "DROP SCHEMA")
		}
	case pg.ObjectType_OBJECT_TABLE:
		for _, obj := range n.Objects {
			if list, ok := obj.Node.(*pg.Node_List); ok {
				schemaName, tableName := pgParseQualifiedName(list.List)
				schemaName = cmp.Or(schemaName, cat.DefaultSchema)
				for _, s := range cat.Schemas {
					if s.Name == schemaName {
						for i, t := range s.Tables {
							if t.Name == tableName {
								s.Tables = append(s.Tables[:i], s.Tables[i+1:]...)
								break
							}
						}
					}
				}
			}
		}
	case pg.ObjectType_OBJECT_TYPE:
		for _, obj := range n.Objects {
			if tn, ok := obj.Node.(*pg.Node_TypeName); ok {
				schemaName, enumName := pgParseTypeName(tn.TypeName.Names)
				schemaName = cmp.Or(schemaName, cat.DefaultSchema)
				for _, s := range cat.Schemas {
					if s.Name == schemaName {
						for i, e := range s.Enums {
							if e.Name == enumName {
								s.Enums = append(s.Enums[:i], s.Enums[i+1:]...)
								break
							}
						}
					}
				}
			}
		}
	case pg.ObjectType_OBJECT_VIEW:
		for _, obj := range n.Objects {
			if list, ok := obj.Node.(*pg.Node_List); ok {
				schemaName, viewName := pgParseQualifiedName(list.List)
				schemaName = cmp.Or(schemaName, cat.DefaultSchema)
				for _, s := range cat.Schemas {
					if s.Name == schemaName {
						for i, v := range s.Views {
							if v.Name == viewName {
								s.Views = append(s.Views[:i], s.Views[i+1:]...)
								break
							}
						}
					}
				}
			}
		}
	case pg.ObjectType_OBJECT_INDEX, pg.ObjectType_OBJECT_SEQUENCE, pg.ObjectType_OBJECT_MATVIEW, pg.ObjectType_OBJECT_FOREIGN_TABLE:
		for _, obj := range n.Objects {
			if list, ok := obj.Node.(*pg.Node_List); ok {
				schemaName, name := pgParseQualifiedName(list.List)
				dropPostgresIndex(cat, cmp.Or(schemaName, cat.DefaultSchema), name)
			}
		}
	}
}

// A sequence, materialized view or foreign table can have blocked CREATE
// INDEX IF NOT EXISTS. Once that name is freed, any such entry is stale.
func dropPostgresIndex(cat *catalog.Catalog, schema, name string) {
	for _, s := range cat.Schemas {
		if s.Name != schema {
			continue
		}
		for _, table := range s.Tables {
			table.Indexes = slices.DeleteFunc(table.Indexes, func(idx *catalog.Index) bool {
				return idx.Name == name
			})
		}
	}
}

// dropConstraint removes a constraint by name from a table.
func (p *postgresParser) dropConstraint(table *catalog.Table, name string) {
	if name == "" {
		return
	}
	if p.primaryKeyMatches(table.PrimaryKey, name) {
		table.PrimaryKey = nil
		return
	}
	for i, u := range table.Uniques {
		if p.uniqueName(u) == name {
			table.Uniques = append(table.Uniques[:i], table.Uniques[i+1:]...)
			return
		}
	}
	for i, fk := range table.ForeignKeys {
		if fk.Name == name {
			table.ForeignKeys = append(table.ForeignKeys[:i], table.ForeignKeys[i+1:]...)
			return
		}
	}
	for i, c := range table.Checks {
		if c.Name == name {
			table.Checks = append(table.Checks[:i], table.Checks[i+1:]...)
			return
		}
	}
}

func (p *postgresParser) getOrCreateSchema(cat *catalog.Catalog, name string) *catalog.Schema {
	for _, s := range cat.Schemas {
		if s.Name == name {
			return s
		}
	}
	s := &catalog.Schema{Name: name}
	cat.Schemas = append(cat.Schemas, s)
	return s
}

func (p *postgresParser) findTable(cat *catalog.Catalog, schemaName, tableName string) *catalog.Table {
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

func (p *postgresParser) handleCreateView(cat *catalog.Catalog, n *pg.ViewStmt) *catalog.View {
	if n == nil || n.View == nil {
		return nil
	}

	schemaName := cmp.Or(n.View.Schemaname, cat.DefaultSchema)
	viewName := n.View.Relname

	schema := p.getOrCreateSchema(cat, schemaName)

	// Skip if view already exists (unless CREATE OR REPLACE)
	for i, v := range schema.Views {
		if v.Name == viewName {
			if n.Replace {
				schema.Views = append(schema.Views[:i], schema.Views[i+1:]...)
				break
			}
			return nil
		}
	}

	// Resolve columns from the SELECT statement
	names := pgViewNames(n.Aliases)
	columns := viewNames(p.resolveViewColumns(cat, n), names)

	view := &catalog.View{
		Name:            viewName,
		Schema:          schemaName,
		Columns:         columns,
		ExplicitColumns: names,
	}
	schema.Views = append(schema.Views, view)
	return view
}

// resolveViewColumns extracts column names and types from a CREATE VIEW statement.
func (p *postgresParser) resolveViewColumns(cat *catalog.Catalog, n *pg.ViewStmt) []*catalog.Column {
	if n.Query == nil {
		return nil
	}

	sel, ok := n.Query.Node.(*pg.Node_SelectStmt)
	if !ok {
		return nil
	}

	// Collect FROM tables for column type resolution
	fromTables := p.extractFromTables(cat, sel.SelectStmt)

	var columns []*catalog.Column
	for i, target := range sel.SelectStmt.TargetList {
		rt, ok := target.Node.(*pg.Node_ResTarget)
		if !ok {
			continue
		}

		// Handle SELECT * — expand all columns from referenced tables
		if rt.ResTarget.Val != nil {
			if colRef, ok := rt.ResTarget.Val.Node.(*pg.Node_ColumnRef); ok {
				if p.isStarRef(colRef.ColumnRef) {
					schema, table, _ := p.extractColumnRef(colRef.ColumnRef)
					expanded := fromTables.expand(schema, table)
					columns = append(columns, expanded...)
					continue
				}
			}
		}

		colName := rt.ResTarget.Name // AS alias
		col := &catalog.Column{Type: "any", FullType: "any"}

		// Resolve the expression type from columns, casts, built-in functions,
		// scalar subqueries, and other expressions understood by PostgreSQL.
		if rt.ResTarget.Val != nil {
			if colRef, ok := rt.ResTarget.Val.Node.(*pg.Node_ColumnRef); ok {
				_, _, refCol := p.extractColumnRef(colRef.ColumnRef)
				if colName == "" {
					colName = refCol
				}
			} else if colName == "" {
				// PostgreSQL labels a function call with its unqualified name.
				if parts := rt.ResTarget.Val.GetFuncCall().GetFuncname(); len(parts) > 0 {
					colName = pgStringVal(parts[len(parts)-1])
				} else {
					colName = deparseExpr(rt.ResTarget.Val)
				}
			}
			if resolved := p.resolvePostgresExpression(cat, rt.ResTarget.Val, fromTables); resolved != nil {
				col = resolved
			}
		}

		if colName == "" {
			colName = fmt.Sprintf("column%d", i+1)
		}

		col.Name = colName
		columns = append(columns, col)
	}

	return columns
}

func pgViewNames(nodes []*pg.Node) []string {
	if len(nodes) == 0 {
		return nil
	}
	names := make([]string, len(nodes))
	for i, node := range nodes {
		names[i] = pgStringVal(node)
	}
	return names
}

func (p *postgresParser) extractFromTables(cat *catalog.Catalog, sel *pg.SelectStmt) *viewSources {
	sources := newViewSources("postgresql")
	for _, node := range sel.FromClause {
		sources.join(p.collectRangeVars(cat, node), nil, false, false, false)
	}
	return sources
}

func (p *postgresParser) collectRangeVars(cat *catalog.Catalog, node *pg.Node) *viewSources {
	if r := node.GetRangeVar(); r != nil {
		s := viewRelation("postgresql", cat, r.Schemaname, r.Relname, r.Alias.GetAliasname())
		s.columns = viewNames(s.columns, pgViewNames(r.Alias.GetColnames()))
		return s
	}
	if j := node.GetJoinExpr(); j != nil {
		left := p.collectRangeVars(cat, j.Larg)
		right := p.collectRangeVars(cat, j.Rarg)
		left.join(right, pgViewNames(j.UsingClause), j.IsNatural,
			j.Jointype == pg.JoinType_JOIN_RIGHT || j.Jointype == pg.JoinType_JOIN_FULL,
			j.Jointype == pg.JoinType_JOIN_LEFT || j.Jointype == pg.JoinType_JOIN_FULL)
		if j.Alias != nil {
			// A joined-table alias hides its operands from the outer scope.
			left.columns = viewNames(left.columns, pgViewNames(j.Alias.Colnames))
			clear(left.byName)
			left.byName[viewSourceName{table: j.Alias.Aliasname}] = left.columns
		}
		return left
	}
	return newViewSources("postgresql")
}

// isStarRef checks if a ColumnRef is a star reference (SELECT * or SELECT t.*).
func (p *postgresParser) isStarRef(ref *pg.ColumnRef) bool {
	if ref == nil || len(ref.Fields) == 0 {
		return false
	}
	last := ref.Fields[len(ref.Fields)-1]
	_, ok := last.Node.(*pg.Node_AStar)
	return ok
}

func (p *postgresParser) extractColumnRef(ref *pg.ColumnRef) (schema, table, name string) {
	fields := ref.GetFields()
	if n := len(fields); n > 0 {
		name = pgStringVal(fields[n-1])
		if n >= 2 {
			table = pgStringVal(fields[n-2])
		}
		if n >= 3 {
			schema = pgStringVal(fields[n-3])
		}
	}
	return
}

// deparseViewQuery converts a view's query AST node back to SQL text.
func deparseViewQuery(node *pg.Node) string {
	if node == nil {
		return ""
	}
	tree := &pg.ParseResult{
		Stmts: []*pg.RawStmt{
			{Stmt: node},
		},
	}
	output, err := pg.Deparse(tree)
	if err != nil {
		return ""
	}
	return output
}

// deparseTypeName converts a pg_query TypeName node to its full SQL representation
// including modifiers like length, e.g. "character varying(255)".
func deparseTypeName(tn *pg.TypeName) string {
	if tn == nil {
		return ""
	}
	// Deparse a synthetic CREATE TABLE and extract the column type.
	colDef := &pg.ColumnDef{
		Colname:  "_",
		TypeName: tn,
	}
	createStmt := &pg.CreateStmt{
		Relation: &pg.RangeVar{Relname: "_"},
		TableElts: []*pg.Node{
			{Node: &pg.Node_ColumnDef{ColumnDef: colDef}},
		},
	}
	tree := &pg.ParseResult{
		Stmts: []*pg.RawStmt{
			{Stmt: &pg.Node{Node: &pg.Node_CreateStmt{CreateStmt: createStmt}}},
		},
	}
	output, err := pg.Deparse(tree)
	if err != nil {
		return pgTypeName(tn)
	}
	// output: CREATE TABLE _ (_ <type>)
	// Extract the type between "(_ " and ")"
	start := strings.Index(output, "(_ ")
	end := strings.LastIndex(output, ")")
	if start >= 0 && end > start+3 {
		return strings.TrimSpace(output[start+3 : end])
	}
	return pgTypeName(tn)
}

// deparseExpr converts a pg_query AST node back to SQL text.
// It wraps the expression in a synthetic SELECT statement, deparses it,
// then strips the "SELECT " prefix.
func deparseExpr(node *pg.Node) string {
	if node == nil {
		return ""
	}
	selectStmt := &pg.SelectStmt{
		Op: pg.SetOperation_SETOP_NONE,
		TargetList: []*pg.Node{
			{Node: &pg.Node_ResTarget{ResTarget: &pg.ResTarget{Val: node}}},
		},
	}
	tree := &pg.ParseResult{
		Stmts: []*pg.RawStmt{
			{Stmt: &pg.Node{Node: &pg.Node_SelectStmt{SelectStmt: selectStmt}}},
		},
	}
	output, err := pg.Deparse(tree)
	if err != nil {
		return ""
	}
	// Strip "SELECT " prefix
	return strings.TrimPrefix(output, "SELECT ")
}

// pgTypeName extracts the type name string from a pg_query TypeName node.
func pgTypeName(tn *pg.TypeName) string {
	if tn == nil {
		return ""
	}

	var parts []string
	for _, n := range tn.Names {
		if s, ok := n.Node.(*pg.Node_String_); ok {
			val := s.String_.Sval
			// Skip the "pg_catalog" schema prefix for built-in types
			if val == "pg_catalog" {
				continue
			}
			parts = append(parts, val)
		}
	}

	name := strings.Join(parts, ".")
	if name == "" {
		return ""
	}

	return name
}

// pgParseTypeName parses a list of name nodes into schema and type name.
func pgParseTypeName(names []*pg.Node) (schema, name string) {
	var parts []string
	for _, n := range names {
		if s, ok := n.Node.(*pg.Node_String_); ok {
			parts = append(parts, s.String_.Sval)
		}
	}
	switch len(parts) {
	case 1:
		return "", parts[0]
	case 2:
		return parts[0], parts[1]
	default:
		return "", strings.Join(parts, ".")
	}
}

// pgParseQualifiedName parses a List node into schema and object name.
func pgParseQualifiedName(list *pg.List) (schema, name string) {
	items := list.Items
	switch len(items) {
	case 1:
		return "", pgStringVal(items[0])
	case 2:
		return pgStringVal(items[0]), pgStringVal(items[1])
	default:
		return "", ""
	}
}

func pgStringVal(n *pg.Node) string {
	if s, ok := n.Node.(*pg.Node_String_); ok {
		return s.String_.Sval
	}
	return ""
}

// pgFKAction converts a pg_query FK action character to a human-readable string.
func pgFKAction(action string) string {
	switch action {
	case "a":
		return "NO ACTION"
	case "r":
		return "RESTRICT"
	case "c":
		return "CASCADE"
	case "n":
		return "SET NULL"
	case "d":
		return "SET DEFAULT"
	default:
		return ""
	}
}

package sqlparser

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
	"github.com/tkcrm/pgxgen/internal/sqlparser/sqliteparser"
)

type sqliteParser struct{}

func newSqliteParser() *sqliteParser {
	return &sqliteParser{}
}

func (p *sqliteParser) ParseSchema(files []string) (*catalog.Catalog, error) {
	cat := &catalog.Catalog{
		DefaultSchema: "main",
		Schemas: []*catalog.Schema{
			{Name: "main"},
		},
	}

	for _, file := range files {
		data, _, err := ReadMigration(file, "sqlite")
		if err != nil {
			return nil, err
		}

		stmts, err := sqliteParse(data)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", file, err)
		}

		for _, stmt := range stmts {
			switch n := stmt.(type) {
			case *sqliteCreateTable:
				p.handleCreateTable(cat, n)
			case *sqliteAlterTable:
				if err := p.handleAlterTable(cat, n); err != nil {
					return nil, fmt.Errorf("alter table in %s: %w", file, err)
				}
			case *sqliteDropTable:
				p.handleDropTable(cat, n)
			case *sqliteCreateIndex:
				p.handleCreateIndex(cat, n)
			case *sqliteDropIndex:
				p.handleDropIndex(cat, n)
			case *sqliteCreateView:
				p.handleCreateView(cat, n)
			case *sqliteDropView:
				p.handleDropView(cat, n)
			}
		}
	}

	return cat, nil
}

// sqliteStmt is a parsed SQLite statement.
type sqliteStmt any

type sqliteCreateTable struct {
	Schema       string
	Name         string
	IfNotExists  bool
	WithoutRowID bool
	Strict       bool
	Columns      []*catalog.Column
	PrimaryKey   *catalog.PrimaryKey
	ForeignKeys  []*catalog.ForeignKey
	Uniques      []*catalog.UniqueConstraint
	Checks       []*catalog.CheckConstraint
}

type sqliteAlterTable struct {
	Schema          string
	Table           string
	AddColumn       *catalog.Column
	AddColumnFKs    []*catalog.ForeignKey
	AddColumnChecks []*catalog.CheckConstraint
	DropColumn      string
	RenameTable     string
	RenameColumn    *sqliteRename
}

type sqliteRename struct {
	Table    bool
	SQLCName string
	OldName  string
	NewName  string
}

type sqliteDropTable struct {
	Schema string
	Name   string
}

type sqliteCreateIndex struct {
	Schema    string
	TableName string
	Index     *catalog.Index
}

type sqliteDropIndex struct {
	Schema string
	Name   string
}

type sqliteCreateView struct {
	Schema      string
	Name        string
	IfNotExists bool
	ColumnNames []string
	Query       string // raw SELECT text
	SelectCore  sqliteparser.ISelect_coreContext
}

type sqliteDropView struct {
	Schema string
	Name   string
}

type sqliteErrorListener struct {
	*antlr.DefaultErrorListener
	err string
}

func (el *sqliteErrorListener) SyntaxError(_ antlr.Recognizer, _ any, line, column int, msg string, _ antlr.RecognitionException) {
	el.err = fmt.Sprintf("line %d column %d: %s", line, column+1, msg)
}

// SQLite permits unparenthesized names (including double-quoted names)
// as string defaults. The grammar otherwise consumes DEFAULT and even a
// preceding NOT NULL as part of the type name. Keep the original token's
// text, position and quoting while exposing its literal role to ANTLR.
type sqliteDefaultLiteral struct{ antlr.Token }

func (sqliteDefaultLiteral) GetTokenType() int { return sqliteparser.SQLiteLexerSTRING_LITERAL }

type sqliteSchemaLexer struct {
	antlr.Lexer
	afterDefault bool
	afterSet     bool
}

func (l *sqliteSchemaLexer) NextToken() antlr.Token {
	tok := l.Lexer.NextToken()
	if tok.GetChannel() != antlr.TokenDefaultChannel {
		return tok
	}
	kind := tok.GetTokenType()
	if l.afterDefault && sqliteDefaultName(kind) {
		tok = sqliteDefaultLiteral{tok}
	}
	l.afterDefault = !l.afterSet && kind == sqliteparser.SQLiteLexerDEFAULT_
	l.afterSet = kind == sqliteparser.SQLiteLexerSET_
	return tok
}

// SQLite also accepts non-reserved keywords as names, e.g. DEFAULT no.
// Keep INSERT ... DEFAULT VALUES, FK SET DEFAULT and native literals intact.
func sqliteDefaultName(kind int) bool {
	switch kind {
	case sqliteparser.SQLiteLexerVALUES_, sqliteparser.SQLiteLexerNULL_, sqliteparser.SQLiteLexerTRUE_, sqliteparser.SQLiteLexerFALSE_,
		sqliteparser.SQLiteLexerCURRENT_DATE_, sqliteparser.SQLiteLexerCURRENT_TIME_, sqliteparser.SQLiteLexerCURRENT_TIMESTAMP_:
		return false
	}
	// The generated lexer groups all keywords immediately before IDENTIFIER.
	return kind >= sqliteparser.SQLiteLexerABORT_ && kind <= sqliteparser.SQLiteLexerIDENTIFIER
}

func sqliteParse(sql string) ([]sqliteStmt, error) {
	input := antlr.NewInputStream(sql)
	lexer := &sqliteSchemaLexer{Lexer: sqliteparser.NewSQLiteLexer(input)}
	stream := antlr.NewCommonTokenStream(lexer, 0)
	pp := sqliteparser.NewSQLiteParser(stream)
	el := &sqliteErrorListener{}
	pp.RemoveErrorListeners()
	pp.AddErrorListener(el)
	tree := pp.Parse()
	if el.err != "" {
		return nil, errors.New(el.err)
	}

	pctx, ok := tree.(*sqliteparser.ParseContext)
	if !ok {
		return nil, fmt.Errorf("expected ParseContext; got %T", tree)
	}

	var stmts []sqliteStmt
	for _, istmt := range pctx.AllSql_stmt_list() {
		list, ok := istmt.(*sqliteparser.Sql_stmt_listContext)
		if !ok {
			continue
		}
		for _, stmt := range list.AllSql_stmt() {
			converted, err := convertSqliteStmt(stmt)
			if err != nil {
				return nil, err
			}
			if converted != nil {
				stmts = append(stmts, converted)
			}
		}
	}

	return stmts, nil
}

func convertSqliteStmt(s sqliteparser.ISql_stmtContext) (sqliteStmt, error) {
	if ct := s.Create_table_stmt(); ct != nil {
		return convertSqliteCreateTable(ct)
	}
	if at := s.Alter_table_stmt(); at != nil {
		return convertSqliteAlterTable(at), nil
	}
	if dt := s.Drop_stmt(); dt != nil {
		return convertSqliteDropStmt(dt), nil
	}
	if ci := s.Create_index_stmt(); ci != nil {
		return convertSqliteCreateIndexStmt(ci), nil
	}
	if cv := s.Create_view_stmt(); cv != nil {
		return convertSqliteCreateView(cv), nil
	}

	return nil, nil
}

// With no declared type ANTLR can read the first constraint as a type
// name (e.g. GENERATED ALWAYS). Try the constraint rule at the same token
// and accept it only when it consumes the whole remainder of the column.
func sqliteUntypedConstraints(def *sqliteparser.Column_defContext) []sqliteparser.IColumn_constraintContext {
	start := def.Type_name().GetStart()
	switch start.GetTokenType() {
	case sqliteparser.SQLiteLexerDEFAULT_, sqliteparser.SQLiteLexerGENERATED_, sqliteparser.SQLiteLexerAS_,
		sqliteparser.SQLiteLexerNOT_, sqliteparser.SQLiteLexerCONSTRAINT_, sqliteparser.SQLiteLexerPRIMARY_,
		sqliteparser.SQLiteLexerUNIQUE_, sqliteparser.SQLiteLexerCHECK_, sqliteparser.SQLiteLexerCOLLATE_, sqliteparser.SQLiteLexerREFERENCES_:
	default:
		return nil
	}

	stream := def.GetParser().GetTokenStream()
	defer stream.Seek(stream.Index())
	stream.Seek(start.GetTokenIndex())
	parser := sqliteparser.NewSQLiteParser(stream)
	el := &sqliteErrorListener{}
	parser.RemoveErrorListeners()
	parser.AddErrorListener(el)
	var constraints []sqliteparser.IColumn_constraintContext
	for stream.Index() <= def.GetStop().GetTokenIndex() {
		pos := stream.Index()
		c := parser.Column_constraint()
		if el.err != "" || stream.Index() <= pos || c.GetStop().GetTokenIndex() > def.GetStop().GetTokenIndex() {
			return nil
		}
		constraints = append(constraints, c)
	}
	return constraints
}

func sqliteColumn(def *sqliteparser.Column_defContext) (*catalog.Column, []sqliteparser.IColumn_constraintContext) {
	col := &catalog.Column{Name: sqliteIdentifier(def.Column_name().GetText())}
	constraints := def.AllColumn_constraint()
	if typ := def.Type_name(); typ != nil {
		if recovered := sqliteUntypedConstraints(def); recovered != nil {
			constraints = recovered
		} else {
			col.Type = typ.GetText()
			col.FullType = typ.GetStart().GetInputStream().GetText(typ.GetStart().GetStart(), typ.GetStop().GetStop())
			return col, constraints
		}
	}
	col.SQLiteUntyped = true
	col.Type, col.FullType = "any", "any"
	return col, constraints
}

func convertSqliteCreateTable(n sqliteparser.ICreate_table_stmtContext) (*sqliteCreateTable, error) {
	ct := &sqliteCreateTable{
		IfNotExists: n.EXISTS_() != nil,
	}

	if n.Schema_name() != nil {
		ct.Schema = sqliteIdentifier(n.Schema_name().GetText())
	}
	ct.Name = sqliteIdentifier(n.Table_name().GetText())

	var autoIncrement bool
	var primaryKeys int
	for _, idef := range n.AllColumn_def() {
		def, ok := idef.(*sqliteparser.Column_defContext)
		if !ok {
			continue
		}

		col, constraints := sqliteColumn(def)

		// Process column constraints
		for _, ic := range constraints {
			constraint, ok := ic.(*sqliteparser.Column_constraintContext)
			if !ok {
				continue
			}
			if constraint.PRIMARY_() != nil {
				primaryKeys++
			}
			if constraint.AUTOINCREMENT_() != nil {
				// An inline DESC key is not a rowid alias. DESC on a
				// table-level primary key still permits AUTOINCREMENT.
				if order := constraint.Asc_desc(); order != nil && order.DESC_() != nil {
					return nil, fmt.Errorf("%s.%s: AUTOINCREMENT is not allowed on an inline DESC key", ct.Name, col.Name)
				}
				autoIncrement = true
			}
			sqliteProcessColumnConstraint(col, constraint, ct)
		}

		ct.Columns = append(ct.Columns, col)
	}

	// Process table constraints
	for _, itc := range n.AllTable_constraint() {
		tc, ok := itc.(*sqliteparser.Table_constraintContext)
		if !ok {
			continue
		}
		sqliteProcessTableConstraint(tc, ct)
		if tc.PRIMARY_() != nil {
			primaryKeys++
		}
		if tc.AUTOINCREMENT_() != nil {
			autoIncrement = true
		}
	}

	// Build PrimaryKey from inline column-level PK if no table-level PK was set
	if ct.PrimaryKey == nil {
		var pkCols []string
		for _, col := range ct.Columns {
			if col.IsPrimary {
				pkCols = append(pkCols, col.Name)
			}
		}
		if len(pkCols) > 0 {
			ct.PrimaryKey = &catalog.PrimaryKey{Columns: pkCols}
		}
	}

	if primaryKeys > 1 && ct.PrimaryKey != nil {
		ct.PrimaryKey.Unresolved = "multiple PRIMARY KEY declarations"
	}
	if autoIncrement && primaryKeys != 1 {
		return nil, fmt.Errorf("%s: multiple PRIMARY KEY constraints with AUTOINCREMENT", ct.Name)
	}
	if err := ct.resolveKey(n, autoIncrement); err != nil {
		return nil, err
	}
	return ct, nil
}

func (ct *sqliteCreateTable) resolveKey(n sqliteparser.ICreate_table_stmtContext, autoIncrement bool) error {
	for _, option := range n.AllTable_option() {
		ct.WithoutRowID = ct.WithoutRowID || option.WITHOUT_() != nil
		ct.Strict = ct.Strict || option.STRICT_() != nil
	}
	if autoIncrement && ct.WithoutRowID {
		return fmt.Errorf("%s: AUTOINCREMENT is not allowed on a WITHOUT ROWID table", ct.Name)
	}
	for i, col := range ct.Columns {
		if !col.IsPrimary {
			continue
		}
		// GetText concatenates adjacent names, so INT EGER would look like INTEGER.
		typ := n.Column_def(i).Type_name()
		col.RowIDAlias = !ct.WithoutRowID && !col.PrimaryKeyDesc && len(ct.PrimaryKey.Columns) == 1 &&
			typ != nil && len(typ.AllName()) == 1 && sqliteIdentifierEqual(sqliteOriginalName(col.Type), "INTEGER")
		// Ordinary rowid tables allow NULL in non-alias primary key columns.
		col.NotNull = col.NotNull || col.RowIDAlias || ct.WithoutRowID || ct.Strict
		if col.RowIDAlias && autoIncrement {
			col.AutoIncrement = true
			return nil
		}
	}
	if autoIncrement {
		return fmt.Errorf("%s: AUTOINCREMENT requires a single INTEGER PRIMARY KEY", ct.Name)
	}
	return nil
}

// sqliteProcessColumnConstraint extracts constraint info from a column-level constraint.
func sqliteProcessColumnConstraint(col *catalog.Column, c *sqliteparser.Column_constraintContext, ct *sqliteCreateTable) {
	if c.PRIMARY_() != nil && c.KEY_() != nil {
		col.IsPrimary = true
		col.SQLiteSQLCNotNull = true
		col.AutoIncrement = c.AUTOINCREMENT_() != nil
		col.PrimaryKeyDesc = c.Asc_desc() != nil && c.Asc_desc().DESC_() != nil
		return
	}
	if c.NOT_() != nil && c.NULL_() != nil {
		col.NotNull = true
		col.SQLiteSQLCNotNull = true
		return
	}
	if c.AS_() != nil {
		col.Generated = &catalog.GeneratedColumn{Expression: sqliteExpressionText(c.Expr()), Stored: c.STORED_() != nil}
		return
	}
	if c.DEFAULT_() != nil {
		if sn := c.Signed_number(); sn != nil {
			col.Default = sn.GetText()
		} else if lv := c.Literal_value(); lv != nil {
			col.Default = lv.GetText()
		} else if expr := c.Expr(); expr != nil {
			col.Default = "(" + sqliteExpressionText(expr) + ")"
		}
		return
	}
	name := ""
	if c.CONSTRAINT_() != nil && c.Name() != nil {
		name = sqliteIdentifier(c.Name().GetText())
	}
	if c.UNIQUE_() != nil {
		ct.Uniques = append(ct.Uniques, &catalog.UniqueConstraint{
			Name:    name,
			Columns: []string{col.Name},
		})
		return
	}
	if c.CHECK_() != nil {
		if expr := c.Expr(); expr != nil {
			ct.Checks = append(ct.Checks, &catalog.CheckConstraint{
				SQLiteOwner: col,
				Name:        name,
				Expression:  sqliteExpressionText(expr),
			})
		}
		return
	}
	if fkc := c.Foreign_key_clause(); fkc != nil {
		fk := sqliteParseForeignKeyClause(fkc)
		if fk != nil {
			fk.SQLiteOwner = col
			fk.Name = name
			fk.Columns = []string{col.Name}
			ct.ForeignKeys = append(ct.ForeignKeys, fk)
		}
	}
}

// SQLite permits parentheses and collations around a key column.
func sqlitePrimaryKeyName(idx sqliteparser.IIndexed_columnContext) (string, bool) {
	collated := idx.Collation_name() != nil
	var node antlr.Tree = idx.Column_name()
	if node == nil {
		node = idx.Expr()
	}
	for {
		switch value := node.(type) {
		case *sqliteparser.Column_nameContext:
			node = value.Any_name()
		case *sqliteparser.Any_nameContext:
			if value.Any_name() == nil {
				return sqliteIdentifier(value.GetText()), collated
			}
			node = value.Any_name()
		case *sqliteparser.Expr_qualified_column_nameContext:
			if value.Table_name() != nil {
				return value.GetText(), collated
			}
			node = value.Column_name()

		case *sqliteparser.Expr_listContext:
			if len(value.AllExpr()) != 1 {
				return value.GetText(), collated
			}
			node = value.Expr(0)
		case *sqliteparser.Expr_collateContext:
			collated = true
			node = value.Expr()
		case *sqliteparser.Expr_literalContext:
			return sqliteIdentifier(value.GetText()), collated
		default:
			return idx.GetText(), collated
		}
	}
}

// sqliteProcessTableConstraint extracts constraint info from a table-level constraint.
func sqliteProcessTableConstraint(tc *sqliteparser.Table_constraintContext, ct *sqliteCreateTable) {
	constraintName := ""
	if tc.CONSTRAINT_() != nil && tc.Name() != nil {
		constraintName = sqliteIdentifier(tc.Name().GetText())
	}

	if tc.PRIMARY_() != nil && tc.KEY_() != nil {
		pk := &catalog.PrimaryKey{Name: constraintName}
		for _, idx := range tc.AllIndexed_column() {
			name, collated := sqlitePrimaryKeyName(idx)
			pk.Columns = append(pk.Columns, name)
			if collated {
				// A NOCASE column with a BINARY primary key can contain both
				// 'x' and 'X', which a plain column equality would both match.
				pk.Unresolved = fmt.Sprintf("PRIMARY KEY column %q has an explicit COLLATE clause", name)
			}
		}
		ct.PrimaryKey = pk
		// Resolve nullability after table options and all constraints.
		for i, pkCol := range pk.Columns {
			for _, col := range ct.Columns {
				if sqliteIdentifierEqual(col.Name, pkCol) {
					pk.Columns[i] = col.Name
					col.IsPrimary = true
				}
			}
		}
		return
	}

	if tc.UNIQUE_() != nil {
		uc := &catalog.UniqueConstraint{Name: constraintName}
		for _, ic := range tc.AllIndexed_column() {
			if idx, ok := ic.(*sqliteparser.Indexed_columnContext); ok {
				if cn := idx.Column_name(); cn != nil {
					uc.Columns = append(uc.Columns, sqliteIdentifier(cn.GetText()))
				}
			}
		}
		ct.Uniques = append(ct.Uniques, uc)
		return
	}

	if tc.CHECK_() != nil {
		if expr := tc.Expr(); expr != nil {
			ct.Checks = append(ct.Checks, &catalog.CheckConstraint{
				Name:       constraintName,
				Expression: sqliteExpressionText(expr),
			})
		}
		return
	}

	if tc.FOREIGN_() != nil && tc.KEY_() != nil {
		fk := sqliteParseForeignKeyClause(tc.Foreign_key_clause())
		if fk != nil {
			fk.Name = constraintName
			for _, cn := range tc.AllColumn_name() {
				fk.Columns = append(fk.Columns, sqliteIdentifier(cn.GetText()))
			}
			ct.ForeignKeys = append(ct.ForeignKeys, fk)
		}
	}
}

// sqliteParseForeignKeyClause extracts FK details from a foreign_key_clause ANTLR node.
func sqliteParseForeignKeyClause(ctx sqliteparser.IForeign_key_clauseContext) *catalog.ForeignKey {
	fkc, ok := ctx.(*sqliteparser.Foreign_key_clauseContext)
	if !ok || fkc == nil {
		return nil
	}

	fk := &catalog.ForeignKey{}
	if ft := fkc.Foreign_table(); ft != nil {
		fk.RefTable = sqliteIdentifier(ft.GetText())
	}
	for _, cn := range fkc.AllColumn_name() {
		fk.RefColumns = append(fk.RefColumns, sqliteIdentifier(cn.GetText()))
	}

	// Parse ON DELETE / ON UPDATE actions by walking children
	children := fkc.GetChildren()
	for i := range children {
		tn, ok := children[i].(antlr.TerminalNode)
		if !ok {
			continue
		}
		if tn.GetSymbol().GetTokenType() != sqliteparser.SQLiteParserON_ {
			continue
		}
		// Next token should be DELETE_ or UPDATE_
		if i+1 >= len(children) {
			continue
		}
		nextTn, ok := children[i+1].(antlr.TerminalNode)
		if !ok {
			continue
		}
		isDelete := nextTn.GetSymbol().GetTokenType() == sqliteparser.SQLiteParserDELETE_
		isUpdate := nextTn.GetSymbol().GetTokenType() == sqliteparser.SQLiteParserUPDATE_
		if !isDelete && !isUpdate {
			continue
		}
		// Next token(s) should be the action
		action := sqliteParseAction(children, i+2)
		if isDelete {
			fk.OnDelete = action
		} else {
			fk.OnUpdate = action
		}
	}

	return fk
}

// sqliteParseAction extracts the action keyword(s) starting from index i in children.
func sqliteParseAction(children []antlr.Tree, i int) string {
	if i >= len(children) {
		return ""
	}
	tn, ok := children[i].(antlr.TerminalNode)
	if !ok {
		return ""
	}
	switch tn.GetSymbol().GetTokenType() {
	case sqliteparser.SQLiteParserCASCADE_:
		return "CASCADE"
	case sqliteparser.SQLiteParserRESTRICT_:
		return "RESTRICT"
	case sqliteparser.SQLiteParserSET_:
		if i+1 < len(children) {
			if next, ok := children[i+1].(antlr.TerminalNode); ok {
				switch next.GetSymbol().GetTokenType() {
				case sqliteparser.SQLiteParserNULL_:
					return "SET NULL"
				case sqliteparser.SQLiteParserDEFAULT_:
					return "SET DEFAULT"
				}
			}
		}
	case sqliteparser.SQLiteParserNO_:
		if i+1 < len(children) {
			if next, ok := children[i+1].(antlr.TerminalNode); ok {
				if next.GetSymbol().GetTokenType() == sqliteparser.SQLiteParserACTION_ {
					return "NO ACTION"
				}
			}
		}
	}
	return ""
}

func convertSqliteCreateIndexStmt(ctx sqliteparser.ICreate_index_stmtContext) *sqliteCreateIndex {
	n, ok := ctx.(*sqliteparser.Create_index_stmtContext)
	if !ok {
		return nil
	}

	ci := &sqliteCreateIndex{}
	if n.Schema_name() != nil {
		ci.Schema = sqliteIdentifier(n.Schema_name().GetText())
	}
	ci.TableName = sqliteIdentifier(n.Table_name().GetText())

	idx := &catalog.Index{
		IsUnique:    n.UNIQUE_() != nil,
		IfNotExists: n.EXISTS_() != nil,
	}
	if n.Index_name() != nil {
		idx.Name = sqliteIdentifier(n.Index_name().GetText())
	}
	for _, ic := range n.AllIndexed_column() {
		if idxCol, ok := ic.(*sqliteparser.Indexed_columnContext); ok {
			if idxCol.COLLATE_() != nil || idxCol.Asc_desc() != nil {
				if idx.Modifiers == nil {
					idx.Modifiers = make(map[int]string)
				}
				var suffix string
				if collation := idxCol.Collation_name(); collation != nil {
					suffix = " COLLATE " + collation.GetText()
				}
				if order := idxCol.Asc_desc(); order != nil {
					suffix += " " + order.GetText()
				}
				idx.Modifiers[len(idx.Columns)] = suffix
			}
			if cn := idxCol.Column_name(); cn != nil {
				idx.Columns = append(idx.Columns, sqliteIdentifier(cn.GetText()))
			} else if expr := idxCol.Expr(); expr != nil {
				if idx.Expressions == nil {
					idx.Expressions = make(map[int]bool)
				}
				idx.Expressions[len(idx.Columns)] = true
				idx.Columns = append(idx.Columns, sqliteExpressionText(expr))
			}
		}
	}
	if n.WHERE_() != nil && n.Expr() != nil {
		idx.Where = sqliteExpressionText(n.Expr())
	}

	ci.Index = idx
	return ci
}

func convertSqliteAlterTable(ctx sqliteparser.IAlter_table_stmtContext) *sqliteAlterTable {
	n, ok := ctx.(*sqliteparser.Alter_table_stmtContext)
	if !ok {
		return nil
	}

	at := &sqliteAlterTable{}

	if n.Schema_name() != nil {
		at.Schema = sqliteIdentifier(n.Schema_name().GetText())
	}
	if n.Table_name() != nil {
		at.Table = sqliteIdentifier(n.Table_name().GetText())
	}

	// ADD COLUMN
	if n.ADD_() != nil {
		if def, ok := n.Column_def().(*sqliteparser.Column_defContext); ok {
			col, constraints := sqliteColumn(def)

			// Process column constraints (including DEFAULT, FK, etc.)
			tempCT := &sqliteCreateTable{} // temporary holder for FK/unique/check
			for _, ic := range constraints {
				constraint, ok := ic.(*sqliteparser.Column_constraintContext)
				if !ok {
					continue
				}
				sqliteProcessColumnConstraint(col, constraint, tempCT)
			}
			at.AddColumn = col
			at.AddColumnFKs = tempCT.ForeignKeys
			at.AddColumnChecks = tempCT.Checks
		}
	}

	// DROP COLUMN
	if n.DROP_() != nil {
		cols := n.AllColumn_name()
		if len(cols) > 0 {
			at.DropColumn = sqliteIdentifier(cols[0].GetText())
		}
	}

	if n.New_table_name() != nil {
		at.RenameTable = sqliteIdentifier(n.New_table_name().GetText())
	} else if old, next := n.GetOld_column_name(), n.GetNew_column_name(); old != nil && next != nil {
		at.RenameColumn = &sqliteRename{
			OldName:  sqliteIdentifier(old.GetText()),
			NewName:  sqliteOriginalName(next.GetText()),
			SQLCName: sqliteIdentifier(next.GetText()),
		}
	}

	return at
}

func convertSqliteDropStmt(ctx sqliteparser.IDrop_stmtContext) sqliteStmt {
	n, ok := ctx.(*sqliteparser.Drop_stmtContext)
	if !ok {
		return nil
	}

	// DROP TABLE
	if n.TABLE_() != nil {
		dt := &sqliteDropTable{}
		if n.Schema_name() != nil {
			dt.Schema = sqliteIdentifier(n.Schema_name().GetText())
		}
		if n.Any_name() != nil {
			dt.Name = sqliteIdentifier(n.Any_name().GetText())
		}
		return dt
	}

	// DROP VIEW
	if n.VIEW_() != nil {
		dv := &sqliteDropView{}
		if n.Schema_name() != nil {
			dv.Schema = sqliteIdentifier(n.Schema_name().GetText())
		}
		if n.Any_name() != nil {
			dv.Name = sqliteIdentifier(n.Any_name().GetText())
		}
		return dv
	}

	// DROP INDEX
	if n.INDEX_() != nil {
		di := &sqliteDropIndex{}
		if n.Schema_name() != nil {
			di.Schema = sqliteIdentifier(n.Schema_name().GetText())
		}
		if n.Any_name() != nil {
			di.Name = sqliteIdentifier(n.Any_name().GetText())
		}
		return di
	}

	return nil
}

func (p *sqliteParser) handleCreateTable(cat *catalog.Catalog, ct *sqliteCreateTable) {
	schemaName := cmp.Or(ct.Schema, cat.DefaultSchema)

	schema := p.getOrCreateSchema(cat, schemaName)

	if ct.IfNotExists {
		for _, t := range schema.Tables {
			if sqliteIdentifierEqual(t.Name, ct.Name) {
				return
			}
		}
	}

	table := &catalog.Table{
		Name:         ct.Name,
		Schema:       schemaName,
		Columns:      ct.Columns,
		PrimaryKey:   ct.PrimaryKey,
		WithoutRowID: ct.WithoutRowID,
		Strict:       ct.Strict,
		ForeignKeys:  ct.ForeignKeys,
		Uniques:      ct.Uniques,
		Checks:       ct.Checks,
	}

	schema.Tables = append(schema.Tables, table)
}

func (p *sqliteParser) handleAlterTable(cat *catalog.Catalog, at *sqliteAlterTable) error {
	schemaName := cmp.Or(at.Schema, cat.DefaultSchema)

	table := p.findTable(cat, schemaName, at.Table)
	if table == nil {
		if at.RenameColumn != nil {
			return fmt.Errorf("table %q not found", at.Table)
		}
		return nil
	}
	if rename := at.RenameColumn; rename != nil {
		col, err := cat.RenameColumn(table, rename.OldName, rename.NewName, sqliteIdentifierEqual)
		if err != nil {
			return err
		}
		// sqlc folds unquoted SQLite names to lowercase even though SQLite
		// preserves their spelling in the schema.
		col.SQLCName = ""
		if rename.SQLCName != rename.NewName {
			col.SQLCName = rename.SQLCName
		}
		rename.rewriteExpressions(table)
		return p.renameViews(cat, table.Schema, table.Name, rename)
	}

	if at.AddColumn != nil {
		if at.AddColumn.AutoIncrement {
			return fmt.Errorf("%s.%s: cannot add an AUTOINCREMENT column with ALTER TABLE", table.Name, at.AddColumn.Name)
		}
		table.Columns = append(table.Columns, at.AddColumn)
		table.ForeignKeys = append(table.ForeignKeys, at.AddColumnFKs...)
		table.Checks = append(table.Checks, at.AddColumnChecks...)
	}

	if at.DropColumn != "" {
		for i, c := range table.Columns {
			if sqliteIdentifierEqual(c.Name, at.DropColumn) {
				// Column identity survives renames, but not a new ADD with the same name.
				table.Checks = slices.DeleteFunc(table.Checks, func(check *catalog.CheckConstraint) bool { return check.SQLiteOwner == c })
				table.ForeignKeys = slices.DeleteFunc(table.ForeignKeys, func(fk *catalog.ForeignKey) bool { return fk.SQLiteOwner == c })
				table.Columns = slices.Delete(table.Columns, i, i+1)
				break
			}
		}
	}

	if at.RenameTable != "" {
		rename := &sqliteRename{Table: true, OldName: table.Name, NewName: at.RenameTable}
		cat.RenameTable(table, at.RenameTable, sqliteIdentifierEqual)
		rename.rewriteExpressions(table)
		return p.renameViews(cat, table.Schema, rename.OldName, rename)
	}
	return nil
}

func (p *sqliteParser) handleCreateIndex(cat *catalog.Catalog, ci *sqliteCreateIndex) {
	schemaName := cmp.Or(ci.Schema, cat.DefaultSchema)

	table := p.findTable(cat, schemaName, ci.TableName)
	if table == nil {
		return
	}

	table.Indexes = append(table.Indexes, ci.Index)
}

func (p *sqliteParser) handleDropIndex(cat *catalog.Catalog, di *sqliteDropIndex) {
	schemaName := cmp.Or(di.Schema, cat.DefaultSchema)

	for _, s := range cat.Schemas {
		if sqliteIdentifierEqual(s.Name, schemaName) {
			for _, t := range s.Tables {
				for i, idx := range t.Indexes {
					if sqliteIdentifierEqual(idx.Name, di.Name) {
						t.Indexes = append(t.Indexes[:i], t.Indexes[i+1:]...)
						return
					}
				}
			}
		}
	}
}

func (p *sqliteParser) findTable(cat *catalog.Catalog, schemaName, tableName string) *catalog.Table {
	for _, s := range cat.Schemas {
		if sqliteIdentifierEqual(s.Name, schemaName) {
			for _, t := range s.Tables {
				if sqliteIdentifierEqual(t.Name, tableName) {
					return t
				}
			}
		}
	}
	return nil
}

func (p *sqliteParser) handleDropTable(cat *catalog.Catalog, dt *sqliteDropTable) {
	schemaName := cmp.Or(dt.Schema, cat.DefaultSchema)

	for _, s := range cat.Schemas {
		if sqliteIdentifierEqual(s.Name, schemaName) {
			for i, t := range s.Tables {
				if sqliteIdentifierEqual(t.Name, dt.Name) {
					s.Tables = append(s.Tables[:i], s.Tables[i+1:]...)
					return
				}
			}
		}
	}
}

func (p *sqliteParser) getOrCreateSchema(cat *catalog.Catalog, name string) *catalog.Schema {
	for _, s := range cat.Schemas {
		if sqliteIdentifierEqual(s.Name, name) {
			return s
		}
	}
	s := &catalog.Schema{Name: name}
	cat.Schemas = append(cat.Schemas, s)
	return s
}

func convertSqliteCreateView(ctx sqliteparser.ICreate_view_stmtContext) *sqliteCreateView {
	n, ok := ctx.(*sqliteparser.Create_view_stmtContext)
	if !ok {
		return nil
	}

	cv := &sqliteCreateView{
		IfNotExists: n.EXISTS_() != nil,
	}

	if n.Schema_name() != nil {
		cv.Schema = sqliteIdentifier(n.Schema_name().GetText())
	}
	if n.View_name() != nil {
		cv.Name = sqliteIdentifier(n.View_name().GetText())
	}

	// Explicit column names
	for _, cn := range n.AllColumn_name() {
		cv.ColumnNames = append(cv.ColumnNames, sqliteIdentifier(cn.GetText()))
	}

	// Extract raw SELECT text from original token stream
	if selStmt := n.Select_stmt(); selStmt != nil {
		selCtx := selStmt.(*sqliteparser.Select_stmtContext)
		start := selCtx.GetStart()
		stop := selCtx.GetStop()
		if start != nil && stop != nil {
			stream := start.GetTokenSource().GetInputStream()
			cv.Query = stream.GetText(start.GetStart(), stop.GetStop())
		}
		// Capture Select_core for column resolution
		if cores := selCtx.AllSelect_core(); len(cores) > 0 {
			cv.SelectCore = cores[0]
		}
	}

	return cv
}

func (p *sqliteParser) handleCreateView(cat *catalog.Catalog, cv *sqliteCreateView) {
	schemaName := cmp.Or(cv.Schema, cat.DefaultSchema)

	schema := p.getOrCreateSchema(cat, schemaName)

	if cv.IfNotExists {
		for _, v := range schema.Views {
			if sqliteIdentifierEqual(v.Name, cv.Name) {
				return
			}
		}
	}

	// Resolve columns from the query by looking up referenced tables
	columns := p.resolveViewColumns(cat, cv)

	schema.Views = append(schema.Views, &catalog.View{
		Name:            cv.Name,
		Schema:          schemaName,
		Columns:         columns,
		Query:           cv.Query,
		ExplicitColumns: cv.ColumnNames,
	})
}

func (p *sqliteParser) resolveViewColumns(cat *catalog.Catalog, cv *sqliteCreateView) []*catalog.Column {
	if cv.SelectCore == nil {
		return viewNames(nil, cv.ColumnNames)
	}
	sources := sqliteViewRanges(cat, cv.SelectCore.AllTable_or_subquery(), cv.SelectCore.Join_clause())

	var columns []*catalog.Column
	for _, rc := range cv.SelectCore.AllResult_column() {
		if rc.STAR() != nil {
			var table string
			if rc.Table_name() != nil {
				table = sqliteIdentifier(rc.Table_name().GetText())
			}
			columns = append(columns, sources.expand("", table)...)
			continue
		}

		col := &catalog.Column{Type: "any"}
		// Only AST identifiers distinguish qualifiers from dots in quoted names.
		if ref, ok := rc.Expr().(*sqliteparser.Expr_qualified_column_nameContext); ok {
			var schema, table string
			if ref.Schema_name() != nil {
				schema = sqliteIdentifier(ref.Schema_name().GetText())
			}
			if ref.Table_name() != nil {
				table = sqliteIdentifier(ref.Table_name().GetText())
			}
			name := sqliteIdentifier(ref.Column_name().GetText())
			if source := sources.column(schema, table, name); source != nil {
				col = source
			} else {
				col.Name = name
			}
		} else if rc.Expr() != nil {
			col.Name = rc.Expr().GetText()
		}
		if alias := rc.Column_alias(); alias != nil {
			col.Name = sqliteIdentifier(alias.GetText())
			col.SQLCName = ""
		}
		if col.Name == "" {
			col.Name = fmt.Sprintf("column%d", len(columns)+1)
		}
		columns = append(columns, col)
	}
	return viewNames(columns, cv.ColumnNames)
}

func sqliteViewRanges(cat *catalog.Catalog, items []sqliteparser.ITable_or_subqueryContext, join sqliteparser.IJoin_clauseContext) *viewSources {
	if join != nil {
		items = join.AllTable_or_subquery()
	}
	left := newViewSources("sqlite")
	for i, item := range items {
		var right *viewSources
		if item.Table_name() != nil {
			var schema, alias string
			if item.Schema_name() != nil {
				schema = sqliteIdentifier(item.Schema_name().GetText())
			}
			if item.Table_alias() != nil {
				alias = sqliteIdentifier(item.Table_alias().GetText())
			} else if item.Table_alias_fallback() != nil {
				alias = sqliteIdentifier(item.Table_alias_fallback().GetText())
			}
			right = viewRelation("sqlite", cat, schema, sqliteIdentifier(item.Table_name().GetText()), alias)
		} else {
			right = sqliteViewRanges(cat, item.AllTable_or_subquery(), item.Join_clause())
		}
		if join == nil || i == 0 {
			left.join(right, nil, false, false, false)
			continue
		}
		op := join.Join_operator(i - 1)
		parts := join.Join_constraint(i - 1).AllColumn_name()
		using := make([]string, 0, len(parts))
		for _, c := range parts {
			using = append(using, sqliteIdentifier(c.GetText()))
		}
		left.join(right, using, op.NATURAL_() != nil,
			op.RIGHT_() != nil || op.FULL_() != nil, op.LEFT_() != nil || op.FULL_() != nil)
	}
	return left
}

func (p *sqliteParser) handleDropView(cat *catalog.Catalog, dv *sqliteDropView) {
	schemaName := cmp.Or(dv.Schema, cat.DefaultSchema)

	for _, s := range cat.Schemas {
		if sqliteIdentifierEqual(s.Name, schemaName) {
			for i, v := range s.Views {
				if sqliteIdentifierEqual(v.Name, dv.Name) {
					s.Views = append(s.Views[:i], s.Views[i+1:]...)
					return
				}
			}
		}
	}
}

// SQLite folds ASCII only. Quoted "É" and "é" can name different columns.
func sqliteIdentifierEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	fold := func(c byte) byte {
		if 'A' <= c && c <= 'Z' {
			return c + ('a' - 'A')
		}
		return c
	}
	for i := range len(a) {
		if fold(a[i]) != fold(b[i]) {
			return false
		}
	}
	return true
}

func sqliteIdentifier(id string) string {
	name := sqliteOriginalName(id)
	if name == id {
		return strings.ToLower(id)
	}
	return name
}

func sqliteOriginalName(id string) string {
	if len(id) >= 2 {
		first, last := id[0], id[len(id)-1]
		switch {
		case first == '[' && last == ']':
			return id[1 : len(id)-1]
		case first == last && (first == '"' || first == '`' || first == '\''):
			quote := id[:1]
			return strings.ReplaceAll(id[1:len(id)-1], quote+quote, quote)
		}
	}
	return id
}

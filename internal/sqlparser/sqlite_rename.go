package sqlparser

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
	"github.com/tkcrm/pgxgen/internal/sqlparser/sqliteparser"
)

// GetText on an ANTLR rule drops hidden tokens, merging words like IS NOT.
func sqliteExpressionText(expr sqliteparser.IExprContext) string {
	start, stop := expr.GetStart(), expr.GetStop()
	return start.GetInputStream().GetText(start.GetStart(), stop.GetStop())
}

func (r *sqliteRename) rewriteExpressions(table *catalog.Table) {
	for _, col := range table.Columns {
		if col.Generated != nil {
			col.Generated.Expression = r.rewrite(col.Generated.Expression)
		}
	}
	for _, check := range table.Checks {
		check.Expression = r.rewrite(check.Expression)
	}
	for _, index := range table.Indexes {
		if index.Where != "" {
			index.Where = r.rewrite(index.Where)
		}
		for i := range index.Expressions {
			index.Columns[i] = r.rewrite(index.Columns[i])
		}
	}
}

// SQLite checks and index expressions refer only to the owning table. Replace
// column tokens in the parse tree, leaving function names and literals intact.
func (r *sqliteRename) rewrite(expr string) string {
	lexer := sqliteparser.NewSQLiteLexer(antlr.NewInputStream(expr))
	tokens := antlr.NewCommonTokenStream(lexer, antlr.TokenDefaultChannel)
	return r.apply(tokens, sqliteparser.NewSQLiteParser(tokens).Expr(), false)
}

func sqliteWalk(node antlr.Tree, visit func(antlr.Tree)) {
	visit(node)
	for _, child := range node.GetChildren() {
		sqliteWalk(child, visit)
	}
}

func (r *sqliteRename) apply(tokens antlr.TokenStream, root antlr.Tree, aliased bool) string {
	rewriter := antlr.NewTokenStreamRewriter(tokens)
	quoted := `"` + strings.ReplaceAll(r.NewName, `"`, `""`) + `"`
	sqliteWalk(root, func(node antlr.Tree) {
		var name antlr.ParserRuleContext
		switch n := node.(type) {
		case *sqliteparser.Table_nameContext:
			_, source := n.GetParent().(*sqliteparser.Table_or_subqueryContext)
			if r.Table && (!aliased || source) {
				name = n
			}
		case *sqliteparser.Expr_qualified_column_nameContext:
			if !r.Table {
				name = n.Column_name()
			}
		case *sqliteparser.Literal_valueContext:
			// TRUE and FALSE resolve to columns when declared by the table.
			if !r.Table && (n.TRUE_() != nil || n.FALSE_() != nil) {
				name = n
			}
		}
		if name != nil && sqliteIdentifierEqual(sqliteIdentifier(name.GetText()), r.OldName) {
			rewriter.ReplaceDefault(name.GetStart().GetTokenIndex(), name.GetStop().GetTokenIndex(), quoted)
		}
	})
	return rewriter.GetTextDefault()
}

func sqliteViewQuery(sql string) (*antlr.CommonTokenStream, sqliteparser.ISelect_stmtContext) {
	lexer := sqliteparser.NewSQLiteLexer(antlr.NewInputStream(sql))
	tokens := antlr.NewCommonTokenStream(lexer, antlr.TokenDefaultChannel)
	return tokens, sqliteparser.NewSQLiteParser(tokens).Select_stmt()
}

// A single source makes column references unambiguous. For joins and nested
// scopes, report the dependent view instead of emitting a stale definition.
func (p *sqliteParser) renameViews(cat *catalog.Catalog, schemaName, tableName string, rename *sqliteRename) error {
	for _, schema := range cat.Schemas {
		if !sqliteIdentifierEqual(schema.Name, schemaName) {
			continue
		}
		var changed []string
		var sources []string
		for _, view := range schema.Views {
			tokens, stmt := sqliteViewQuery(view.Query)
			var source *sqliteparser.Table_or_subqueryContext
			var selects, tables int
			sqliteWalk(stmt, func(node antlr.Tree) {
				switch n := node.(type) {
				case *sqliteparser.Select_coreContext:
					selects++
				case *sqliteparser.Table_or_subqueryContext:
					tables++
					if ref := n.Table_name(); ref != nil {
						name := sqliteIdentifier(ref.GetText())
						sources = append(sources, name)
						if sqliteIdentifierEqual(name, tableName) {
							source = n
						}
					}
				}
			})
			if source == nil {
				continue
			}
			if selects != 1 || tables != 1 || stmt.Order_by_stmt() != nil || stmt.Select_core(0).GROUP_() != nil {
				return fmt.Errorf("cannot safely rename %q in dependent view %q", rename.OldName, view.Name)
			}
			view.Query = rename.apply(tokens, stmt, source.Table_alias() != nil || source.Table_alias_fallback() != nil)
			if rename.Table || len(view.ExplicitColumns) > 0 {
				continue
			}
			_, rewritten := sqliteViewQuery(view.Query)
			cols := p.resolveViewColumns(cat, &sqliteCreateView{SelectCore: rewritten.Select_core(0)})
			for i, col := range cols {
				if i >= len(view.Columns) || view.Columns[i].Name != col.Name {
					changed = append(changed, view.Name)
					if view.SQLCColumns == nil {
						for _, old := range view.Columns {
							view.SQLCColumns = append(view.SQLCColumns, cmp.Or(old.SQLCName, old.Name))
						}
					}
					break
				}
			}
			view.Columns = cols
		}
		// A change to an implicit output name may invalidate another view.
		for _, name := range changed {
			for _, ref := range sources {
				if sqliteIdentifierEqual(ref, name) {
					return fmt.Errorf("cannot safely rename %q through dependent view %q", rename.OldName, name)
				}
			}
		}
	}
	return nil
}

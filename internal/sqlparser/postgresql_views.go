package sqlparser

import (
	"fmt"

	pg "github.com/sqlc-dev/oliphant"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
	"google.golang.org/protobuf/reflect/protopath"
	"google.golang.org/protobuf/reflect/protorange"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Wait for the final catalog so that CREATE OR REPLACE resolves dependencies
// against the surviving views, even when a later migration adds a namespace.
func finishPostgresViews(cat *catalog.Catalog, queries map[*catalog.View]*pg.Node) error {
	if len(queries) == 0 {
		return nil
	}
	type relation struct{ schema, name string }
	relations := make(map[relation]*catalog.View)
	for _, s := range cat.Schemas {
		for _, t := range s.Tables {
			relations[relation{s.Name, t.Name}] = nil
		}
		for _, v := range s.Views {
			relations[relation{s.Name, v.Name}] = v
		}
	}
	for _, s := range cat.Schemas {
		for _, v := range s.Views {
			query := queries[v]
			if query == nil {
				continue
			}
			opts := protorange.Options{Stable: true}
			err := opts.Range(query.ProtoReflect(), func(path protopath.Values) error {
				msg, ok := path.Index(-1).Value.Interface().(protoreflect.Message)
				if !ok {
					return nil
				}
				ref, ok := msg.Interface().(*pg.RangeVar)
				if !ok {
					return nil
				}
				schema := ref.Schemaname
				if schema == "" {
					if postgresCTEInScope(path, ref.Relname) {
						return nil
					}
					schema = cat.DefaultSchema
				}
				dep, exists := relations[relation{schema, ref.Relname}]
				if exists && len(cat.Schemas) > 1 {
					ref.Schemaname = schema
				}
				if dep != nil && dep != v {
					v.DependsOn = append(v.DependsOn, dep)
				}
				return nil
			}, nil)
			if err != nil {
				return fmt.Errorf("resolve view %q: %w", v.Name, err)
			}
			v.Query = deparseViewQuery(query)
		}
	}
	return nil
}

// A WITH name shadows a relation only where that CTE is visible. In a
// non-recursive definition its own name still refers to the outer scope.
func postgresCTEInScope(path protopath.Values, name string) bool {
	var current *pg.CommonTableExpr
	for i := path.Len() - 1; i >= 0; i-- {
		msg, ok := path.Index(i).Value.Interface().(protoreflect.Message)
		if !ok {
			continue
		}
		switch node := msg.Interface().(type) {
		case *pg.CommonTableExpr:
			current = node
		case *pg.SelectStmt:
			with := node.WithClause
			for _, cte := range with.GetCtes() {
				def := cte.GetCommonTableExpr()
				if !with.Recursive && def == current {
					break
				}
				if def.GetCtename() == name {
					return true
				}
			}
			current = nil
		}
	}
	return false
}

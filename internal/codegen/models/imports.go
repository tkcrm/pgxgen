package models

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"regexp"
	"strings"

	"github.com/tkcrm/pgxgen/internal/codegen/naming"
	"golang.org/x/mod/module"
)

// fieldType carries the selected override with the type it applies to.
// A package qualifier can differ from the final component of the import path.
type fieldType struct {
	name, importPath, qualifier string
	pointer, slice              bool
}

func sqlcFieldType(value any) fieldType {
	if spec, ok := value.(map[string]any); ok {
		name, _ := spec["type"].(string)
		imp, _ := spec["import"].(string)
		pkg, _ := spec["package"].(string)
		return fieldType{name: name, importPath: imp, qualifier: pkg, pointer: spec["pointer"] == true, slice: spec["slice"] == true}
	}
	name, _ := value.(string)
	typ := fieldType{name: name}
	// In scalar sqlc overrides the qualifier itself can be the entire
	// import path, for example fmt.Stringer.
	if pkg, _, ok := strings.CutLast(strings.TrimLeft(name, "*[]"), "."); ok && token.IsIdentifier(pkg) && knownTypeImports[pkg] == "" {
		typ.importPath = pkg
	}
	return typ
}

var (
	versionSegment = regexp.MustCompile(`^v[0-9]+$`)
	nonIdentifier  = regexp.MustCompile(`[^a-zA-Z0-9_]`)
)

// Match sqlc's package identifier for versioned paths and punctuation.
func packageName(imp string) string {
	name := path.Base(imp)
	if versionSegment.MatchString(name) && strings.Contains(imp, "/") {
		name = path.Base(path.Dir(imp))
	}
	if !token.IsIdentifier(name) {
		name = nonIdentifier.ReplaceAllString(strings.ToLower(name), "_")
	}
	return name
}

// Normalize [] and * before splitting a full package path from its Go type.
// Preserve complex local forms, such as map[string]time.Time, for Go's parser.
func (t fieldType) resolve(imports *modelImports) (string, error) {
	if t.name == "" {
		return "", errors.New("missing go_type")
	}
	base := strings.TrimLeft(t.name, "*[]")
	prefix := strings.TrimSuffix(t.name, base)
	pkg, name, qualified := strings.CutLast(base, ".")
	if qualified && strings.Contains(pkg, "/") {
		if t.importPath != "" && t.importPath != pkg {
			return "", fmt.Errorf("conflicting import paths %q and %q", t.importPath, pkg)
		}
		t.importPath = pkg
		base = name
		qualified = false
	}
	explicitAlias := t.qualifier != ""
	if t.importPath != "" {
		if qualified && token.IsIdentifier(pkg) {
			if t.qualifier != "" && t.qualifier != pkg {
				return "", fmt.Errorf("conflicting package names %q and %q", t.qualifier, pkg)
			}
			// A path ending in /wire can declare package events. Bind
			// the qualifier chosen by the model even when it matches the path.
			t.qualifier = pkg
			explicitAlias = true
		}
		if t.qualifier == "" {
			t.qualifier = packageName(t.importPath)
		}
		if !qualified {
			base = t.qualifier + "." + base
		}
	} else if t.qualifier != "" {
		return "", fmt.Errorf("go_type package %q requires an import", t.qualifier)
	}
	expr := prefix + base
	if t.pointer {
		expr = "*" + expr
	}
	if t.slice {
		expr = "[]" + expr
	}
	if !strings.Contains(expr, ".") {
		return expr, nil
	}
	tree, err := parser.ParseExpr(expr)
	if err != nil {
		return "", fmt.Errorf("invalid Go type %q: %w", expr, err)
	}
	for node := range ast.Preorder(tree) {
		selector, ok := node.(*ast.SelectorExpr)
		if !ok {
			continue
		}
		id, ok := selector.X.(*ast.Ident)
		if !ok {
			continue
		}
		imp := knownTypeImports[id.Name]
		if id.Name == t.qualifier {
			imp = t.importPath
		} else if id.Name == "pgtype" && imports.driver == "pgx/v4" {
			imp = "github.com/jackc/pgtype"
		}
		if err := imports.add(id.Name, imp, explicitAlias && id.Name == t.qualifier); err != nil {
			return "", err
		}
	}
	return expr, nil
}

var knownTypeImports = map[string]string{
	"time":   "time",
	"sql":    "database/sql",
	"uuid":   "github.com/google/uuid",
	"pgtype": "github.com/jackc/pgx/v5/pgtype",
	"netip":  "net/netip",
	"net":    "net",
	"json":   "encoding/json",
	"pqtype": "github.com/sqlc-dev/pqtype",
}

type packageImport struct {
	qualifier string
	alias     bool
}

type modelImports struct {
	driver string
	names  naming.Scope
	byPath map[string]packageImport
}

func (m *modelImports) add(qualifier, imp string, explicit bool) error {
	if imp == "" {
		return fmt.Errorf("unknown package %q in Go type: set import", qualifier)
	}
	if prev, ok := m.byPath[imp]; ok {
		if prev.qualifier != qualifier {
			return fmt.Errorf("conflicting package names %q and %q for import %q", prev.qualifier, qualifier, imp)
		}
		if explicit {
			prev.alias = true
			m.byPath[imp] = prev
		}
		return nil
	}
	if err := module.CheckImportPath(imp); err != nil {
		return err
	}
	if err := m.names.Declare(qualifier, "import "+imp); err != nil {
		return err
	}
	m.byPath[imp] = packageImport{qualifier: qualifier, alias: explicit || qualifier != path.Base(imp)}
	return nil
}

// Package naming converts SQL names into Go identifiers shared by pgxgen and sqlc.
package naming

import (
	"fmt"
	"go/token"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jinzhu/inflection"
)

// Identifier follows sqlc's default Go naming rules. Only the complete
// lowercase word "id" is an initialism. The rest of each word keeps its case.
func Identifier(name string) string {
	var out strings.Builder
	for _, part := range strings.FieldsFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if part == "id" {
			out.WriteString("ID")
			continue
		}
		first, size := utf8.DecodeRuneInString(part)
		if out.Len() == 0 && unicode.IsDigit(first) {
			out.WriteByte('_')
		}
		out.WriteRune(unicode.ToTitle(first))
		out.WriteString(part[size:])
	}
	return out.String()
}

// Renames maps SQL names to explicit Go identifiers from sqlc.overrides.rename.
type Renames map[string]string

func (r Renames) Resolve(name string) string {
	if explicit := r[name]; explicit != "" {
		return explicit
	}
	return Identifier(name)
}

// Qualified matches sqlc's model and enum keys for non-default schemas.
func Qualified(name, schema, defaultSchema string) string {
	if schema == "" || schema == defaultSchema {
		return name
	}
	return schema + "_" + name
}

// Singular mirrors sqlc's exceptions to the inflection library.
func Singular(name string) string {
	switch strings.ToLower(name) {
	case "campus", "meta", "metadata":
		return name
	case "calories":
		return "calorie"
	case "waves":
		return "wave"
	}
	return inflection.Singular(name)
}

// Scope records the SQL origin of each declaration in a Go scope.
type Scope map[string]string

func (s Scope) Declare(name, origin string) error {
	if !token.IsIdentifier(name) || name == "_" {
		return fmt.Errorf("invalid Go identifier %q for %q", name, origin)
	}
	if previous, ok := s[name]; ok {
		return fmt.Errorf("generated Go identifier %q conflicts between %q and %q", name, previous, origin)
	}
	s[name] = origin
	return nil
}

// DeclareExported checks names referenced from generated query packages.
func (s Scope) DeclareExported(name, origin string) error {
	if err := s.Declare(name, origin); err != nil {
		return err
	}
	if !token.IsExported(name) {
		return fmt.Errorf("unexported identifier %q for %q: set an exported name in sqlc.overrides.rename", name, origin)
	}
	return nil
}

// EnumValues uses sqlc's normalized enum keys for both renames and defaults.
// The type and its constants have independent rename entries.
func (r Renames) EnumValues(key string, labels []string) []string {
	seen := make(map[string]bool, len(labels))
	names := make([]string, len(labels))
	for i, label := range labels {
		part := strings.Map(func(ch rune) rune {
			switch {
			case strings.ContainsRune("-/:_", ch):
				return '_'
			case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9':
				return ch
			default:
				return -1
			}
		}, label)
		if strings.Trim(part, "_") == "" || seen[part] {
			part = fmt.Sprintf("value_%d", i)
		}
		seen[part] = true
		names[i] = r.Resolve(key + "_" + part)
	}
	return names
}

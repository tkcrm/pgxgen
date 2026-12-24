package models

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/sqlparser"
)

func TestMultilineModelComments(t *testing.T) {
	const sql = `
CREATE TABLE authors (id integer NOT NULL);
COMMENT ON TABLE authors IS $comment$Author
Second line with time.Time and sql.NullString.

Another paragraph.
package pretend
import "net"
type Injected struct{}
//go:embed secret
*/$comment$;
CREATE VIEW writers AS SELECT id FROM authors;
COMMENT ON VIEW writers IS 'Visible authors.
Line two.

Other details.';
CREATE TABLE books (id integer NOT NULL);
COMMENT ON TABLE books IS 'Published books.';
`
	for _, tc := range []struct {
		name, newline string
		swagger       bool
	}{
		{"lf", "\n", false},
		{"crlf", "\r\n", true},
		{"cr", "\r", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "schema.sql")
			require.NoError(t, os.WriteFile(path, []byte(strings.ReplaceAll(sql, "\n", tc.newline)), 0o600))
			parser, err := sqlparser.NewParser("postgresql")
			require.NoError(t, err)
			cat, err := parser.ParseSchema([]string{path})
			require.NoError(t, err)
			cfg := &config.SchemaConfig{Engine: "postgresql", Models: &config.ModelsConfig{
				PackageName: "models", SqlPackage: "database/sql", IncludeStructComments: tc.swagger,
			}, Sqlc: &config.SqlcConfig{Overrides: &config.SqlcOverridesConfig{Rename: map[string]string{"author": "Contributor"}}}}
			data, err := Generate(cfg, cat)
			require.NoError(t, err)
			src := string(data)
			require.Contains(t, src, `// Contributor Author
// Second line with time.Time and sql.NullString.
//
// Another paragraph.
// package pretend
// import "net"
// type Injected struct{}
// //go:embed secret
// */
type Contributor struct {`)
			require.Contains(t, src, `// Writer Visible authors.
// Line two.
//
// Other details.
type Writer struct {`)
			require.Contains(t, src, "// Book Published books.\ntype Book struct {")
			require.NotContains(t, src, "\r")
			require.NotContains(t, src, "import (")
			require.Equal(t, tc.swagger, strings.Contains(src, "} // @name Contributor"))
			require.Equal(t, tc.swagger, strings.Contains(src, "} // @name Writer"))
			buildModelPackage(t, data, map[string]string{"models/extra.go": "package models\n\ntype Injected struct{}\n"})
		})
	}
}

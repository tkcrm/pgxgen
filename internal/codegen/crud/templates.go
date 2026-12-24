package crud

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
)

//go:embed templates
var embeddedTemplates embed.FS

// getTemplate returns the template content for the given engine and method.
// It first checks the custom template dir, then falls back to embedded.
func (g *Generator) getTemplate(methodName string) (string, error) {
	engineName := g.eng.Name()
	fileName := methodName + ".sql.tmpl"

	// Check custom templates first
	if g.templateDir != "" {
		customPath := filepath.Join(g.templateDir, engineName, fileName)
		if data, err := os.ReadFile(customPath); err == nil {
			return string(data), nil
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("read custom template: %w", err)
		}
	}

	// Fall back to embedded templates
	path := fmt.Sprintf("templates/%s/%s", engineName, fileName)
	data, err := embeddedTemplates.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("template not found: %s/%s: %w", engineName, fileName, err)
	}

	return string(data), nil
}

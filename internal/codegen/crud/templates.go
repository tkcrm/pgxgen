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
	if data, found, err := g.customTemplate(methodName); found || err != nil {
		return data, err
	}
	engineName := g.eng.Name()
	fileName := methodName + ".sql.tmpl"
	path := fmt.Sprintf("templates/%s/%s", engineName, fileName)
	data, err := embeddedTemplates.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("template not found: %s/%s: %w", engineName, fileName, err)
	}

	return string(data), nil
}

func (g *Generator) customTemplate(method string) (string, bool, error) {
	if g.templateDir == "" {
		return "", false, nil
	}
	path := filepath.Join(g.templateDir, g.eng.Name(), method+".sql.tmpl")
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read custom template: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", false, fmt.Errorf("expected a regular template file at %q", path)
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read custom template: %w", err)
	}
	return string(data), true, nil
}

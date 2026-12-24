package crud

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
)

//go:embed templates
var embeddedTemplates embed.FS

// Keep the template path and bytes together so explain and generation see
// the same source, even when an override is replaced during rendering.
func (g *Generator) prepareMethod(key, name string, data *TemplateData) (Method, error) {
	m := Method{Key: key, Template: name, Data: data}
	if g.templateDir == "" {
		return m, nil
	}
	path := filepath.Join(g.templateDir, g.eng.Name(), name+".sql.tmpl")
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return m, nil
	}
	if err != nil {
		return m, fmt.Errorf("read custom template: %w", err)
	}
	if !info.Mode().IsRegular() {
		return m, fmt.Errorf("expected a regular template file at %q", path)
	}
	content, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return m, nil
	}
	if err != nil {
		return m, fmt.Errorf("read custom template: %w", err)
	}
	m.CustomPath, m.customSQL = path, string(content)
	return m, nil
}

func (g *Generator) getTemplate(method Method) (string, error) {
	if method.CustomPath != "" {
		return method.customSQL, nil
	}
	engineName := g.eng.Name()
	fileName := method.Template + ".sql.tmpl"
	path := fmt.Sprintf("templates/%s/%s", engineName, fileName)
	data, err := embeddedTemplates.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("template not found: %s/%s: %w", engineName, fileName, err)
	}

	return string(data), nil
}

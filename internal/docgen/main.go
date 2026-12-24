// Command docgen updates or checks the documentation maintained by make docs.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tkcrm/pgxgen/internal/config/example"
)

var engines = []string{"postgresql", "mysql", "sqlite"}

// Preserve the filenames used by existing skill installations.
var guides = []struct{ source, reference string }{
	{"configuration.md", "config.md"},
	{"crud.md", "crud-methods.md"},
	{"models.md", "type-mapping.md"},
	{"cli.md", "cli.md"},
}

func main() {
	check := flag.Bool("check", false, "report stale files without writing")
	flag.Parse()
	if err := syncDocs(".", *check); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func syncDocs(root string, check bool) error {
	var problems []error
	for _, engine := range engines {
		var buf bytes.Buffer
		if err := example.Write(&buf, engine); err != nil {
			return err
		}
		path := filepath.Join(root, "docs", "examples", engine+".yaml")
		problems = append(problems, syncFile(path, buf.Bytes(), check))
	}
	for _, guide := range guides {
		data, err := os.ReadFile(filepath.Join(root, "docs", guide.source))
		if err != nil {
			return err
		}
		header := fmt.Sprintf("<!-- Generated from docs/%s by make docs. DO NOT EDIT. -->\n\n", guide.source)
		path := filepath.Join(root, "skills", "pgxgen", "references", guide.reference)
		problems = append(problems, syncFile(path, append([]byte(header), data...), check))
	}
	return errors.Join(problems...)
}

func syncFile(path string, data []byte, check bool) error {
	current, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && bytes.Equal(current, data) {
		return nil
	}
	if check {
		return fmt.Errorf("%s is missing or out of date. Run make docs", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

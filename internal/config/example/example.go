// Package example supplies the same engine defaults to init, example and the docs.
package example

import (
	_ "embed"
	"fmt"
	"io"
	"text/template"
)

//go:embed pgxgen.yaml.tmpl
var source string

var configTemplate = template.Must(template.New("pgxgen.yaml").Parse(source))

type Defaults struct {
	Engine     string
	SQLPackage string
	Returning  bool
}

func ForEngine(engine string) (Defaults, error) {
	switch engine {
	case "postgresql":
		return Defaults{Engine: engine, SQLPackage: "pgx/v5", Returning: true}, nil
	case "mysql", "sqlite":
		return Defaults{Engine: engine, SQLPackage: "database/sql"}, nil
	default:
		return Defaults{}, fmt.Errorf("unsupported engine %q (choose postgresql, mysql or sqlite)", engine)
	}
}

func Write(w io.Writer, engine string) error {
	defaults, err := ForEngine(engine)
	if err != nil {
		return err
	}
	return configTemplate.Execute(w, defaults)
}

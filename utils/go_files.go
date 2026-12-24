package utils

import (
	"go/build"
	"os"
	"path/filepath"
	"regexp"

	"github.com/tkcrm/pgxgen/internal/gopackage"
	"golang.org/x/tools/imports"
)

func GetGoPackageNameForFile(path, fileName string) (string, error) {
	return gopackage.File(filepath.Join(path, fileName))
}

func GetGoPackageNameForDir(path string) (string, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return "", err
	}
	pkg, err := gopackage.Find(path, entries, "")
	if err == nil && pkg == "" {
		return "", &build.NoGoError{Dir: path}
	}
	return pkg, err
}

func GetGoImportsFromFile(data string) []string {
	res := []string{}
	r := regexp.MustCompile(`import (\"\w+\")`)
	r2 := regexp.MustCompile(`(?sm)^import \(\s(([^\)]+)\s)+\)`)

	if r.MatchString(data) {
		matches := r.FindStringSubmatch(data)
		if len(matches) > 1 {
			res = matches[1:]
		}
	}

	if r2.MatchString(data) {
		matches := r2.FindStringSubmatch(data)
		if len(matches) == 3 {
			packageImports := matches[2]
			re2 := regexp.MustCompile(`(\s+(.*)\n?)`)
			rs2 := re2.FindAllStringSubmatch(packageImports, -1)
			imports := make([]string, 0, len(rs2))
			for _, item := range rs2 {
				imports = append(imports, item[2])
			}

			res = imports
		}
	}

	return res
}

func UpdateGoImports(data []byte) ([]byte, error) {
	return imports.Process("", data, nil)
}

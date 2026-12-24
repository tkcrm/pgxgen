// Package gopackage discovers Go package names without loading dependencies.
package gopackage

import (
	"errors"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
)

// File reads the package clause even when the rest of the file is incomplete.
func File(path string) (string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.PackageClauseOnly|parser.DeclarationErrors|parser.SkipObjectResolution)
	if err != nil {
		return "", err
	}
	return file.Name.Name, nil
}

// Find returns an empty name when no files apply to the current build.
// A generator may exclude its own previous output by filename.
func Find(dir string, entries []os.DirEntry, exclude string) (string, error) {
	ctx, err := buildContext(os.Getenv("GOFLAGS"))
	if err != nil {
		return "", err
	}
	var pkg, first string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || name == exclude || !strings.HasSuffix(name, ".go") {
			continue
		}
		match, err := ctx.MatchFile(dir, name)
		if err != nil {
			return "", err
		}
		if !match {
			continue
		}
		current, err := File(filepath.Join(dir, name))
		if err != nil {
			return "", err
		}
		// Follow go/build for documentation files and external tests.
		if current == "documentation" {
			continue
		}
		if strings.HasSuffix(name, "_test.go") && current != pkg {
			current = strings.TrimSuffix(current, "_test")
		}
		if pkg == "" {
			pkg, first = current, name
		} else if pkg != current {
			return "", &build.MultiplePackageError{
				Dir: dir, Packages: []string{pkg, current}, Files: []string{first, name},
			}
		}
	}
	return pkg, nil
}

// Respect explicit -tags flags in the process environment without running
// the go command or changing the global build context.
func buildContext(flags string) (build.Context, error) {
	ctx := build.Default
	args, err := splitFlags(flags)
	if err != nil {
		return ctx, err
	}
	for _, arg := range args {
		flag, value, ok := strings.Cut(arg, "=")
		if !ok || (flag != "-tags" && flag != "--tags") {
			continue
		}
		// The last occurrence wins. Go also accepts a quoted space-separated list.
		if strings.ContainsAny(value, " '") {
			ctx.BuildTags, err = splitFlags(value)
			if err != nil {
				return ctx, err
			}
		} else {
			ctx.BuildTags = strings.Split(value, ",")
		}
	}
	return ctx, nil
}

// GOFLAGS allows single or double quotes around a whole argument.
// In particular, a quoted -ldflags value may contain text like -tags=foo.
func splitFlags(s string) ([]string, error) {
	const space = " \t\r\n"
	var args []string
	for s = strings.TrimLeft(s, space); s != ""; s = strings.TrimLeft(s, space) {
		if s[0] == '"' || s[0] == '\'' {
			arg, rest, ok := strings.Cut(s[1:], s[:1])
			if !ok {
				return nil, errors.New("unclosed quote in GOFLAGS")
			}
			args = append(args, arg)
			s = rest
			continue
		}
		i := strings.IndexAny(s, space)
		if i < 0 {
			return append(args, s), nil
		}
		args = append(args, s[:i])
		s = s[i:]
	}
	return args, nil
}

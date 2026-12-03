package main

import (
	"context"
	"os"
	"runtime/debug"

	pgxcli "github.com/tkcrm/pgxgen/internal/cli"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

// version is set with -ldflags "-X main.version=<tag>" by GoReleaser and the
// Homebrew formula. Builds that do not set it fall back to the module version
// in the build info, which `go install ...@vX.Y.Z` records.
var version = ""

func main() {
	l := logger.New()

	app := pgxcli.NewApp(resolveVersion(version))
	if err := app.Run(context.Background(), os.Args); err != nil {
		l.Fatalf("error: %s", err)
	}
}

func resolveVersion(ldflagsVersion string) string {
	if ldflagsVersion != "" {
		return ldflagsVersion
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

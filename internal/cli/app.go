package cli

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/tkcrm/pgxgen/internal/codegen"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/config/example"
	"github.com/tkcrm/pgxgen/internal/ddlgen"
	"github.com/tkcrm/pgxgen/internal/sqlfmt"
	"github.com/tkcrm/pgxgen/internal/sqlfmt/formatters"
	"github.com/tkcrm/pgxgen/internal/sqlfmt/lexer"
	"github.com/tkcrm/pgxgen/internal/sqlparser"
	"github.com/tkcrm/pgxgen/internal/updater"
	"github.com/tkcrm/pgxgen/internal/watcher"
	"github.com/tkcrm/pgxgen/pkg/logger"
	"github.com/urfave/cli/v3"
)

// NewApp creates the pgxgen CLI application.
func NewApp(version string) *cli.Command {
	l := logger.New()

	return &cli.Command{
		Name:    "pgxgen",
		Version: fmt.Sprintf("\nrelease: %s\ngo version: %s", version, runtime.Version()),
		Usage:   "Generate Go models and DB CRUD from SQL schema",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:  "config",
				Usage: "Path to pgxgen.yaml",
				Value: "pgxgen.yaml",
			},
		},
		Commands: []*cli.Command{
			newGenerateCmd(l),
			newCheckCmd(l),
			newExplainCmd(l),
			newSchemaCmd(l),
			newMigrateCmd(),
			newValidateCmd(l),
			newInitCmd(l),
			newWatchCmd(l),
			newExampleCmd(l),
			newFmtCmd(l, os.ReadFile),
			newVersionCmd(version),
			newUpdateCmd(l, version),
		},
	}
}

// loadV2Config loads the v2 config from the CLI context.
func loadV2Config(cmd *cli.Command) (*config.V2Config, error) {
	configPath := cmd.String("config")
	cfg, err := config.LoadV2Config(configPath)
	if err != nil {
		return nil, fmt.Errorf("load config error: %w", err)
	}
	return cfg, nil
}

func runGenerate(ctx context.Context, cmd *cli.Command, l logger.Logger, targets []string) error {
	if cmd.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q\nusage: pgxgen generate [all|crud|models|constants] [--dry-run] [--debug]", cmd.Args().First())
	}
	configPath := cmd.String("config")
	cfg, err := loadV2Config(cmd)
	if err != nil {
		return err
	}

	dryRun := cmd.Bool("dry-run")
	debug := cmd.Bool("debug")
	// Every writing stage must be able to roll back an interrupted publication.
	if !dryRun {
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt)
		defer stop()
	}
	orch := codegen.NewOrchestrator(l, cfg, configPath)
	_, err = orch.Generate(ctx, codegen.GenerateOpts{
		DryRun:  dryRun,
		Debug:   debug,
		Targets: targets,
	})
	return err
}

// Keep read-only reports deterministic by omitting progress and elapsed times.
type checkLogger struct{ logger.Logger }

func (checkLogger) Info(...any)          {}
func (checkLogger) Infof(string, ...any) {}

func newExplainCmd(l logger.Logger) *cli.Command {
	return &cli.Command{
		Name:      "explain",
		Usage:     "Show effective settings, SQL and Go output for a configured table",
		ArgsUsage: "schema.[namespace.]table",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.NArg() != 1 {
				return errors.New("usage: pgxgen explain schema.table or schema.namespace.table")
			}
			ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
			defer stop()
			cfg, err := loadV2Config(cmd)
			if err != nil {
				return err
			}
			orch := codegen.NewOrchestrator(checkLogger{l}, cfg, cmd.String("config"))
			report, err := orch.Explain(ctx, cmd.Args().First())
			if err != nil {
				return fmt.Errorf("explain: %w", err)
			}
			_, err = fmt.Fprint(cmd.Root().Writer, report)
			return err
		},
	}
}

func newCheckCmd(l logger.Logger) *cli.Command {
	return &cli.Command{
		Name:  "check",
		Usage: "Check generated files for drift without modifying the project",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.NArg() != 0 {
				return errors.New("check takes no arguments")
			}
			ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
			defer stop()
			cfg, err := loadV2Config(cmd)
			if err != nil {
				return err
			}
			orch := codegen.NewOrchestrator(checkLogger{l}, cfg, cmd.String("config"))
			changes, err := orch.Check(ctx)
			if err != nil {
				return fmt.Errorf("check failed: %w", err)
			}
			out := cmd.Root().Writer
			if len(changes) == 0 {
				_, err = fmt.Fprintln(out, "generated files are up to date")
				return err
			}
			for _, change := range changes {
				if _, err := fmt.Fprintln(out, change.Kind, change.Path); err != nil {
					return err
				}
			}
			return errors.New("generated files out of date")
		},
	}
}

func newGenerateCmd(l logger.Logger) *cli.Command {
	dryRunFlag := &cli.BoolFlag{
		Name:  "dry-run",
		Usage: "Preview changes without writing files",
	}
	debugFlag := &cli.BoolFlag{
		Name:  "debug",
		Usage: "Show detailed timing for each generation step",
	}
	commonFlags := []cli.Flag{dryRunFlag, debugFlag}

	return &cli.Command{
		Name:  "generate",
		Usage: "Generate code from schema",
		Flags: commonFlags,
		Commands: []*cli.Command{
			{
				Name:  "crud",
				Usage: "Generate CRUD SQL queries",
				Flags: commonFlags,
				Action: func(ctx context.Context, cmd *cli.Command) error {
					return runGenerate(ctx, cmd, l, []string{"crud"})
				},
			},
			{
				Name:  "models",
				Usage: "Generate Go models from SQL schema",
				Flags: commonFlags,
				Action: func(ctx context.Context, cmd *cli.Command) error {
					return runGenerate(ctx, cmd, l, []string{"models"})
				},
			},
			{
				Name:  "constants",
				Usage: "Generate Go constants for table/column names",
				Flags: commonFlags,
				Action: func(ctx context.Context, cmd *cli.Command) error {
					return runGenerate(ctx, cmd, l, []string{"constants"})
				},
			},
			{
				Name:  "all",
				Usage: "Generate everything (crud + models + sqlc + constants)",
				Flags: commonFlags,
				Action: func(ctx context.Context, cmd *cli.Command) error {
					return runGenerate(ctx, cmd, l, nil)
				},
			},
		},
		// Default action: generate all
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return runGenerate(ctx, cmd, l, nil)
		},
	}
}

func newSchemaCmd(_ logger.Logger) *cli.Command {
	return &cli.Command{
		Name:      "schema",
		Usage:     "Output consolidated DDL from all migrations",
		ArgsUsage: "<path>",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "engine",
				Aliases: []string{"e"},
				Usage:   "Database engine (postgresql, sqlite)",
				Value:   "postgresql",
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.NArg() < 1 {
				return errors.New("path argument is required\nusage: pgxgen schema <path> [--engine <engine>]")
			}
			dir := cmd.Args().First()
			engine := cmd.String("engine")

			files, err := sqlparser.ResolveSchemaFiles(dir)
			if err != nil {
				return fmt.Errorf("resolve schema files: %w", err)
			}

			parser, err := sqlparser.NewParser(engine)
			if err != nil {
				return err
			}

			cat, err := parser.ParseSchema(files)
			if err != nil {
				return fmt.Errorf("parse schema: %w", err)
			}

			gen, err := ddlgen.New(engine)
			if err != nil {
				return err
			}

			ddl, err := gen.Generate(cat)
			if err != nil {
				return fmt.Errorf("generate DDL: %w", err)
			}

			fmt.Print(ddl)
			return nil
		},
	}
}

func newMigrateCmd() *cli.Command {
	return &cli.Command{
		Name:  "migrate",
		Usage: "Migrate pgxgen.yaml from v1 to v2",
		Description: config.V1MigrationSupport + `
By default, write v2 YAML to standard output and keep the original file.
Save the preview beside the original under a new name, then run
pgxgen --config new.yaml validate before using --in-place.
To restore v1, save any v2 edits and copy the .v1.bak file over the config.`,
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:  "in-place",
				Usage: "Replace the v1 config after creating a new .v1.bak backup",
			},
			&cli.StringFlag{
				Name:  "sqlc-config",
				Usage: "Path to sqlc.yaml (default: optional file next to the pgxgen config)",
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			pgxgenPath := cmd.String("config")
			sqlcPath := cmd.String("sqlc-config")
			if !cmd.IsSet("sqlc-config") {
				sqlcPath = filepath.Join(filepath.Dir(pgxgenPath), "sqlc.yaml")
				if _, err := os.Lstat(sqlcPath); errors.Is(err, os.ErrNotExist) {
					sqlcPath = ""
				}
			} else if strings.TrimSpace(sqlcPath) == "" {
				return errors.New("--sqlc-config requires a nonempty path")
			}

			if cmd.Bool("in-place") {
				if err := migrateInPlace(pgxgenPath, sqlcPath, os.Rename); err != nil {
					return fmt.Errorf("migration failed: %w", err)
				}
				report := fmt.Appendf(nil, "v2 config written to %s (backup saved to %s.v1.bak)\n", pgxgenPath, pgxgenPath)
				if err := writeMigrationOutput(cmd.ErrWriter, report); err != nil {
					return fmt.Errorf("config replaced but could not report backup location: %w", err)
				}
				return nil
			}

			v2yaml, err := config.MigrateV1ToV2(pgxgenPath, sqlcPath)
			if err != nil {
				return fmt.Errorf("migration failed: %w", err)
			}
			if err := writeMigrationOutput(cmd.Writer, v2yaml); err != nil {
				return fmt.Errorf("write v2 config: %w", err)
			}
			return nil
		},
	}
}

func newValidateCmd(l logger.Logger) *cli.Command {
	return &cli.Command{
		Name:  "validate",
		Usage: "Validate config and SQL schema",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			cfg, err := loadV2Config(cmd)
			if err != nil {
				return err
			}

			orch := codegen.NewOrchestrator(l, cfg, cmd.String("config"))
			if err := orch.ValidateContext(ctx); err != nil {
				return err
			}
			l.Info("config is valid")
			return nil
		},
	}
}

func newInitCmd(l logger.Logger) *cli.Command {
	return &cli.Command{
		Name:  "init",
		Usage: "Create pgxgen.yaml interactively",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			configPath := cmd.String("config")
			if _, err := os.Stat(configPath); err == nil {
				return fmt.Errorf("%s already exists. Delete it first or use a different path", configPath)
			}

			reader := bufio.NewReader(cmd.Root().Reader)
			ask := func(question, fallback string) (string, error) {
				if _, err := fmt.Fprintf(cmd.Root().Writer, "%s [%s]: ", question, fallback); err != nil {
					return "", fmt.Errorf("write prompt: %w", err)
				}
				answer, err := reader.ReadString('\n')
				if err != nil && !errors.Is(err, io.EOF) {
					return "", fmt.Errorf("read answer: %w", err)
				}
				return cmp.Or(strings.TrimSpace(answer), fallback), nil
			}

			engine, err := ask("Database engine (postgresql/mysql/sqlite)", "postgresql")
			if err != nil {
				return err
			}
			defaults, err := example.ForEngine(engine)
			if err != nil {
				return err
			}
			schemaDir, err := ask("Schema directory", "sql/migrations/"+engine)
			if err != nil {
				return err
			}
			queriesPrefix, err := ask("Queries directory prefix", "sql/queries/"+engine)
			if err != nil {
				return err
			}
			outputPrefix, err := ask("Output directory prefix", "internal/store/repos")
			if err != nil {
				return err
			}
			modelsAnswer, err := ask("Generate Go models? (y/n)", "y")
			if err != nil {
				return err
			}
			sqlcAnswer, err := ask("Use sqlc for query code generation? (y/n)", "y")
			if err != nil {
				return err
			}

			modelsSection := ""
			if strings.EqualFold(modelsAnswer, "y") || strings.EqualFold(modelsAnswer, "yes") {
				modelsSection = `
    models:
      output_dir: internal/models
      output_file_name: models_gen.go
      package_name: models
      sql_package: ` + defaults.SQLPackage + `
      emit_json_tags: true
      emit_db_tags: true`
			}

			sqlcSection := ""
			if strings.EqualFold(sqlcAnswer, "y") || strings.EqualFold(sqlcAnswer, "yes") {
				sqlcSection = `
    sqlc:
      defaults:
        sql_package: ` + defaults.SQLPackage + `
        emit_interface: true
        emit_json_tags: true
        emit_db_tags: true
        emit_empty_slices: true
        emit_result_struct_pointers: true
        emit_enum_valid_method: true
        emit_all_enum_values: true`
			}

			returning := ""
			if defaults.Returning {
				returning = `
            returning: "*"`
			}
			yaml := fmt.Sprintf(`version: "2"

schemas:
  - name: main
    engine: %s
    schema_dir: %q
%s%s
    defaults:
      queries_dir_prefix: %q
      output_dir_prefix: %q
      crud:
        exclude_table_name: true
        methods:
          create:
            skip_columns: [id, updated_at]
            column_values: { created_at: "CURRENT_TIMESTAMP" }%s
      constants:
        include_column_names: true

    # Add your tables here:
    # tables:
    #   users:
    #     primary_column: id
    #     crud:
    #       methods:
    #         create: {}
    #         get: {}
    #         find:
    #           limit: true
    #         delete: {}
`, engine, schemaDir, modelsSection, sqlcSection, queriesPrefix, outputPrefix, returning)

			if err := os.WriteFile(configPath, []byte(yaml), 0o644); err != nil {
				return fmt.Errorf("write config: %w", err)
			}

			l.Infof("config written to %s", configPath)
			l.Info("edit the tables section and run 'pgxgen generate'")
			return nil
		},
	}
}

func newWatchCmd(l logger.Logger) *cli.Command {
	return &cli.Command{
		Name:  "watch",
		Usage: "Regenerate when the configuration or SQL schema changes",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			configPath := cmd.String("config")
			cfg, err := loadV2Config(cmd)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
			defer stop()
			return watcher.Watch(ctx, l, cfg, configPath)
		},
	}
}

func newExampleCmd(_ logger.Logger) *cli.Command {
	return &cli.Command{
		Name:  "example",
		Usage: "Print a v2 configuration for the selected engine",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:  "engine",
				Usage: "Database engine (postgresql, mysql, sqlite)",
				Value: "postgresql",
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return example.Write(cmd.Root().Writer, cmd.String("engine"))
		},
	}
}

func newVersionCmd(version string) *cli.Command {
	return &cli.Command{
		Name:  "version",
		Usage: "Print the version",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			fmt.Printf("pgxgen version %s (go %s)\n", version, runtime.Version())
			return nil
		},
	}
}

func newUpdateCmd(l logger.Logger, version string) *cli.Command {
	return &cli.Command{
		Name:  "update",
		Usage: "Update pgxgen to the latest version",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
			defer stop()
			return updater.CheckAndUpdate(ctx, l, version)
		},
	}
}

func newFmtCmd(l logger.Logger, readFile func(string) ([]byte, error)) *cli.Command {
	return &cli.Command{
		Name:      "fmt",
		Usage:     "Format SQL files",
		ArgsUsage: "<path>",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:    "check",
				Aliases: []string{"c"},
				Usage:   "Check formatting without modifying files (exit 1 if unformatted)",
			},
			&cli.BoolFlag{
				Name:    "yes",
				Aliases: []string{"y"},
				Usage:   "Skip confirmation prompt",
			},
			&cli.BoolFlag{
				Name:  "dry-run",
				Usage: "Process files without saving (test formatting)",
			},
			&cli.StringFlag{
				Name:    "engine",
				Aliases: []string{"e"},
				Usage:   "SQL dialect (postgresql, mysql, sqlite)",
				Value:   "postgresql",
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.NArg() < 1 {
				return errors.New("path argument is required\nusage: pgxgen fmt [--check] [--dry-run] [--yes] [--engine <engine>] <path>")
			}
			target := cmd.Args().First()
			check := cmd.Bool("check")
			yes := cmd.Bool("yes")
			dryRun := cmd.Bool("dry-run")
			engine := cmd.String("engine")

			// Validate engine
			dialect := lexer.Dialect(engine)
			switch dialect {
			case lexer.DialectPostgreSQL, lexer.DialectMySQL, lexer.DialectSQLite:
			default:
				return fmt.Errorf("unsupported engine: %s (supported: postgresql, mysql, sqlite)", engine)
			}

			options := formatters.DefaultOptions()
			options.Dialect = dialect

			// Resolve target: file or directory (recursive)
			sqlFiles, err := resolveSQLFiles(target)
			if err != nil {
				return err
			}

			if len(sqlFiles) == 0 {
				l.Info("no .sql files found in", target)
				return nil
			}

			// Analyze which files need formatting
			type fileResult struct {
				path      string
				formatted []byte
			}

			var toFormat []fileResult
			var failures []error

			for _, file := range sqlFiles {
				src, err := readFile(file)
				if err != nil {
					failures = append(failures, fmt.Errorf("read %s: %w", file, err))
					continue
				}

				formatted, err := sqlfmt.FormatFileStrict(src, options)
				if err != nil {
					failures = append(failures, fmt.Errorf("format %s: %w", file, err))
					continue
				}

				if string(src) != string(formatted) {
					toFormat = append(toFormat, fileResult{path: file, formatted: formatted})
				}
			}

			switch {
			case dryRun:
				l.Infof("processed %d file(s), %d need formatting, %d error(s)", len(sqlFiles), len(toFormat), len(failures))
				for _, f := range toFormat {
					l.Infof("  would format %s", f.path)
				}
			case len(toFormat) > 0:
				if check {
					l.Info("unformatted files:")
				} else {
					l.Infof("files to format (%d):", len(toFormat))
				}
				for _, f := range toFormat {
					l.Infof("  %s", f.path)
				}
			}

			if check && len(toFormat) > 0 {
				failures = append(failures, fmt.Errorf("%d file(s) not formatted", len(toFormat)))
			}
			if len(failures) > 0 || dryRun {
				return errors.Join(failures...)
			}
			if check {
				l.Info("all files are formatted")
				return nil
			}
			if len(toFormat) == 0 {
				l.Infof("all %d file(s) are already formatted", len(sqlFiles))
				return nil
			}

			// Ask for confirmation unless --yes
			if !yes {
				if _, err := fmt.Fprint(cmd.Root().Writer, "\nproceed? [y/N] "); err != nil {
					return err
				}
				scanner := bufio.NewScanner(cmd.Root().Reader)
				if !scanner.Scan() && scanner.Err() != nil {
					return scanner.Err()
				}
				answer := strings.TrimSpace(strings.ToLower(scanner.Text()))
				if answer != "y" && answer != "yes" {
					l.Info("aborted")
					return nil
				}
			}

			// Write formatted files
			for _, f := range toFormat {
				if err := os.WriteFile(f.path, f.formatted, 0o644); err != nil {
					failures = append(failures, fmt.Errorf("write %s: %w", f.path, err))
					continue
				}
				l.Infof("formatted %s", f.path)
			}

			return errors.Join(failures...)
		},
	}
}

// resolveSQLFiles resolves a path (file or directory) into a list of .sql files.
// For directories, it searches recursively.
func resolveSQLFiles(target string) ([]string, error) {
	info, err := os.Stat(target)
	if err != nil {
		return nil, fmt.Errorf("path %s: %w", target, err)
	}

	// Single file
	if !info.IsDir() {
		if strings.HasSuffix(strings.ToLower(info.Name()), ".sql") {
			return []string{target}, nil
		}
		return nil, fmt.Errorf("%s is not a .sql file", target)
	}

	// WalkDir skips symlinks, including the root explicitly passed by the user.
	root, err := filepath.EvalSymlinks(target)
	if err != nil {
		return nil, fmt.Errorf("resolve directory %s: %w", target, err)
	}
	var files []string
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".sql") {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			// Keep broken links in the list so the read error is reported.
			if dest, err := os.Stat(path); err == nil && dest.IsDir() {
				return nil
			}
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk directory %s: %w", target, err)
	}

	return files, nil
}

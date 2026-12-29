package codegen

import (
	"cmp"
	"context"
	"path/filepath"
	"slices"

	sqlcgen "github.com/tkcrm/pgxgen/internal/codegen/sqlc"
)

// Drift is a difference between the project and a full generation.
// Never return publishable results from a comparison of user-edited files.
type Drift struct {
	Path string
	Kind string
}

// Check compiles all queries and compares all outputs without publishing
// files, diagnostic snapshots or ownership history.
func (o *Orchestrator) Check(ctx context.Context) ([]Drift, error) {
	plan, err := o.prepare(ctx, GenerateOpts{checking: true})
	if err != nil {
		return nil, err
	}
	results, err := o.renderReadOnly(ctx, plan)
	if err != nil {
		return nil, err
	}
	root, err := filepath.Abs(o.configDir)
	if err != nil {
		return nil, err
	}
	var changes []Drift
	for _, r := range results {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var kind string
		switch r.Action {
		case ActionCreate:
			kind = "missing"
		case ActionUpdate:
			kind = "modified"
		case ActionDelete:
			kind = "obsolete"
		default:
			continue
		}
		// Existing manifests are discovered via the physical cleanup
		// directory, even if the project was opened through a symlink.
		path := r.Path
		if plan.cleanup != nil && r.dest == plan.cleanup.file.dest {
			path = filepath.Join(plan.cleanup.base, ".pgxgen", filepath.Base(path))
		}
		path, err = filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		// A path on another Windows volume has no relative spelling.
		if rel, err := filepath.Rel(root, path); err == nil {
			path = rel
		}
		changes = append(changes, Drift{Path: filepath.ToSlash(path), Kind: kind})
	}
	slices.SortFunc(changes, func(a, b Drift) int { return cmp.Compare(a.Path, b.Path) })
	return changes, ctx.Err()
}

// Never use the project-local sqlc workspace from a read-only command.
func (o *Orchestrator) renderReadOnly(ctx context.Context, plan *generationPlan) ([]GenerationResult, error) {
	check := *o
	check.renderSQLC = sqlcgen.NewGenerator(o.logger, o.configDir).RenderCheck
	return check.render(ctx, plan)
}

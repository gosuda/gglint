package finding

import (
	"cmp"
	"context"
	"path/filepath"
	"slices"
	"strings"
)

const TypecheckRule = "typecheck"

type Position struct {
	Path         string
	Line, Column int
}

type Related struct {
	Position
	Message string
}

type Finding struct {
	Rule, Check, Message string
	Pos, End             Position
	PhysicalPos          Position
	Related              []Related
	Fixes                []string
	Fixable              bool
}

type Options struct {
	WorkDir           string
	Tests             bool
	NewFromRev        string
	AnalyzersFiltered bool // The vettool has already checked physical file eligibility.
}

func (f Finding) Token() string {
	if f.Check == "" {
		return f.Rule
	}
	return f.Rule + ":" + f.Check
}

func Prepare(ctx context.Context, fs []Finding, opts Options) ([]Finding, error) {
	kept := make([]Finding, 0, len(fs))
	for _, f := range fs {
		f = printed(f, opts.WorkDir)
		if opts.Tests || (opts.AnalyzersFiltered && f.Rule != TypecheckRule) || !strings.HasSuffix(f.Pos.Path, "_test.go") {
			kept = append(kept, f)
		}
	}
	if opts.NewFromRev != "" {
		var err error
		if kept, err = changedSince(ctx, kept, opts.WorkDir, opts.NewFromRev, opts.AnalyzersFiltered); err != nil {
			return nil, err
		}
	}
	slices.SortStableFunc(kept, compare)
	return mergeVariants(kept), nil
}

func printed(f Finding, workDir string) Finding {
	f.Pos = printedPosition(f.Pos, workDir)
	f.Pos.Column = max(f.Pos.Column, 1)
	f.End = printedPosition(f.End, workDir)
	f.Related = slices.Clone(f.Related)
	for i := range f.Related {
		f.Related[i].Position = printedPosition(f.Related[i].Position, workDir)
		f.Related[i].Column = max(f.Related[i].Column, 1)
	}
	return f
}

func printedPosition(p Position, workDir string) Position {
	if filepath.IsAbs(p.Path) {
		if rel, err := filepath.Rel(workDir, p.Path); err == nil {
			p.Path = rel
		}
	}
	p.Path = filepath.ToSlash(p.Path)
	return p
}

func compare(a, b Finding) int {
	return cmp.Or(
		strings.Compare(a.Pos.Path, b.Pos.Path),
		cmp.Compare(a.Pos.Line, b.Pos.Line),
		cmp.Compare(a.Pos.Column, b.Pos.Column),
		strings.Compare(a.Token(), b.Token()),
		strings.Compare(a.Message, b.Message),
	)
}

// Equal keys can come from different package variants. Merge display
// metadata only. Fix messages never represent a new set of edits.
func mergeVariants(sorted []Finding) []Finding {
	out := sorted[:0]
	for len(sorted) > 0 {
		end := 1
		for end < len(sorted) && compare(sorted[0], sorted[end]) == 0 {
			end++
		}
		f := sorted[0]
		if end > 1 {
			f = mergeDetails(sorted[:end])
		}
		out = append(out, f)
		sorted = sorted[end:]
	}
	return out
}

func mergeDetails(group []Finding) Finding {
	f := group[0]
	f.Fixes = slices.Clone(f.Fixes)
	for _, other := range group[1:] {
		f.Fixable = f.Fixable || other.Fixable
		f.Fixes = append(f.Fixes, other.Fixes...)
		f.Related = append(f.Related, other.Related...)
		// Break ties on conflicting spans by path, then by the furthest end.
		if comparePosition(f.End, other.End) < 0 {
			f.End = other.End
		}
	}
	slices.Sort(f.Fixes)
	f.Fixes = slices.Compact(f.Fixes)
	slices.SortFunc(f.Related, func(a, b Related) int {
		return cmp.Or(comparePosition(a.Position, b.Position), strings.Compare(a.Message, b.Message))
	})
	f.Related = slices.Compact(f.Related)
	return f
}

func comparePosition(a, b Position) int {
	return cmp.Or(strings.Compare(a.Path, b.Path), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column))
}

package recon

import (
	"os"
	"path/filepath"

	gitpkg "github.com/djtouchette/recon/internal/git"
	"github.com/djtouchette/recon/internal/index"
	"github.com/djtouchette/recon/internal/scan"
)

// IncludeDeleted makes ImportedBy and Tests answer for files that are no longer
// in the tree, as if they were still there: who would import this file, and
// which tests would be its own.
//
// Those are the files a deletion can break, so a test selector needs them. The
// answer is worked out from the current tree and does not depend on whether the
// cache ever saw the file. Everything else about a deleted file is unchanged; in
// particular Context still reports it as not indexed.
//
// Paths that exist are ignored, so passing a whole diff is fine. Each call
// replaces the previous set.
func (r *Recon) IncludeDeleted(paths []string) error {
	r.deletedDeps, r.deletedTests = nil, nil

	var ghosts []scan.FileEntry
	seen := make(map[string]bool)
	for _, p := range paths {
		p = r.resolvePath(p)
		if p == "" || seen[p] || filepath.IsAbs(p) || r.idx.Get(p) != nil {
			continue
		}
		seen[p] = true
		if _, err := os.Lstat(filepath.Join(r.root, p)); err == nil {
			continue // there, but ignored or a symlink
		}
		name := filepath.Base(p)
		ghosts = append(ghosts, scan.FileEntry{
			RelPath: p,
			Class:   scan.Classify(p, name),
			Lang:    scan.LangFromExt(name),
		})
	}
	if len(ghosts) == 0 {
		return nil
	}

	stored, err := r.importFacts()
	if err != nil {
		return err
	}
	facts := make(map[string]index.ImportFacts, len(stored)+len(ghosts))
	for p, f := range stored {
		facts[p] = f
	}
	files := make([]scan.FileEntry, 0, r.idx.Len()+len(ghosts))
	for _, f := range r.idx.All() {
		files = append(files, *f)
	}
	for _, g := range ghosts {
		files = append(files, g)
		// In most languages an import names a path. In the others it names
		// something declared inside the file, so its last content is needed.
		if index.DeclaresImportNames(g.Lang) {
			if data, ok := gitpkg.LastContent(r.root, g.RelPath); ok {
				f, err := index.DeclarationsOf(g.RelPath, g.Lang, data)
				if err != nil {
					return err
				}
				facts[g.RelPath] = f
			}
		}
	}

	idx := index.NewFileIndex(files)
	r.deletedDeps = index.NewDepGraphFromFacts(r.root, idx, facts)
	r.deletedTests = index.NewTestMapWithImports(idx, r.deletedDeps.AllImports())
	return nil
}

// importFacts returns the facts the current import graph was resolved from.
func (r *Recon) importFacts() (map[string]index.ImportFacts, error) {
	if r.facts != nil {
		return r.facts, nil
	}
	facts, err := r.store.GetImportFacts()
	if err != nil {
		return nil, err
	}
	r.facts = facts
	return facts, nil
}

// depsFor picks the graph that knows about path.
func (r *Recon) depsFor(path string) *index.DepGraph {
	if r.deletedDeps != nil && r.idx.Get(path) == nil {
		return r.deletedDeps
	}
	return r.deps
}

// testsFor picks the test map that knows about path.
func (r *Recon) testsFor(path string) *index.TestMap {
	if r.deletedTests != nil && r.idx.Get(path) == nil {
		return r.deletedTests
	}
	return r.tests
}

// present drops paths that are not in the tree: one deleted file can be tied to
// another.
func (r *Recon) present(paths []string) []string {
	var out []string
	for _, p := range paths {
		if r.idx.Get(p) != nil {
			out = append(out, p)
		}
	}
	return out
}

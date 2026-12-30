package index

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/djtouchette/recon/internal/scan"
)

// ImportFacts is what one file, read on its own, contributes to the import
// graph: the specifiers it imports, and the names it declares that other files
// may import.
//
// It depends on nothing but the file's content, which is why it is what the
// cache stores. An edge depends on much more: which files exist, what go.mod and
// tsconfig.json say, which namespace some third file declares. Refresh used to
// cache edges and recompute them only for edited files, so an untouched file
// kept whatever edges it had when it was last edited: add a file to a package
// and nothing imported it, move a namespace and its importers still pointed at
// the old place. Caching facts and re-resolving all of them keeps every edge
// current, without re-reading files that did not change.
type ImportFacts struct {
	// Specs are the raw import specifiers, in the form the language's resolver
	// takes.
	Specs []string `json:"s,omitempty"`
	// Package is the JVM package, or the first Elixir module, the file declares.
	Package string `json:"p,omitempty"`
	// Decls are the names of the top-level JVM declarations or C# types in the
	// file.
	Decls []string `json:"d,omitempty"`
}

func (f ImportFacts) empty() bool {
	return len(f.Specs) == 0 && f.Package == "" && len(f.Decls) == 0
}

// scansImports reports whether a file's own imports become edges.
func scansImports(f *scan.FileEntry) bool {
	return f.Class == scan.ClassSource || f.Class == scan.ClassTest || f.Class == scan.ClassScript
}

// DeclaresImportNames reports whether imports in this language are resolved by
// a name declared inside the target rather than by its path. Those declarations
// count whatever the file's class is, generated code included.
func DeclaresImportNames(lang string) bool {
	switch lang {
	case "csharp", "java", "kotlin", "elixir":
		return true
	}
	return false
}

// ScanImportFacts reads the given files in parallel and returns the facts of
// each one that has any, keyed by path.
func ScanImportFacts(root string, files []*scan.FileEntry) map[string]ImportFacts {
	out := make(map[string]ImportFacts)
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, runtime.GOMAXPROCS(0)*2)

	for _, f := range files {
		if !scansImports(f) && !DeclaresImportNames(f.Lang) {
			continue
		}
		f := f
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			facts := scanImportFacts(filepath.Join(root, f.RelPath), f.Lang)
			if facts.empty() {
				return
			}
			mu.Lock()
			out[f.RelPath] = facts
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

func scanImportFacts(fullPath, lang string) ImportFacts {
	var facts ImportFacts
	switch lang {
	case "go":
		facts.Specs = importSpecs(fullPath, lang, 150, goRegexSpecs)
	case "javascript", "typescript":
		facts.Specs = importSpecs(fullPath, lang, 150, jsRegexSpecs)
	case "python":
		facts.Specs = pythonImportSpecs(fullPath)
	case "zig":
		facts.Specs = importSpecs(fullPath, lang, 300, noRegexSpecs)
	case "lua":
		facts.Specs = importSpecs(fullPath, lang, 150, noRegexSpecs)
	case "julia":
		facts.Specs = importSpecs(fullPath, lang, 300, noRegexSpecs)
	case "shell":
		facts.Specs = importSpecs(fullPath, lang, 200, noRegexSpecs)
	case "java", "kotlin":
		facts.Specs = jvmImportSpecs(fullPath, lang)
		if data, err := os.ReadFile(fullPath); err == nil {
			src := string(data)
			if m := jvmPackageRe.FindStringSubmatch(src); m != nil {
				facts.Package = m[1]
			}
			for _, m := range jvmDeclRe.FindAllStringSubmatch(src, -1) {
				facts.Decls = append(facts.Decls, m[1])
			}
		}
	case "csharp":
		if data, err := os.ReadFile(fullPath); err == nil {
			facts.Specs = csharpSpecsFromData(data) // includes "ns:" declarations
			for _, m := range csTypeDeclRe.FindAllStringSubmatch(string(data), -1) {
				facts.Decls = append(facts.Decls, m[1])
			}
		}
	case razorLang:
		facts.Specs = razorImportSpecs(fullPath)
	case "ruby":
		facts.Specs = rubyImportSpecs(fullPath)
	case "rust":
		facts.Specs = rustImportSpecs(fullPath)
	case "swift":
		if lines, err := readHeadLines(fullPath, 50); err == nil {
			facts.Specs = swiftSpecs(lines)
		}
	case "php":
		facts.Specs = importSpecs(fullPath, lang, 100, phpRegexSpecs)
	case "dart":
		if lines, err := readHeadLines(fullPath, 100); err == nil {
			facts.Specs = dartSpecs(lines)
		}
	case "scala":
		facts.Specs = importSpecs(fullPath, lang, 100, scalaRegexSpecs)
	case "elixir":
		// Module references appear anywhere in the file, not just at the top.
		if data, err := os.ReadFile(fullPath); err == nil {
			facts.Specs = elixirSpecs(strings.Split(string(data), "\n"))
			facts.Package = parseDefmodule(data)
		}
	}
	return facts
}

// NewDepGraphFromFacts resolves every file's specifiers against the current
// tree. Apart from the manifests (go.mod, tsconfig.json and so on) it reads
// nothing from disk.
func NewDepGraphFromFacts(root string, idx *FileIndex, facts map[string]ImportFacts) *DepGraph {
	rc := newResolveCtxFromFacts(root, idx, facts)
	imports := make(map[string][]string)
	stats := make(map[string]ImportStats)

	for _, f := range idx.All() {
		if !scansImports(f) {
			continue
		}
		ff, ok := facts[f.RelPath]
		if !ok {
			continue
		}
		edges, st := resolveImports(f, ff.Specs, rc)
		if st.Extracted > 0 {
			stats[f.RelPath] = st
		}
		if len(edges) > 0 {
			imports[f.RelPath] = edges
		}
	}
	return NewDepGraphFromCache(imports, stats)
}

// DeclarationsOf returns only the importable names in a file's content, leaving
// out what it imports. It is for a file that is no longer on disk.
func DeclarationsOf(relPath, lang string, data []byte) (ImportFacts, error) {
	// The extractors read files, so give them one.
	tmp, err := os.CreateTemp("", "recon-*"+filepath.Ext(relPath))
	if err != nil {
		return ImportFacts{}, err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return ImportFacts{}, err
	}

	facts := scanImportFacts(tmp.Name(), lang)
	var specs []string
	if lang == "csharp" {
		for _, s := range facts.Specs {
			if kind, _ := splitSpec(s, ""); kind == "ns" {
				specs = append(specs, s)
			}
		}
	}
	facts.Specs = specs
	return facts, nil
}

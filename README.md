# Recon

Recon indexes a repository's structure and history: which files import which, which tests cover what, what changes together, and what is risky to touch. It uses static analysis and git only. There is no model and no network access.

Its main job is to be the index underneath two other tools:

- **[Witness](https://github.com/djtouchette/witness)** uses the import graph, test map and git history to pick the tests a change needs.
- **[Rivet](https://github.com/djtouchette/rivet)** uses it to generate each domain's structure section and to collect context docs written in the code.

Both use Recon as a Go library, so you don't need to install it to use them. The `recon` CLI exposes the same index for inspection, along with [code search](#search).

## What's in the index

| Data | Source |
|------|--------|
| Imports and imported-by, per file | Parsed imports, resolved to files in the repo |
| Tests for a source file | Naming conventions, imports and test directories |
| Churn, and files that change together | `git log` |
| Hotspots | Fan-in × churn |
| Symbols and call sites | Parsed declarations and references |
| Owners | `CODEOWNERS` |
| Context docs | `rivet:context` comments and `.context/` files |

Recon also records what it could not work out: files that failed to parse, imports it could not resolve, and languages it has no test rules for. Witness needs this to tell "no tests cover this file" apart from "I couldn't see this file".

## Freshness

The index lives in `.recon/recon.db` (SQLite). The first run scans the whole repo. Every later run checks for changes first and updates the index.

**A refreshed index matches one built from scratch.** Recon stores the raw imports of each file and, whenever anything changed, re-resolves every edge from them. Only changed files are parsed again. So adding a file, deleting one, renaming one, or editing `go.mod` or `tsconfig.json` also corrects the edges of files that weren't touched. `pkg/recon/refresh_equiv_test.go` compares refreshed and cold indexes across these cases.

`recon rebuild` forces a full scan. Add `.recon/` to your `.gitignore`.

## Install

```bash
go install github.com/djtouchette/recon/cmd/recon@latest
```

This needs Go 1.25+ and a C compiler, because the tree-sitter parsers use CGo.

## Commands

Output is JSON. Add `--human` for readable text.

**Structure and history**

| Command | Shows |
|---------|-------|
| `recon overview` | Languages, frameworks, entrypoints and layout |
| `recon related <path>` | Files linked by imports, co-change, naming or tests |
| `recon tests <path>` | Tests for a source file |
| `recon context <path>` | Preview, fan-in and fan-out, churn, owners, nearby configs, context docs |
| `recon hotspots` | The riskiest files to change |
| `recon changes --since 2w` | Recent changes from git |
| `recon docs [query]` | Context docs found in the code (`file:<path>` or `symbol:<Name>` to filter) |

**Index**

| Command | Does |
|---------|------|
| `recon refresh` | Updates the index now |
| `recon rebuild` | Rescans everything |
| `recon version` | Prints the version |

**Global flags:** `--root <path>` (default: current directory), `--cache-dir <path>` (default: `<root>/.recon/`), `--human`.

### Search

Search is a secondary feature. Coding agents already search code well, and neither Witness nor Rivet depends on it. It is useful when you want results that know about definitions, references and tests.

| Command | Finds |
|---------|-------|
| `recon search <query>` | Symbols, paths and file previews together |
| `recon grep <pattern>` | Regex matches (RE2), each marked definition, reference, test or comment. `--type` filters by that mark. Smart-case unless you pass `-i` or `-s` |
| `recon symbols [query]` | Functions, types and classes (`file:<path>` lists one file's) |
| `recon callers <name>` | A symbol's definitions and the places that reference it |

## Context docs in code

Notes can live next to the code they describe. Rivet includes them in its context recommendations.

A comment starting with `rivet:context` attaches to the declaration below it. Use `rivet:context(SymbolName)` to name the symbol explicitly. Otherwise the note belongs to the file.

```go
// rivet:context
// Never call this inside a transaction. The retry
// scheduler owns rollback.
func ProcessPayment(o Order) error {
```

A `.context/` folder holds longer notes, matched to source files by name:

```
src/orders/
  handler.go
  .context/
    handler.md      # attaches to handler.go
```

Use `handler.go.md` when several files share the name `handler`.

## Languages

| | Languages |
|---|---|
| Symbols, parsed with tree-sitter | C, C++, C#, Go, Java, JavaScript, Julia, Kotlin, Lua, PHP, Python, Ruby, Rust, Scala, Shell, TypeScript, Zig |
| Symbols, matched with regexes | Dart, Elixir, Swift |
| Imports, parsed with tree-sitter | All of the tree-sitter list except C and C++ |

Import resolution follows each language's own rules, such as Go modules, TypeScript path aliases, C# namespaces and PSR-4.

Static analysis has limits. Links made at runtime, such as reflection, dependency injection by scanning, HTTP calls or shared database tables, do not appear in the graph.

## Go library

```go
r, err := recon.New(".") // opens the index and refreshes it
if err != nil {
	return err
}
defer r.Close()

importers := r.ImportedBy("internal/orders/handler.go")
tests, err := r.Tests("internal/orders/handler.go", 20)
hot, err := r.Hotspots(10)
```

The package is `github.com/djtouchette/recon/pkg/recon`. `recon.WithCacheDir` moves the index elsewhere. `IncludeDeleted` lets you query files that no longer exist, using their last committed content; Witness uses it to find the tests for a deleted file.

To add the CLI to another cobra program, use `embedded.NewCommand(version)` from `pkg/embedded`.

## Development

```bash
make build   # bin/recon
make test
make bench
make lint    # needs golangci-lint
```

Each language's tree-sitter queries are in `internal/index/queries/`.

Witness and Rivet pin a Recon version in their `go.mod`, so a change here reaches them only when those pins move: Witness first, then Rivet.

## License

MIT

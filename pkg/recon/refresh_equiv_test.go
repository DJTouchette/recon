package recon

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/djtouchette/recon/internal/cache"
)

// An incrementally refreshed cache has to give the same answers as a cold
// build of the same tree. Witness selects tests from these answers, so any
// difference is a test that silently doesn't run. The tests below apply an edit
// to an indexed repo and compare the two, rather than checking for the
// particular ways refresh has been wrong before.

// fingerprint is everything recon derives from the tree, one sorted line per fact.
func fingerprint(t testing.TB, r *Recon) []string {
	t.Helper()
	var out []string
	add := func(kind string, v ...any) {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, kind+" "+string(b))
	}
	sorted := func(in []string) []string {
		s := append([]string(nil), in...)
		sort.Strings(s)
		return s
	}

	for _, f := range r.idx.All() {
		p := f.RelPath
		add("file", p, f.Class, f.Lang)
		add("imports", p, sorted(r.ImportsOf(p)))
		add("importedBy", p, sorted(r.ImportedBy(p)))
		add("importStats", p, r.ImportStatsFor(p))
		tests, err := r.Tests(p, -1)
		if err != nil {
			t.Fatal(err)
		}
		var tp []string
		for _, x := range tests {
			tp = append(tp, x.Path+"|"+x.Kind+"|"+x.ForFile)
		}
		add("tests", p, sorted(tp), r.LastTestStatus())
		ctx, err := r.Context(p)
		if err != nil {
			t.Fatal(err)
		}
		add("context", p, ctx.Status, ctx.FanIn, ctx.FanOut, ctx.Churn, ctx.HotspotScore, ctx.ContentHash, ctx.Docs)
		var co []string
		for _, c := range r.CoChangedWith(p, 1) {
			co = append(co, fmt.Sprintf("%s=%d", c.File, c.Count))
		}
		add("cochange", p, sorted(co))
	}
	for _, s := range r.symbols.All() {
		add("symbol", s.File, s.Name, s.Kind, s.Line, s.Signature, s.Extractor)
	}
	for _, ref := range r.references.All() {
		add("ref", ref.File, ref.Name, ref.Line)
	}
	for _, d := range r.contextDocs.All() {
		add("doc", d.File, d.Symbol, d.Line, d.Origin, d.Body)
	}
	for _, p := range r.ParseCoverage() {
		add("parse", p.File, p.Status, p.Extractor)
	}
	sort.Strings(out)
	return out
}

// diffFacts lists the facts only one side has.
func diffFacts(refreshed, cold []string) []string {
	count := map[string]int{}
	for _, l := range refreshed {
		count[l]++
	}
	for _, l := range cold {
		count[l]--
	}
	var out []string
	for l, n := range count {
		switch {
		case n > 0:
			out = append(out, "only after refresh: "+l)
		case n < 0:
			out = append(out, "only in cold build: "+l)
		}
	}
	sort.Strings(out)
	return out
}

func openAt(t testing.TB, root, cache string) []string {
	t.Helper()
	r, err := New(root, WithCacheDir(cache))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer r.Close()
	return fingerprint(t, r)
}

func assertRefreshMatchesCold(t testing.TB, root, warm string) {
	t.Helper()
	d := diffFacts(openAt(t, root, warm), openAt(t, root, t.TempDir()))
	if len(d) > 0 {
		if len(d) > 12 {
			d = append(d[:12], fmt.Sprintf("... and %d more", len(d)-12))
		}
		t.Errorf("refreshed cache disagrees with a cold build:\n  %s", strings.Join(d, "\n  "))
	}
}

func TestRefreshMatchesColdBuild(t *testing.T) {
	type files map[string]string
	const gone = "\x00deleted"

	cases := []struct {
		name string
		base files
		edit files
	}{
		{
			name: "go: file added to an imported package",
			base: files{
				"go.mod":      "module x\n\ngo 1.23\n",
				"a/a.go":      "package a\n\nimport \"x/b\"\n\nvar _ = b.One\n",
				"b/b.go":      "package b\n\nvar One = 1\n",
				"a/a_test.go": "package a\n",
			},
			edit: files{"b/c.go": "package b\n\nvar Two = 2\n"},
		},
		{
			name: "go: test file added that imports another package",
			base: files{
				"go.mod": "module x\n\ngo 1.23\n",
				"b/b.go": "package b\n\nvar One = 1\n",
			},
			edit: files{"it/flow_test.go": "package it\n\nimport \"x/b\"\n\nvar _ = b.One\n"},
		},
		{
			name: "go: test file starts importing another package",
			base: files{
				"go.mod":          "module x\n\ngo 1.23\n",
				"b/b.go":          "package b\n\nvar One = 1\n",
				"c/c.go":          "package c\n\nvar Two = 2\n",
				"it/flow_test.go": "package it\n\nimport \"x/b\"\n\nvar _ = b.One\n",
			},
			edit: files{"it/flow_test.go": "package it\n\nimport \"x/c\"\n\nvar _ = c.Two\n\n"},
		},
		{
			name: "go: imported package deleted",
			base: files{
				"go.mod": "module x\n\ngo 1.23\n",
				"a/a.go": "package a\n\nimport \"x/b\"\n\nvar _ = b.One\n",
				"b/b.go": "package b\n\nvar One = 1\n",
			},
			edit: files{"b/b.go": gone},
		},
		{
			name: "go: module renamed",
			base: files{
				"go.mod": "module x\n\ngo 1.23\n",
				"a/a.go": "package a\n\nimport \"y/b\"\n\nvar _ = b.One\n",
				"b/b.go": "package b\n\nvar One = 1\n",
			},
			edit: files{"go.mod": "module y\n\ngo 1.23\n\n"},
		},
		{
			name: "ts: missing import appears, index file shadows",
			base: files{
				"package.json":      `{"name":"x"}`,
				"src/app.ts":        "import { f } from './util';\nf();\n",
				"src/other.ts":      "import { g } from './late';\ng();\n",
				"src/util/index.ts": "export function f() {}\n",
			},
			edit: files{
				"src/util.ts": "export function f() {}\n",
				"src/late.ts": "export function g() {}\n",
			},
		},
		{
			name: "ts: path alias changed",
			base: files{
				"package.json":  `{"name":"x"}`,
				"tsconfig.json": `{"compilerOptions":{"baseUrl":".","paths":{"@/*":["src/*"]}}}`,
				"src/app.ts":    "import { f } from '@/util';\nf();\n",
				"src/util.ts":   "export function f() {}\n",
				"lib/util.ts":   "export function f() {}\n",
			},
			edit: files{"tsconfig.json": `{"compilerOptions":{"baseUrl":".","paths":{"@/*":["lib/*"]}} }`},
		},
		{
			name: "ts: spec renamed onto a new source",
			base: files{
				"package.json":     `{"name":"x"}`,
				"src/cart.ts":      "export const cart = 1;\n",
				"src/cart.spec.ts": "import { cart } from './cart';\ncart;\n",
			},
			edit: files{
				"src/cart.ts":        gone,
				"src/cart.spec.ts":   gone,
				"src/basket.ts":      "export const cart = 1;\n",
				"src/basket.spec.ts": "import { cart } from './basket';\ncart;\n",
			},
		},
		{
			name: "csharp: type added to a namespace others use",
			base: files{
				"App/App.csproj":        "<Project/>",
				"App/Models/Order.cs":   "namespace App.Models;\npublic class Order {}\n",
				"App/Svc/OrderSvc.cs":   "using App.Models;\nnamespace App.Svc;\npublic class OrderSvc { Order o; }\n",
				"Tests/Tests.csproj":    "<Project/>",
				"Tests/CheckoutTest.cs": "using App.Models;\nnamespace Tests;\npublic class CheckoutTest { Order o; }\n",
			},
			edit: files{"App/Models/Invoice.cs": "namespace App.Models;\npublic class Invoice {}\n"},
		},
		{
			name: "csharp: a file moves namespace without moving",
			base: files{
				"App/App.csproj":    "<Project/>",
				"App/Order.cs":      "namespace App.Models;\npublic class Order {}\n",
				"App/OrderSvc.cs":   "using App.Models;\nnamespace App.Svc;\npublic class OrderSvc {}\n",
				"App/InvoiceSvc.cs": "using App.Domain;\nnamespace App.Svc;\npublic class InvoiceSvc {}\n",
			},
			edit: files{"App/Order.cs": "namespace App.Domain;\npublic class Order { }\n"},
		},
		{
			name: "python: module added",
			base: files{
				"pyproject.toml":      "[project]\nname='x'\n",
				"pkg/__init__.py":     "",
				"pkg/a.py":            "from pkg import b\n",
				"tests/test_thing.py": "from pkg import b\n",
			},
			edit: files{"pkg/b.py": "X = 1\n"},
		},
		{
			name: "elixir: module renamed in place",
			base: files{
				"mix.exs":              "defmodule X.MixProject do\nend\n",
				"lib/x/cart.ex":        "defmodule X.Cart do\nend\n",
				"lib/x/checkout.ex":    "defmodule X.Checkout do\n  alias X.Basket\n  def a, do: X.Basket.b()\nend\n",
				"test/x/flow_test.exs": "defmodule X.FlowTest do\n  alias X.Basket\nend\n",
			},
			edit: files{"lib/x/cart.ex": "defmodule X.Basket do\nend\n\n"},
		},
		{
			name: "java: class changes package",
			base: files{
				"pom.xml":                       "<project/>",
				"src/main/java/a/Order.java":    "package a;\npublic class Order {}\n",
				"src/main/java/c/Svc.java":      "package c;\nimport b.Order;\npublic class Svc {}\n",
				"src/test/java/c/FlowTest.java": "package c;\nimport b.Order;\npublic class FlowTest {}\n",
			},
			edit: files{"src/main/java/a/Order.java": "package b;\npublic class Order { }\n"},
		},
		{
			name: "rust: module added",
			base: files{
				"Cargo.toml":    "[package]\nname=\"x\"\n",
				"src/lib.rs":    "mod cart;\n",
				"src/order.rs":  "use crate::cart::Cart;\n",
				"tests/flow.rs": "use x::cart;\n",
			},
			edit: files{"src/cart.rs": "pub struct Cart;\n"},
		},
		{
			name: "ruby: required file added",
			base: files{
				"Gemfile":           "",
				"lib/shop.rb":       "require_relative 'cart'\n",
				"spec/flow_spec.rb": "require_relative '../lib/cart'\n",
			},
			edit: files{"lib/cart.rb": "class Cart\nend\n"},
		},
		{
			name: "file appears next to an existing context sidecar",
			base: files{"go.mod": "module x\n", "b/.context/late.md": "# note\n", "b/b.go": "package b\n"},
			edit: files{"b/late.go": "package b\n"},
		},
		{
			name: "context doc and script edits",
			base: files{
				"go.mod":      "module x\n\ngo 1.23\n",
				"b/b.go":      "package b\n\nfunc F() {}\n",
				"b/b_test.go": "package b\n\nfunc helper() {}\n",
				"run.sh":      "#!/bin/sh\necho hi\n",
			},
			edit: files{
				"b/b.go":          "package b\n\n// rivet:context\n// Never call twice.\nfunc F() {}\n",
				"b/b_test.go":     "package b\n\nfunc renamed() { F() }\n",
				"b/.context/b.md": "# note\n",
				"run.sh":          "#!/bin/sh\n. ./lib.sh\n",
				"lib.sh":          "x() { :; }\n",
			},
		},
	}

	apply := func(t *testing.T, root string, fs files) {
		for p, c := range fs {
			full := filepath.Join(root, p)
			if c == gone {
				if err := os.Remove(full); err != nil {
					t.Fatal(err)
				}
				continue
			}
			write(t, full, c)
		}
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, warm := t.TempDir(), t.TempDir()
			gitInit(t, root)
			apply(t, root, tc.base)
			gitCommitAll(t, root, "base")
			openAt(t, root, warm)

			apply(t, root, tc.edit)
			assertRefreshMatchesCold(t, root, warm) // uncommitted
			gitCommitAll(t, root, "edit")
			assertRefreshMatchesCold(t, root, warm) // committed

			// And back again: undoing an edit must not leave traces.
			cmd := exec.Command("git", "checkout", "-q", "HEAD~1")
			cmd.Dir = root
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("checkout: %v\n%s", err, out)
			}
			assertRefreshMatchesCold(t, root, warm)
		})
	}
}

// A refresh that dies partway has to be picked up by the next one. The file
// signatures decide what counts as changed, so they have to be stored last.
func TestInterruptedRefreshIsRetried(t *testing.T) {
	root, warm := t.TempDir(), t.TempDir()
	gitInit(t, root)
	write(t, filepath.Join(root, "go.mod"), "module x\n\ngo 1.23\n")
	write(t, filepath.Join(root, "b/b.go"), "package b\n\nfunc One() {}\n")
	gitCommitAll(t, root, "base")
	openAt(t, root, warm)

	write(t, filepath.Join(root, "it/flow_test.go"), "package it\n\nimport \"x/b\"\n\nfunc f() { b.One() }\n")

	// Make the last derived write before the signatures fail, and the rebuild
	// that is the fallback with it.
	db, err := sql.Open("sqlite", filepath.Join(warm, "recon.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TRIGGER boom BEFORE INSERT ON references_ BEGIN SELECT RAISE(ABORT, 'boom'); END"); err != nil {
		t.Fatal(err)
	}
	r, err := New(root, WithCacheDir(warm))
	if err == nil {
		r.Close()
	}
	if store, err := cache.OpenAt(root, warm); err != nil {
		t.Fatal(err)
	} else {
		sigs, err := store.GetFileSignatures()
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := sigs["it/flow_test.go"]; ok {
			t.Error("the new file was recorded as indexed before its data was stored")
		}
		store.Close()
	}
	if _, err := db.Exec("DROP TRIGGER boom"); err != nil {
		t.Fatal(err)
	}
	assertRefreshMatchesCold(t, root, warm)
}

// Deepening a shallow clone adds history without moving HEAD.
func TestRefreshSeesDeepenedHistory(t *testing.T) {
	origin, clone, warm := t.TempDir(), filepath.Join(t.TempDir(), "clone"), t.TempDir()
	gitInit(t, origin)
	for _, v := range []string{"1", "2", "3"} {
		write(t, filepath.Join(origin, "a.go"), "package a\n\nvar A = "+v+"\n")
		write(t, filepath.Join(origin, "b.go"), "package a\n\nvar B = "+v+"\n")
		gitCommitAll(t, origin, v)
	}
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("clone", "-q", "--depth", "1", "file://"+origin, clone)
	openAt(t, clone, warm)
	run("-C", clone, "fetch", "-q", "--unshallow")
	assertRefreshMatchesCold(t, clone, warm)
}

// Callers cap these lists, so the order decides which entries survive.
func TestEdgeAndCoChangeOrderIsStable(t *testing.T) {
	root, warm := t.TempDir(), t.TempDir()
	gitInit(t, root)
	write(t, filepath.Join(root, "go.mod"), "module x\n\ngo 1.23\n")
	write(t, filepath.Join(root, "b/b.go"), "package b\n\nvar One = 1\n")
	var want []string
	for i := 0; i < 20; i++ {
		p := fmt.Sprintf("u%02d/u.go", i)
		write(t, filepath.Join(root, p), "package u\n\nimport \"x/b\"\n\nvar _ = b.One\n")
		want = append(want, p)
	}
	gitCommitAll(t, root, "base")
	for _, state := range []string{"cold", "cached"} {
		r, err := New(root, WithCacheDir(warm))
		if err != nil {
			t.Fatal(err)
		}
		if got := r.ImportedBy("b/b.go"); strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("%s: ImportedBy = %v", state, got)
		}
		var co []string
		for _, c := range r.CoChangedWith("b/b.go", 1) {
			co = append(co, c.File)
		}
		if !sort.StringsAreSorted(co) || len(co) != 21 {
			t.Errorf("%s: equal co-change counts are not in path order: %v", state, co)
		}
		r.Close()
	}
}

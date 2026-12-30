package recon

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestIncludeDeleted(t *testing.T) {
	cases := []struct {
		name      string
		files     map[string]string
		delete    string
		importers []string
		tests     []string
	}{
		{
			name: "go",
			files: map[string]string{
				"go.mod":      "module x\n\ngo 1.23\n",
				"a/a.go":      "package a\n\nimport \"x/b\"\n\nvar _ = b.One\n",
				"b/b.go":      "package b\n\nvar One = 1\n",
				"b/b_test.go": "package b\n",
			},
			delete: "b/b.go", importers: []string{"a/a.go"}, tests: []string{"b/b_test.go"},
		},
		{
			name: "typescript",
			files: map[string]string{
				"package.json":     `{"name":"x"}`,
				"src/cart.ts":      "export const cart = 1;\n",
				"src/app.ts":       "import { cart } from './cart';\ncart;\n",
				"src/cart.spec.ts": "import { cart } from './cart';\ncart;\n",
			},
			delete: "src/cart.ts", importers: []string{"src/app.ts", "src/cart.spec.ts"}, tests: []string{"src/cart.spec.ts"},
		},
		{
			name: "csharp, found by the namespace it declared",
			files: map[string]string{
				"App/App.csproj":  "<Project/>",
				"App/M/Order.cs":  "using App.Other;\nnamespace App.Models;\npublic class Order {}\n",
				"App/S/OrdSvc.cs": "using App.Models;\nnamespace App.Svc;\npublic class OrdSvc {}\n",
			},
			delete: "App/M/Order.cs", importers: []string{"App/S/OrdSvc.cs"},
		},
		{
			name: "elixir, found by the module it declared",
			files: map[string]string{
				"mix.exs":           "defmodule X.MixProject do\nend\n",
				"lib/x/odd_name.ex": "defmodule X.Cart do\nend\n",
				"lib/x/checkout.ex": "defmodule X.Checkout do\n  alias X.Cart\nend\n",
			},
			delete: "lib/x/odd_name.ex", importers: []string{"lib/x/checkout.ex"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, warm := t.TempDir(), t.TempDir()
			gitInit(t, root)
			for p, c := range tc.files {
				write(t, filepath.Join(root, p), c)
			}
			gitCommitAll(t, root, "base")
			openAt(t, root, warm)
			if err := os.Remove(filepath.Join(root, tc.delete)); err != nil {
				t.Fatal(err)
			}

			check := func(when, cache string) {
				t.Helper()
				r, err := New(root, WithCacheDir(cache))
				if err != nil {
					t.Fatal(err)
				}
				defer r.Close()
				if got := r.ImportedBy(tc.delete); len(got) != 0 {
					t.Errorf("%s: ImportedBy before IncludeDeleted = %v, want none", when, got)
				}
				if err := r.IncludeDeleted([]string{tc.delete, "go.mod", "no/such/file.go"}); err != nil {
					t.Fatal(err)
				}
				if got := r.ImportedBy(tc.delete); !slices.Equal(got, tc.importers) {
					t.Errorf("%s: ImportedBy = %v, want %v", when, got, tc.importers)
				}
				found, err := r.Tests(tc.delete, -1)
				if err != nil {
					t.Fatal(err)
				}
				var tests []string
				for _, f := range found {
					tests = append(tests, f.Path)
				}
				if !slices.Equal(tests, tc.tests) {
					t.Errorf("%s: Tests = %v, want %v", when, tests, tc.tests)
				}
				if ctx, _ := r.Context(tc.delete); ctx.Status != StatusNotIndexed {
					t.Errorf("%s: a deleted file has status %q", when, ctx.Status)
				}
			}
			check("warm, uncommitted", warm)
			check("cold, uncommitted", t.TempDir())
			gitCommitAll(t, root, "delete")
			check("warm, committed", warm)
			check("cold, committed", t.TempDir())
		})
	}
}

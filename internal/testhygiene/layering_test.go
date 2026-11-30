package testhygiene

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The SQLite package's tests are about the store: SQL, persistence, constraints.
// A test that builds a whole WorldService there (hub, script runtime, real Lua) is
// a service or end-to-end test that only landed in this package because it is where
// a real store lives. Those belong in internal/service (on the kit's fakes) or
// internal/e2e (the small real-stack suite).

// worldServiceConstructors are the functions that build the service stack.
var worldServiceConstructors = map[string]bool{"NewWorldService": true, "NewWorldServiceWithConfig": true}

// layeringDebt lists the sqlite test files that predate this rule and still build a
// WorldService. They are allowed for now and must be rehomed later; a file that
// stops needing the exemption must be removed from this list (the guard checks).
var layeringDebt = map[string]bool{
	"world_test.go":               true,
	"world_authorization_test.go": true,
}

// findWorldServiceUses returns the lines in a Go file where a world service
// constructor is referenced, as pkg.NewWorldService or, with a dot import, bare.
func findWorldServiceUses(filename string, src any) ([]int, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var lines []int
	ast.Inspect(file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.SelectorExpr:
			if worldServiceConstructors[x.Sel.Name] {
				lines = append(lines, fset.Position(x.Sel.Pos()).Line)
			}
		case *ast.Ident:
			if worldServiceConstructors[x.Name] {
				lines = append(lines, fset.Position(x.Pos()).Line)
			}
		}
		return true
	})
	// A selector's Sel is also visited as an Ident: count each line once.
	sort.Ints(lines)
	out := lines[:0]
	for i, l := range lines {
		if i == 0 || l != lines[i-1] {
			out = append(out, l)
		}
	}
	return out, nil
}

func TestSQLiteTestsDoNotBuildTheWorldService(t *testing.T) {
	dir := filepath.Join(moduleRoot(t), "internal", "storage", "sqlite")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var bad []string
	used := map[string]bool{}
	checked := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		checked++
		lines, err := findWorldServiceUses(filepath.Join(dir, e.Name()), nil)
		if err != nil {
			t.Fatalf("parsing %s: %v", e.Name(), err)
		}
		if len(lines) == 0 {
			continue
		}
		used[e.Name()] = true
		if !layeringDebt[e.Name()] {
			bad = append(bad, fmt.Sprintf("%s:%d", e.Name(), lines[0]))
		}
	}
	if checked == 0 {
		t.Fatal("found no sqlite test files: is the directory wrong?")
	}
	if len(bad) > 0 {
		t.Fatalf("internal/storage/sqlite tests must exercise *Store alone. These build a WorldService; move them to the service kit "+
			"(internal/service) or to internal/e2e:\n  %s", strings.Join(bad, "\n  "))
	}
	for name := range layeringDebt {
		if !used[name] {
			t.Errorf("%s is on the layering-debt list but no longer builds a WorldService (or is gone): remove it from layeringDebt", name)
		}
	}
}

func TestLayeringFinderFlagsConstructorsOnly(t *testing.T) {
	const src = `package sqlite_test

import "x/service"

func a() { _ = service.NewWorldService(nil, nil) }
func b() { _ = service.NewWorldServiceWithConfig(nil, nil, service.WorldScriptConfig{}) }
func c() { _ = service.NewSession(1, nil, nil) }
func d() { f := service.NewWorldService; _ = f }
`
	lines, err := findWorldServiceUses("x_test.go", src)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int{5, 6, 8}; fmt.Sprint(lines) != fmt.Sprint(want) {
		t.Fatalf("lines = %v, want %v", lines, want)
	}
	dot := "package p\nimport . \"x/service\"\nfunc e() { _ = NewWorldService(nil, nil) }\n"
	if lines, _ := findWorldServiceUses("y_test.go", dot); len(lines) != 1 || lines[0] != 3 {
		t.Fatalf("dot-import use = %v, want line 3", lines)
	}
	if lines, _ := findWorldServiceUses("z_test.go", "package p\nfunc f() { /* NewWorldService */ }\n"); len(lines) != 0 {
		t.Fatalf("a comment was flagged: %v", lines)
	}
}

package testhygiene

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// Tests in this repository must not sleep. A sleep is either too short (flaky)
// or too long (slow), and it hides what the test is really waiting for. Wait on
// the thing itself instead: WorldService.Sync for the script runtime, an
// injected clock.Fake for time, a channel or WaitGroup for goroutines.
//
// If a sleep is genuinely unavoidable, say why on the same line or the line
// above the call:
//
//	<the sleep call>(d) // sleep-ok: waiting for an external process we cannot hook
//
// The reason is required, and the comment is searchable (grep sleep-ok).
const optOut = "sleep-ok:"

type sleepUse struct {
	file string
	line int
}

func (u sleepUse) String() string { return fmt.Sprintf("%s:%d", u.file, u.line) }

// findSleeps reports every use of the time package's Sleep function in src that has no opt-out comment.
// It resolves what the file calls the time package (an alias, or a dot import,
// where a bare Sleep is the same thing), so renaming the import does not hide a
// sleep. A reference that is not a call (assigning the function to a variable) counts too.
func findSleeps(filename string, src any) ([]sleepUse, error) {
	var text []byte
	switch src := src.(type) {
	case nil:
		var err error
		if text, err = os.ReadFile(filename); err != nil {
			return nil, err
		}
	case string:
		text = []byte(src)
	case []byte:
		text = src
	default:
		return nil, fmt.Errorf("unsupported source type %T", src)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, text, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	local, dot := "", false
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil || path != "time" {
			continue
		}
		switch {
		case imp.Name == nil:
			local = "time"
		case imp.Name.Name == ".":
			dot = true
		case imp.Name.Name == "_":
		default:
			local = imp.Name.Name
		}
	}
	if local == "" && !dot {
		return nil, nil
	}

	// Lines excused by an opt-out comment with a non-empty reason. A comment that
	// trails code excuses its own line; one on a line of its own also excuses the
	// line below it.
	allowed := map[int]bool{}
	for _, group := range f.Comments {
		for _, c := range group.List {
			body := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(c.Text, "//"), "/*"))
			if i := strings.Index(body, optOut); i >= 0 && strings.TrimSpace(strings.TrimSuffix(body[i+len(optOut):], "*/")) != "" {
				pos := fset.Position(c.Pos())
				standalone := strings.TrimSpace(string(text[pos.Offset-(pos.Column-1):pos.Offset])) == ""
				last := fset.Position(c.End()).Line
				if standalone {
					last++
				}
				for l := pos.Line; l <= last; l++ {
					allowed[l] = true
				}
			}
		}
	}

	var found []sleepUse
	ast.Inspect(f, func(n ast.Node) bool {
		var pos token.Pos
		switch n := n.(type) {
		case *ast.SelectorExpr:
			if id, ok := n.X.(*ast.Ident); ok && local != "" && id.Name == local && n.Sel.Name == "Sleep" {
				pos = n.Pos()
			}
		case *ast.CallExpr:
			if id, ok := n.Fun.(*ast.Ident); ok && dot && id.Name == "Sleep" {
				pos = n.Pos()
			}
		}
		if pos.IsValid() {
			if line := fset.Position(pos).Line; !allowed[line] {
				found = append(found, sleepUse{filename, line})
			}
		}
		return true
	})
	return found, nil
}

// moduleRoot walks up from the working directory to the directory with go.mod.
func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test's directory")
		}
		dir = parent
	}
}

func TestNoTestSleeps(t *testing.T) {
	root := moduleRoot(t)
	var bad []string
	checked := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); path != root && (strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules" || name == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		checked++
		uses, err := findSleeps(path, nil)
		if err != nil {
			return fmt.Errorf("parsing %s: %w", path, err)
		}
		for _, u := range uses {
			rel, _ := filepath.Rel(root, u.file)
			bad = append(bad, fmt.Sprintf("%s:%d", rel, u.line))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("found no _test.go files: is the module root wrong?")
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Fatalf("sleeps in tests (wait on the thing itself, or justify with a `// %s <reason>` comment):\n  %s",
			optOut, strings.Join(bad, "\n  "))
	}
}

func TestSleepFinderFlagsSleepsAndHonoursTheOptOut(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []int // flagged line numbers
	}{
		{"plain", "package p\nimport \"time\"\nfunc f() {\n\ttime.$S(1)\n}\n", []int{4}},
		{"aliased import", "package p\nimport tm \"time\"\nfunc f() {\n\ttm.Sleep(1)\n}\n", []int{4}},
		{"dot import", "package p\nimport . \"time\"\nfunc f() {\n\tSleep(1)\n}\n", []int{4}},
		{"function value", "package p\nimport \"time\"\nvar s = time.$S\n", []int{3}},
		{"grouped import", "package p\nimport (\n\t\"fmt\"\n\t\"time\"\n)\nfunc f() {\n\tfmt.Println()\n\ttime.$S(1)\n}\n", []int{8}},
		{"same-line opt-out", "package p\nimport \"time\"\nfunc f() {\n\ttime.$S(1) // sleep-ok: external process\n}\n", nil},
		{"previous-line opt-out", "package p\nimport \"time\"\nfunc f() {\n\t// sleep-ok: external process\n\ttime.$S(1)\n}\n", nil},
		{"opt-out without a reason does not count", "package p\nimport \"time\"\nfunc f() {\n\ttime.$S(1) // sleep-ok:\n}\n", []int{4}},
		{"opt-out two lines up does not count", "package p\nimport \"time\"\nfunc f() {\n\t// sleep-ok: nope\n\n\ttime.$S(1)\n}\n", []int{6}},
		{"a trailing comment excuses only its own line", "package p\nimport \"time\"\nfunc f() {\n\ttime.$S(1) // sleep-ok: reason\n\ttime.$S(2)\n}\n", []int{5}},
		{"other time functions are fine", "package p\nimport \"time\"\nfunc f() { _ = time.Now(); <-time.After(1) }\n", nil},
		{"a local called time without importing the package", "package p\nfunc f() {\n\ttime := struct{ Sleep func(int) }{}\n\ttime.$S(1)\n}\n", nil},
		{"blank import", "package p\nimport _ \"time\"\n", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := findSleeps("fixture_test.go", strings.ReplaceAll(c.src, "$S", "Sleep"))
			if err != nil {
				t.Fatal(err)
			}
			var lines []int
			for _, u := range got {
				lines = append(lines, u.line)
			}
			if fmt.Sprint(lines) != fmt.Sprint(c.want) {
				t.Fatalf("flagged lines %v, want %v", lines, c.want)
			}
			for _, u := range got {
				if u.file != "fixture_test.go" || !strings.HasPrefix(u.String(), "fixture_test.go:") {
					t.Fatalf("use renders as %q", u)
				}
			}
		})
	}
	if _, err := findSleeps("bad_test.go", "package"); err == nil {
		t.Fatal("a file that does not parse was not reported")
	}
}

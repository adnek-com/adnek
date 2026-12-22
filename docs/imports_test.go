package docs_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/adnek-com/adnek/internal/"

// TestImportBoundaries enforces the hard rules of docs/development/project-structure.md §2 on the non-test files
// under internal/: only app wires storage, storage packages import only their row types, authz imports nothing.
func TestImportBoundaries(t *testing.T) {
	storageAllowed := map[string][]string{
		"storage/clickhouse": {"event", "sites"},
		"storage/postgres":   {"event", "sites", "iam", "authz", "oauth", "audit", "notify", "sso", "export", "approval"},
	}
	imports := packageImports(t, "../internal")
	if len(imports) < 20 {
		t.Fatalf("found %d packages under internal/, the walk is broken", len(imports))
	}
	for pkg, deps := range imports {
		for _, dep := range deps {
			storagePkg := strings.HasPrefix(pkg, "storage/")
			switch {
			case pkg != "app" && !storagePkg && (dep == "app" || strings.HasPrefix(dep, "storage/")):
				t.Errorf("%s imports internal/%s: only internal/app (and cmd/adnek) wire storage", pkg, dep)
			case pkg == "authz":
				t.Errorf("authz imports internal/%s: it must stay pure", dep)
			case storagePkg && !strings.HasPrefix(dep, "storage/"):
				root := strings.Join(strings.SplitN(pkg, "/", 3)[:2], "/")
				if !slices.Contains(storageAllowed[root], dep) {
					t.Errorf("%s imports internal/%s: storage packages import only %v", pkg, dep, storageAllowed[root])
				}
			}
		}
	}
}

// packageImports maps each package under root (path relative to internal/) to the internal packages its non-test
// files import.
func packageImports(t *testing.T, root string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, filepath.Dir(path))
		pkg := filepath.ToSlash(rel)
		for _, spec := range f.Imports {
			p, _ := strconv.Unquote(spec.Path.Value)
			if dep, ok := strings.CutPrefix(p, module); ok && !slices.Contains(out[pkg], dep) {
				out[pkg] = append(out[pkg], dep)
			}
		}
		if out[pkg] == nil {
			out[pkg] = []string{}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

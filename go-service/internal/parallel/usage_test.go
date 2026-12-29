package parallel

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// guardedElsewhere are the go statements of the backend without a Catch in
// them, and why a panic there does not end the program.
var guardedElsewhere = map[string]string{
	"cmd/archive-center-go/main.go main":                                          "only shuts the server down",
	"internal/httpapi/complete_turn_idempotency.go executeCompleteTurnIdempotent": "only records a fixed answer",
	"internal/httpapi/memory_reprocessing_worker.go StartMemoryWorkers":           "runMemoryWorkers catches the panic of each wake",
	"internal/httpapi/memory_vector_replay_fork.go prefetch":                      "request catches the panic of its call",
}

func TestNoGoroutineCanEndTheBackend(t *testing.T) {
	root := filepath.Join("..", "..")
	unguarded := []string{}
	for _, dir := range []string{"internal", filepath.Join("cmd", "archive-center-go")} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			name, _ := filepath.Rel(root, path)
			name = filepath.ToSlash(name)
			if strings.HasPrefix(name, "internal/parallel/") {
				return nil
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				return err
			}
			for _, decl := range file.Decls {
				function, _ := decl.(*ast.FuncDecl)
				ast.Inspect(decl, func(node ast.Node) bool {
					switch node := node.(type) {
					case *ast.SelectorExpr:
						if of, ok := node.X.(*ast.Ident); ok && of.Name == "sync" && node.Sel.Name == "WaitGroup" {
							t.Errorf("%s uses sync.WaitGroup; parallel.Group also waits, and hands on a panic", name)
						}
					case *ast.GoStmt:
						if !callsCatch(node) {
							unguarded = append(unguarded, name+" "+function.Name.Name)
						}
					}
					return true
				})
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	slices.Sort(unguarded)
	allowed := []string{}
	for place := range guardedElsewhere {
		allowed = append(allowed, place)
	}
	slices.Sort(allowed)
	if unguarded = slices.Compact(unguarded); !reflect.DeepEqual(unguarded, allowed) {
		t.Errorf("goroutines without a Catch:\n%s\nallowed:\n%s", strings.Join(unguarded, "\n"), strings.Join(allowed, "\n"))
	}
}

func callsCatch(statement *ast.GoStmt) bool {
	found := false
	ast.Inspect(statement, func(node ast.Node) bool {
		if called, ok := node.(*ast.SelectorExpr); ok && called.Sel.Name == "Catch" {
			found = true
		}
		return !found
	})
	return found
}

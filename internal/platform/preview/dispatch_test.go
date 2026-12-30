package preview

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHelperDispatchFlag(t *testing.T) {
	if HelperFlag != "--cpa-preview-helper" {
		t.Fatalf("HelperFlag = %q, want %q", HelperFlag, "--cpa-preview-helper")
	}

	mainPath := filepath.Join("..", "..", "..", "cmd", "app", "main.go")
	src, err := os.ReadFile(mainPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			t.Skip("cmd/app/main.go not present relative to relocated test binary")
		}
		t.Fatal(err)
	}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, mainPath, src, 0)
	if err != nil {
		t.Fatalf("parse main.go: %v", err)
	}

	var mainFn *ast.FuncDecl
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Recv == nil && fn.Name.Name == "main" {
			mainFn = fn
			break
		}
	}
	if mainFn == nil || mainFn.Body == nil || len(mainFn.Body.List) == 0 {
		t.Fatal("main() function body not found in cmd/app/main.go")
	}

	firstIf, ok := mainFn.Body.List[0].(*ast.IfStmt)
	if !ok {
		t.Fatalf("expected first statement in main() to be helper dispatch if-statement, got %T", mainFn.Body.List[0])
	}

	start := fset.Position(firstIf.Pos()).Offset
	end := fset.Position(firstIf.End()).Offset
	snippet := string(src[start:end])
	for _, mustContain := range []string{`"--cpa-preview-helper"`, "preview.Supported()", "preview.RunHelper()", "os.Exit("} {
		if !strings.Contains(snippet, mustContain) {
			t.Fatalf("main() first statement missing %q:\n%s", mustContain, snippet)
		}
	}
}

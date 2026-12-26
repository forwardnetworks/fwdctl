package modelport

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// A function held in a package variable can be replaced by any importer, which could turn redaction off for every caller. Only the sentinel
// errors may be variables here.
func TestNoFunctionIsHeldInAVariable(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "modelport.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	funcs := 0
	for _, d := range f.Decls {
		switch x := d.(type) {
		case *ast.FuncDecl:
			funcs++
		case *ast.GenDecl:
			if x.Tok != token.VAR {
				continue
			}
			for _, s := range x.Specs {
				for _, n := range s.(*ast.ValueSpec).Names {
					if !strings.HasPrefix(n.Name, "Err") {
						t.Errorf("%s is a variable: an importer can replace it", n.Name)
					}
				}
			}
		}
	}
	if funcs == 0 {
		t.Error("no function was found, so nothing was checked")
	}
}

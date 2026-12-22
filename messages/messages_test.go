package messages_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/messages"
)

// codes finds the value of every Code* constant of the module. A constant that
// repeats another is found where the value is written.
func codes(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{} // value -> one place declaring it
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); name != ".." && (strings.HasPrefix(name, ".") || name == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			decl, ok := n.(*ast.GenDecl)
			if !ok || decl.Tok != token.CONST {
				return true
			}
			for _, spec := range decl.Specs {
				v := spec.(*ast.ValueSpec)
				for i, name := range v.Names {
					if !strings.HasPrefix(name.Name, "Code") {
						continue
					}
					var value ast.Expr
					if i < len(v.Values) {
						value = v.Values[i]
					}
					switch x := value.(type) {
					case *ast.BasicLit:
						s, err := strconv.Unquote(x.Value)
						if err != nil {
							t.Errorf("%s: %s is not a string", path, name)
						}
						out[s] = path + " " + name.Name
					case *ast.SelectorExpr:
					case *ast.Ident:
					default:
						t.Errorf("%s: cannot read the value of %s", path, name)
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func check(t *testing.T, e eta.FieldError, where string) {
	t.Helper()
	e.Message = "the fallback"
	ar, en := messages.Arabic(e), messages.English(e)
	if ar == e.Message || ar == "" || !strings.ContainsAny(ar, "ابتسمنل") {
		t.Errorf("no Arabic for %q (%s): %q", e.Code, where, ar)
	}
	if en == e.Message || en == "" {
		t.Errorf("no English for %q (%s)", e.Code, where)
	}
}

func TestEveryCodeHasText(t *testing.T) {
	found := codes(t)
	if len(found) < 30 {
		t.Fatalf("only %d codes found: %v", len(found), found)
	}
	for code, where := range found {
		check(t, eta.FieldError{Code: code}, where)
		check(t, eta.FieldError{Code: code, Field: "lines[0]"}, where)
	}
}

func TestSignatureCodes(t *testing.T) {
	list := []int{4040, 4041, 4042, 4043, 4044, 4045, 4046, 4048, 4049, 4062, 4164}
	for _, r := range [][2]int{{4065, 4079}, {4101, 4108}, {4151, 4159}} {
		for c := r[0]; c <= r[1]; c++ {
			list = append(list, c)
		}
	}
	for _, c := range list {
		check(t, eta.FieldError{Code: strconv.Itoa(c)}, "ITIDA")
	}
}

func TestPrecedenceAndFallback(t *testing.T) {
	e := eta.FieldError{Code: "4043", Message: "Invalid tax", MessageAr: "ضريبة غير صحيحة"}
	if got := messages.Arabic(e); got != e.MessageAr {
		t.Errorf("ETA's text lost: %s", got)
	}
	e = eta.FieldError{Code: "CF999", Message: "something new"}
	if messages.Arabic(e) != e.Message || messages.English(e) != e.Message {
		t.Error("no fallback")
	}
	repeated := messages.Arabic(eta.FieldError{Code: "duplicate", Field: "lines[0].taxes[1].taxType"})
	if repeated == messages.Arabic(eta.FieldError{Code: "duplicate"}) {
		t.Error("the two meanings of duplicate share a text")
	}
}

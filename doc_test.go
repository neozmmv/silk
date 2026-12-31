package silk

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The API reference is made from comments, so a name without one is a hole in
// it. The rules are in AGENTS.md, under "Code documentation".
func TestEverythingExportedIsDocumented(t *testing.T) {
	fset := token.NewFileSet()
	packages := map[string][]*ast.File{} // by directory
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			hidden := strings.HasPrefix(d.Name(), ".") && path != "."
			if hidden || path == "docs" || path == "examples" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		dir := filepath.Dir(path)
		packages[dir] = append(packages[dir], f)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(packages["."]) == 0 || len(packages["key"]) == 0 {
		t.Fatal("the source code was not found")
	}
	for _, files := range packages {
		for _, missing := range undocumented(fset, files) {
			t.Errorf("%s has no doc comment", missing)
		}
	}
}

// undocumented lists what a package exports without a doc comment, each as
// "file:line: name".
func undocumented(fset *token.FileSet, files []*ast.File) []string {
	var missing []string
	check := func(n ast.Node, name string, docs ...*ast.CommentGroup) {
		for _, doc := range docs {
			if doc.Text() != "" { // directives such as //go:embed don't count
				return
			}
		}
		pos := fset.Position(n.Pos())
		missing = append(missing, fmt.Sprintf("%s:%d: %s", pos.Filename, pos.Line, name))
	}

	var packageDocs []*ast.CommentGroup
	for _, f := range files {
		packageDocs = append(packageDocs, f.Doc)
	}
	check(files[0].Name, "package "+files[0].Name.Name, packageDocs...)

	for _, f := range files {
		for _, decl := range f.Decls {
			switch decl := decl.(type) {
			case *ast.FuncDecl:
				name := decl.Name.Name
				if decl.Recv != nil {
					receiver := typeName(decl.Recv.List[0].Type)
					if !ast.IsExported(receiver) {
						continue
					}
					name = receiver + "." + name
				}
				if decl.Name.IsExported() {
					check(decl, name, decl.Doc)
				}
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					switch spec := spec.(type) {
					case *ast.ValueSpec:
						docs := []*ast.CommentGroup{spec.Doc}
						// Constants may share the comment of their group.
						// Variables only have one there if they are alone.
						if decl.Tok == token.CONST || !decl.Lparen.IsValid() {
							docs = append(docs, decl.Doc)
						}
						for _, name := range spec.Names {
							if name.IsExported() {
								check(name, name.Name, docs...)
							}
						}
					case *ast.TypeSpec:
						if !spec.Name.IsExported() {
							continue
						}
						docs := []*ast.CommentGroup{spec.Doc}
						if !decl.Lparen.IsValid() {
							docs = append(docs, decl.Doc)
						}
						check(spec, spec.Name.Name, docs...)
						checkMembers(fset, spec, check)
					}
				}
			}
		}
	}
	return missing
}

// checkMembers checks the fields of a struct or the methods of an interface.
func checkMembers(fset *token.FileSet, spec *ast.TypeSpec, check func(ast.Node, string, ...*ast.CommentGroup)) {
	switch typ := spec.Type.(type) {
	case *ast.StructType:
		// A comment also covers the fields right below it, up to a blank line
		// or another comment.
		var shared *ast.CommentGroup
		lastLine := 0
		for _, field := range typ.Fields.List {
			if field.Doc != nil || fset.Position(field.Pos()).Line > lastLine+1 {
				shared = field.Doc
			}
			lastLine = fset.Position(field.End()).Line
			if len(field.Names) == 0 { // embedded
				if name := typeName(field.Type); ast.IsExported(name) {
					check(field, spec.Name.Name+"."+name, shared)
				}
			}
			for _, name := range field.Names {
				if name.IsExported() {
					check(name, spec.Name.Name+"."+name.Name, shared)
				}
			}
		}
	case *ast.InterfaceType:
		for _, method := range typ.Methods.List {
			for _, name := range method.Names { // none if embedded
				if name.IsExported() {
					check(name, spec.Name.Name+"."+name.Name, method.Doc)
				}
			}
		}
	}
}

// typeName returns the name in a receiver or embedded field, such as T for
// *T, T[P] and pkg.T.
func typeName(expr ast.Expr) string {
	switch expr := expr.(type) {
	case *ast.Ident:
		return expr.Name
	case *ast.StarExpr:
		return typeName(expr.X)
	case *ast.IndexExpr:
		return typeName(expr.X)
	case *ast.IndexListExpr:
		return typeName(expr.X)
	case *ast.SelectorExpr:
		return expr.Sel.Name
	}
	return ""
}

// A checker that misses something would look the same as good documentation.
func TestUndocumented(t *testing.T) {
	const source = `package p

type Bad struct {
	Field int

	// A and B share this.
	A int
	B int

	Alone int
	hidden int
	Embedded
}

func (*Bad) Method() {}
func (Bad) hidden() {}

type Generic[T any] struct{} // not a doc comment

func (*Generic[T]) Method() {}

// Good is documented.
type Good interface {
	// Fine is documented.
	Fine()
	Missing()
}

type hidden struct{ Field int }

func (hidden) Method() {}

func Func() {}

//go:noinline
func Directive() {}

const Const = 1

// These share a comment.
const (
	C1 = 1
	C2 = 2
)

const (
	C3 = 3
	// C4 is documented.
	C4 = 4
)

// Var is documented.
var Var int

// This is not enough for variables.
var (
	V1 int
	// V2 is documented.
	V2 int
)
`
	want := []string{
		"p.go:1: package p",
		"p.go:3: Bad", "p.go:4: Bad.Field", "p.go:10: Bad.Alone", "p.go:12: Bad.Embedded",
		"p.go:15: Bad.Method",
		"p.go:18: Generic", "p.go:20: Generic.Method",
		"p.go:26: Good.Missing",
		"p.go:33: Func", "p.go:36: Directive",
		"p.go:38: Const", "p.go:47: C3",
		"p.go:57: V1",
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p.go", source, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	if got := undocumented(fset, []*ast.File{f}); !slices.Equal(got, want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

package advisor

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const app = "demo/app" // where a patch may change something: see internal/lab

// Target is the function that shall need less energy, and what the model has to know about it.
type Target struct {
	Function string // as EcoBPF shows it, such as search.rankNaive
	File     string // relative to the repository
	Head     string // its first line, such as "func rankNaive(c *Corpus, query string, limit int) []Result {"
	Source   string // that file
	Uses     string // what the file uses from the other files of its package

	files []file // the package
	at    int    // which of them is File
}

// Find looks for a function of On Campus in the repository at src. The name is the one that
// EcoBPF shows, with or without the import path.
func Find(src, function string) (Target, error) {
	t := Target{Function: function[strings.LastIndex(function, "/")+1:]}
	pkg, name, ok := strings.Cut(t.Function, ".")
	if !ok {
		return t, fmt.Errorf("%q has no package: use a name like search.rankNaive", function)
	}
	var folder string
	err := filepath.WalkDir(filepath.Join(src, app), func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && d.Name() == pkg {
			folder = path
		}
		return err
	})
	if err != nil {
		return t, fmt.Errorf("-src must be the EcoBPF repository: %w", err)
	}
	if folder == "" {
		return t, fmt.Errorf("%s has no package %s", app, pkg)
	}
	files, err := readPackage(folder)
	if err != nil {
		return t, err
	}
	for i, f := range files {
		for _, d := range f.decls {
			if fn, ok := d.node.(*ast.FuncDecl); ok && nameOf(fn) == name && fn.Body != nil {
				t.File, t.Source = filepath.ToSlash(filepath.Join(app, pkg, f.name)), f.source
				t.Uses = uses(files, i)
				t.Head = f.source[d.body:f.offset(fn.Body.Lbrace)] + "{"
				t.files, t.at = files, i
				return t, nil
			}
		}
	}
	return t, fmt.Errorf("no function %s in %s/%s", name, app, pkg)
}

// file is a parsed file, and decl one thing that it declares.
type file struct {
	name, source string
	set          *token.FileSet
	syntax       *ast.File
	decls        []decl
}

// offset is where a position is in the source.
func (f file) offset(p token.Pos) int { return f.set.Position(p).Offset }

type decl struct {
	node           ast.Decl
	names          []string // none for an init function, of which there can be many
	from, body, to int      // where it is in the source: its comment, itself, its end
	text           string   // from its comment to its end
}

func readPackage(folder string) ([]file, error) {
	paths, err := filepath.Glob(filepath.Join(folder, "*.go"))
	if err != nil {
		return nil, err
	}
	var out []file
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		f, err := parse(filepath.Base(p), string(data))
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		return nil, errors.New("no Go files in " + folder)
	}
	return out, nil
}

func parse(name, source string) (file, error) {
	set := token.NewFileSet()
	syntax, err := parser.ParseFile(set, name, source, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return file{}, err
	}
	f := file{name: name, source: source, set: set, syntax: syntax}
	for _, d := range syntax.Decls {
		from := d.Pos()
		var names []string
		switch d := d.(type) {
		case *ast.FuncDecl:
			if names = []string{nameOf(d)}; names[0] == "init" {
				names = nil
			}
			if d.Doc != nil {
				from = d.Doc.Pos()
			}
		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				continue
			}
			if d.Doc != nil {
				from = d.Doc.Pos()
			}
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					names = append(names, s.Name.Name)
				case *ast.ValueSpec:
					for _, n := range s.Names {
						names = append(names, n.Name)
					}
				}
			}
		}
		a, b := f.offset(from), f.offset(d.End())
		f.decls = append(f.decls, decl{d, names, a, f.offset(d.Pos()), b, source[a:b]})
	}
	return f, nil
}

// nameOf is a function's name as EcoBPF shows it: rankNaive, or (*Server).search for a method.
func nameOf(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	switch t := fn.Recv.List[0].Type.(type) {
	case *ast.StarExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return "(*" + id.Name + ")." + fn.Name.Name
		}
	case *ast.Ident:
		return t.Name + "." + fn.Name.Name
	}
	return fn.Name.Name
}

// uses is the source of everything that files[i] takes from the other files, and of the
// types that those need.
func uses(files []file, i int) string {
	declared := map[string][2]int{} // name → file, declaration
	for n, f := range files {
		for m, d := range f.decls {
			for _, name := range d.names {
				declared[name] = [2]int{n, m}
			}
		}
	}
	found := map[[2]int]bool{}
	var look func(ast.Node, bool)
	look = func(node ast.Node, all bool) {
		ast.Inspect(node, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr: // in c.Docs, only c can be something of the package
				look(n.X, all)
				return false
			case *ast.Ident:
				at, ok := declared[n.Name]
				if !ok || found[at] || at[0] == i {
					return true
				}
				d := files[at[0]].decls[at[1]].node
				gen, isGen := d.(*ast.GenDecl)
				isType := isGen && gen.Tok == token.TYPE
				if !all && !isType {
					return true
				}
				found[at] = true
				if isType {
					look(d, false)
				}
			}
			return true
		})
	}
	for _, d := range files[i].decls {
		look(d.node, true)
	}
	order := make([][2]int, 0, len(found))
	for at := range found {
		order = append(order, at)
	}
	slices.SortFunc(order, func(a, b [2]int) int { return slices.Compare(a[:], b[:]) })
	var out strings.Builder
	for _, at := range order {
		out.WriteString(files[at[0]].decls[at[1]].text + "\n\n")
	}
	return strings.TrimSpace(out.String())
}

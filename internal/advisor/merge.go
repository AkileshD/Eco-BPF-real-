package advisor

import (
	"fmt"
	"go/ast"
	"go/format"
	"go/scanner"
	"go/token"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	clause  = regexp.MustCompile(`(?m)^package (\w+).*$`)
	version = regexp.MustCompile(`^v[0-9]+$`)
)

// merge puts the declarations of an answer into the target's file. One that the file has
// already is replaced, and a new one goes to the end. The work can also be in a function that
// the target calls, so a new version of that one will do. Small models like to repeat what
// they were shown of the other files: that is left out. They also forget the package line, or
// write it below the imports.
func (t Target) merge(block string) (string, error) {
	pkg := t.files[t.at].syntax.Name.Name
	if at := clause.FindStringSubmatchIndex(block); at != nil {
		if name := block[at[2]:at[3]]; name != pkg {
			return "", fmt.Errorf("the file is in package %s, not %s", pkg, name)
		}
		block = block[:at[0]] + block[at[1]:]
	}
	answer, err := parse("answer.go", "package "+pkg+"\n\n"+block)
	if err != nil {
		return "", fmt.Errorf("this is not Go: %w", err)
	}
	type change struct {
		from, to int
		text     string
	}
	var changes []change
	var added strings.Builder
	for _, d := range answer.decls {
		in, old := t.declares(d.names)
		switch {
		case in == nil:
			added.WriteString("\n" + d.text + "\n")
		case in.name == t.files[t.at].name:
			if len(d.names) < len(old.names) {
				return "", fmt.Errorf("%s is declared together with %s: give all of it", d.names[0], strings.Join(old.names, ", "))
			}
			if d.from == d.body { // the new one has no comment, so the old one stays
				old.from = old.body
			}
			changes = append(changes, change{old.from, old.to, d.text})
		case !same(d, old):
			return "", fmt.Errorf("%s is in another file, %s, which must stay as it is. Give your version another name", d.names[0], in.name)
		}
	}
	if len(changes) == 0 {
		_, function, _ := strings.Cut(t.Function, ".")
		return "", fmt.Errorf("the new function %s is missing", function)
	}
	source := t.Source
	slices.SortFunc(changes, func(a, b change) int { return b.from - a.from }) // from the end, so that the places stay right
	for _, c := range changes {
		source = source[:c.from] + c.text + source[c.to:]
	}
	return imports(source+added.String(), answer.syntax.Imports)
}

// declares returns the file and the declaration that has one of the names.
func (t Target) declares(names []string) (*file, decl) {
	for i := range t.files {
		for _, d := range t.files[i].decls {
			if slices.ContainsFunc(names, func(n string) bool { return slices.Contains(d.names, n) }) {
				return &t.files[i], d
			}
		}
	}
	return nil, decl{}
}

// same reports whether two declarations say the same. Comments and layout don't count.
func same(a, b decl) bool { return slices.Equal(tokens(a.text), tokens(b.text)) }

func tokens(source string) (out []string) {
	var s scanner.Scanner
	s.Init(token.NewFileSet().AddFile("", -1, len(source)), []byte(source), nil, 0) // 0: without comments
	for {
		_, kind, text := s.Scan()
		switch kind {
		case token.EOF:
			return out
		case token.SEMICOLON, token.COMMA: // a line break can add one
		default:
			out = append(out, kind.String()+" "+text)
		}
	}
}

// imports gives the source the imports that it uses, from its own and from more.
func imports(source string, more []*ast.ImportSpec) (string, error) {
	f, err := parse("new.go", source)
	if err != nil {
		return "", err
	}
	used := map[string]bool{}
	ast.Inspect(f.syntax, func(n ast.Node) bool {
		if s, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := s.X.(*ast.Ident); ok {
				used[id.Name] = true
			}
		}
		return true
	})
	var std, others []string
	for _, s := range append(slices.Clone(f.syntax.Imports), more...) {
		where, err := strconv.Unquote(s.Path.Value)
		if err != nil {
			return "", err
		}
		name, line := path.Base(where), s.Path.Value
		if version.MatchString(name) { // such as math/rand/v2
			name = path.Base(path.Dir(where))
		}
		if s.Name != nil {
			name, line = s.Name.Name, s.Name.Name+" "+line
		}
		first, _, _ := strings.Cut(where, "/")
		switch {
		case !used[name] && name != "_" && name != ".":
		case strings.Contains(first, "."):
			others = append(others, line)
		default:
			std = append(std, line)
		}
	}
	std, others = unique(std), unique(others)
	block := ""
	switch len(std) + len(others) {
	case 0:
	case 1:
		block = "import " + strings.Join(append(std, others...), "")
	default:
		block = "import (\n" + strings.Join(std, "\n") + "\n\n" + strings.Join(others, "\n") + "\n)"
	}
	from := f.offset(f.syntax.Name.End())
	to := from
	for _, d := range f.syntax.Decls {
		if gen, ok := d.(*ast.GenDecl); ok && gen.Tok == token.IMPORT {
			to = f.offset(gen.End())
		}
	}
	tidy, err := format.Source([]byte(source[:from] + "\n\n" + block + source[to:]))
	return string(tidy), err
}

func unique(lines []string) []string {
	slices.Sort(lines)
	return slices.Compact(lines)
}

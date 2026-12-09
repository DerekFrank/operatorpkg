package gen

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
)

// imports are the generated file's imports, each under a name that clashes with no other import and no declaration of
// the package. A package imports under the name the package's own files give it, if they give it one, so that the
// generated file reads as they do, else its package name, numbered from 2 on a clash.
type imports struct {
	self      string
	scope     *types.Scope
	preferred map[string]string
	byPath    map[string]string
	names     map[string]bool
}

func newImports(pkg *packages.Package, outputFile string) *imports {
	im := &imports{self: pkg.PkgPath, scope: pkg.Types.Scope(), preferred: map[string]string{}, byPath: map[string]string{},
		names: map[string]bool{}}
	files := slices.Clone(pkg.Syntax)
	slices.SortFunc(files, func(a, b *ast.File) int {
		return strings.Compare(pkg.Fset.Position(a.Package).Filename, pkg.Fset.Position(b.Package).Filename)
	})
	for _, f := range files {
		if filepath.Base(pkg.Fset.Position(f.Package).Filename) == outputFile {
			continue
		}
		for _, spec := range f.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil || spec.Name == nil || spec.Name.Name == "_" || spec.Name.Name == "." {
				continue
			}
			if _, ok := im.preferred[path]; !ok {
				im.preferred[path] = spec.Name.Name
			}
		}
	}
	return im
}

// add imports path, whose package is named name, and returns the name the generated file refers to it by.
func (im *imports) add(path, name string) string {
	if n, ok := im.byPath[path]; ok {
		return n
	}
	candidates := []string{name}
	if p, ok := im.preferred[path]; ok {
		candidates = []string{p, name}
	}
	for i := 2; ; i++ {
		for _, c := range candidates {
			if token.IsIdentifier(c) && !im.names[c] && im.scope.Lookup(c) == nil {
				im.byPath[path], im.names[c] = c, true
				return c
			}
		}
		candidates = []string{fmt.Sprintf("%s%d", name, i)}
	}
}

// qualifier qualifies a type's package for types.TypeString, importing it.
func (im *imports) qualifier(p *types.Package) string {
	if p.Path() == im.self {
		return ""
	}
	return im.add(p.Path(), p.Name())
}

// write writes the import declaration, in gofmt's order, by path.
func (im *imports) write(w *bytes.Buffer) {
	if len(im.byPath) == 0 {
		return
	}
	paths := make([]string, 0, len(im.byPath))
	for p := range im.byPath {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	w.WriteString("import (\n")
	for _, group := range [][]string{std(paths, true), std(paths, false)} {
		for _, p := range group {
			if n := im.byPath[p]; n == lastElem(p) {
				fmt.Fprintf(w, "\t%q\n", p)
			} else {
				fmt.Fprintf(w, "\t%s %q\n", n, p)
			}
		}
		if len(group) > 0 {
			w.WriteString("\n")
		}
	}
	w.WriteString(")\n\n")
}

// std returns the paths of the standard library, or of the others.
func std(paths []string, want bool) []string {
	var out []string
	for _, p := range paths {
		if isStd := !strings.Contains(strings.Split(p, "/")[0], "."); isStd == want {
			out = append(out, p)
		}
	}
	return out
}

func lastElem(path string) string { return path[strings.LastIndex(path, "/")+1:] }

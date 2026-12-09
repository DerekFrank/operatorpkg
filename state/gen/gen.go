// Package gen generates the code a package of state stores repeats by hand: the Equal of a struct, field by field
// (+state:equal); a Derived struct's aliases of its store's types and its Fields, each FieldAt compared as
// +state:equal compares, a held field's a HoldableField (+state:derived, +state:holds); the SubsetSpec of a struct that
// copies paths out of an entry (+state:subset); and a contribution's Update, Equal and Covers, of a standard kind
// (+state:contribution). It loads packages with go/packages and writes one file per package, zz_generated.state.go by
// default, whose bytes depend only on the package's source, so that verify can diff a rerun.
package gen

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"
)

const (
	// DefaultStatePackage is the import path of the state package the generated code refers to.
	DefaultStatePackage = "github.com/awslabs/operatorpkg/state"
	// DefaultOutputFile is the name of the file Generate writes in each package.
	DefaultOutputFile = "zz_generated.state.go"
)

// Config configures Generate.
type Config struct {
	// StatePackage is the import path of the state package, DefaultStatePackage if empty.
	StatePackage string
	// OutputFile is the base name of the generated file, DefaultOutputFile if empty.
	OutputFile string
	// Dir is the directory packages are loaded from, the current directory if empty.
	Dir string
}

func (c Config) withDefaults() Config {
	if c.StatePackage == "" {
		c.StatePackage = DefaultStatePackage
	}
	if c.OutputFile == "" {
		c.OutputFile = DefaultOutputFile
	}
	return c
}

// File is a generated file: Content to write at Path, or nil for a package without markers, whose stale file at Path,
// if any, is to be removed.
type File struct {
	Path    string
	Content []byte
}

// Error is a problem with a marker or the type it marks, at a position in the source. Pos is where the problem is: the
// marker's comment, at the column of its //, for a malformed marker, a bad option or argument of one, such as a key= or
// source= type that doesn't resolve, a marker where none belongs, and a generated name that clashes; the type name's
// identifier for a type that can't have its markers or already has a method they generate; and the field's name for a
// field of a marked type that can't be generated, such as one whose type isn't comparable. A clash of a generated helper
// is at the first file's package clause. Pos is never the column of an argument within a marker.
type Error struct {
	Pos token.Position
	Msg string
}

func (e Error) Error() string { return fmt.Sprintf("%s: %s", e.Pos, e.Msg) }

// Errors are the problems Generate found, in source order.
type Errors []Error

func (e Errors) Error() string {
	lines := make([]string, len(e))
	for i, err := range e {
		lines[i] = err.Error()
	}
	return strings.Join(lines, "\n")
}

// Generate loads the packages patterns name and returns the generated file of each, by package path. It returns
// Errors if a marker or a type it marks is wrong, and then no files.
func Generate(cfg Config, patterns ...string) ([]File, error) {
	cfg = cfg.withDefaults()
	pkgs, err := load(cfg, patterns)
	if err != nil {
		return nil, err
	}
	var files []File
	var errs Errors
	for _, pkg := range pkgs {
		g := newPkgGen(cfg, pkg)
		content := g.generate()
		slices.SortStableFunc(g.errs, func(a, b Error) int {
			if c := strings.Compare(a.Pos.Filename, b.Pos.Filename); c != 0 {
				return c
			}
			return a.Pos.Offset - b.Pos.Offset
		})
		errs = append(errs, g.errs...)
		files = append(files, File{Path: filepath.Join(g.dir, cfg.OutputFile), Content: content})
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return files, nil
}

// load loads the packages, parsing each without its generated file, which may be stale, so that the source alone
// decides the output. The generated file's declarations are then missing, so type errors, such as a reference to Fields,
// are expected; a field whose type didn't check is reported where it's read. A dependency keeps its generated file,
// whose Equals the package's may call. The packages are type-checked from source, dependencies included, since the
// export data of a package that doesn't compile without its generated file can't be built.
func load(cfg Config, patterns []string) ([]*packages.Package, error) {
	roots, err := packages.Load(&packages.Config{Mode: packages.NeedName | packages.NeedFiles, Dir: cfg.Dir}, patterns...)
	if err != nil {
		return nil, fmt.Errorf("loading %s: %w", strings.Join(patterns, " "), err)
	}
	generated := map[string]bool{}
	for _, pkg := range roots {
		for _, f := range pkg.GoFiles {
			generated[filepath.Join(filepath.Dir(f), cfg.OutputFile)] = true
		}
	}
	pcfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo |
			packages.NeedImports | packages.NeedDeps,
		Dir: cfg.Dir,
		ParseFile: func(fset *token.FileSet, filename string, src []byte) (*ast.File, error) {
			if generated[filename] {
				return parser.ParseFile(fset, filename, src, parser.PackageClauseOnly)
			}
			return parser.ParseFile(fset, filename, src, parser.ParseComments|parser.AllErrors)
		},
	}
	pkgs, err := packages.Load(pcfg, patterns...)
	if err != nil {
		return nil, fmt.Errorf("loading %s: %w", strings.Join(patterns, " "), err)
	}
	if len(pkgs) == 0 {
		return nil, fmt.Errorf("no packages match %s", strings.Join(patterns, " "))
	}
	var errs []error
	for _, pkg := range pkgs {
		for _, e := range pkg.Errors {
			if e.Kind != packages.TypeError {
				errs = append(errs, e)
			}
		}
		if len(pkg.GoFiles) == 0 && len(pkg.Errors) == 0 {
			errs = append(errs, fmt.Errorf("package %s has no Go files", pkg.PkgPath))
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	slices.SortFunc(pkgs, func(a, b *packages.Package) int { return strings.Compare(a.PkgPath, b.PkgPath) })
	return pkgs, nil
}

// pkgGen generates one package's file.
type pkgGen struct {
	cfg     Config
	pkg     *packages.Package
	dir     string
	imports *imports
	errs    Errors
	// equal are the package's types that have a generated Equal, which isn't declared while the package loads.
	equal map[*types.TypeName]bool
	// declared are the names the generated file declares, so far, and where the source asked for them.
	declared map[string]token.Pos
	// selfContributions are the package's types whose generated contribution folds into themselves, which a field held
	// on may be, whose methods aren't declared while the package loads.
	selfContributions map[*types.TypeName]bool
	// helpers are the helper functions the generated code calls, by name, written once at the end of the file.
	helpers map[string]string
	// typeErr is the package's first type error, which explains a field of an invalid type.
	typeErr string
}

func newPkgGen(cfg Config, pkg *packages.Package) *pkgGen {
	g := &pkgGen{cfg: cfg, pkg: pkg, equal: map[*types.TypeName]bool{}, declared: map[string]token.Pos{},
		selfContributions: map[*types.TypeName]bool{}, helpers: map[string]string{}}
	g.dir = filepath.Dir(pkg.GoFiles[0])
	g.imports = newImports(pkg, cfg.OutputFile)
	for _, e := range pkg.Errors {
		if e.Kind == packages.TypeError {
			g.typeErr = e.Msg
			break
		}
	}
	return g
}

func (g *pkgGen) errorf(pos token.Pos, format string, args ...any) {
	g.errs = append(g.errs, Error{Pos: g.pkg.Fset.Position(pos), Msg: fmt.Sprintf(format, args...)})
}

// declare reserves name for a declaration of the generated file, reporting a clash with the package's own
// declarations or another generated one.
func (g *pkgGen) declare(name string, pos token.Pos) bool {
	if obj := g.pkg.Types.Scope().Lookup(name); obj != nil {
		g.errorf(pos, "generated %s clashes with %s declared at %s", name, name, g.pkg.Fset.Position(obj.Pos()))
		return false
	}
	if prev, ok := g.declared[name]; ok {
		g.errorf(pos, "generated %s clashes with %s generated for %s", name, name, g.pkg.Fset.Position(prev))
		return false
	}
	g.declared[name] = pos
	return true
}

// generate returns the package's generated file, or nil if it has no markers or has errors.
func (g *pkgGen) generate() []byte {
	marked := g.markers()
	if len(marked) == 0 {
		return nil
	}
	for _, m := range marked {
		if m.hasEqual() {
			g.equal[m.obj] = true
		}
	}
	for _, m := range marked {
		if m.contribution != nil {
			m.contrib = g.contributionOf(m)
			if m.contrib != nil && types.Identical(m.contrib.into, m.obj.Type()) {
				g.selfContributions[m.obj] = true
			}
		}
	}
	kinds := g.derivedKinds(marked)
	var body bytes.Buffer
	for _, m := range marked {
		if m.derived != nil {
			if k := kinds[m.obj]; k != nil {
				g.writeDerived(&body, k)
			}
		}
		if m.subset != nil {
			g.writeSubset(&body, m, kinds)
		}
		if m.contrib != nil && m.contrib.kind == "keyed" {
			g.writeKeyedEqual(&body, m)
		} else if m.hasEqual() && (m.contribution == nil || m.contrib != nil || m.equal != nil || m.subset != nil) {
			g.writeEqual(&body, m)
		}
		if m.contrib != nil {
			g.writeContribution(&body, m)
		}
	}
	g.writeHelpers(&body)
	if len(g.errs) > 0 {
		return nil
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "// Code generated by state-gen. DO NOT EDIT.\n\npackage %s\n\n", g.pkg.Name)
	g.imports.write(&out)
	out.Write(body.Bytes())
	src, err := format.Source(out.Bytes())
	if err != nil {
		// The generator wrote invalid Go: a bug in the generator, not the source.
		panic(fmt.Sprintf("state-gen wrote invalid Go for %s: %v\n%s", g.pkg.PkgPath, err, out.Bytes()))
	}
	return src
}

// typeString returns t as the generated file spells it, importing what it names.
func (g *pkgGen) typeString(t types.Type) string { return types.TypeString(t, g.imports.qualifier) }

// stateRef returns name qualified by the state package.
func (g *pkgGen) stateRef(name string) string {
	return g.imports.add(g.cfg.StatePackage, "state") + "." + name
}

// invalid reports whether t didn't type-check, explaining it at pos.
func (g *pkgGen) invalid(t types.Type, pos token.Pos, what string) bool {
	if t == nil || t == types.Typ[types.Invalid] {
		g.errorf(pos, "%s has an invalid type; the package doesn't type-check: %s", what, g.typeErr)
		return true
	}
	return false
}

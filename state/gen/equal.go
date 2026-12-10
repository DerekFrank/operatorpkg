package gen

import (
	"bytes"
	"fmt"
	"go/types"
	"path/filepath"
	"slices"
	"strings"
)

const quantityPath = "k8s.io/apimachinery/pkg/api/resource"

// Costs order an Equal's comparisons, cheapest first, so that two values that differ return early.
const (
	costWord       = iota // ==, of a basic type, a pointer, a channel, or a Versioned's Version
	costComparable        // == of a composite value, a struct, an array or an interface
	costQuantity          // resource.Quantity's Cmp
	costMethod            // a nested type's Equal
	costCollection        // a map or a slice, element by element
)

// comparison is how two values of a type compare.
type comparison struct {
	cost int
	// eq is whether the comparison is ==, so that a map or slice of the type compares with maps.Equal or slices.Equal.
	eq bool
	// expr returns the expression comparing a and b.
	expr func(a, b string) string
}

func operator(cost int) comparison {
	return comparison{cost: cost, eq: true, expr: func(a, b string) string { return a + " == " + b }}
}

// compare returns how two values of t compare, or why they can't.
func (g *pkgGen) compare(t types.Type) (comparison, error) {
	if b, ok := t.(*types.Basic); ok && b.Kind() == types.Invalid {
		return comparison{}, fmt.Errorf("its type is invalid; the package doesn't type-check: %s", g.typeErr)
	}
	switch {
	case g.isVersioned(t):
		return comparison{cost: costWord, expr: func(a, b string) string { return a + ".Version == " + b + ".Version" }}, nil
	case isNamed(t, quantityPath, "Quantity"):
		return comparison{cost: costQuantity, expr: func(a, b string) string { return a + ".Cmp(" + b + ") == 0" }}, nil
	case g.hasEqual(t):
		return comparison{cost: costMethod, expr: func(a, b string) string { return a + ".Equal(" + b + ")" }}, nil
	}
	switch u := t.Underlying().(type) {
	case *types.Pointer:
		// A pointer to a comparable value other than a struct, such as an *int, compares by what it points to: two nil
		// pointers are equal, and one nil is unequal. A pointer to a struct, or to a value that isn't comparable,
		// compares by identity.
		if _, isStruct := u.Elem().Underlying().(*types.Struct); !isStruct && types.Comparable(u.Elem()) {
			return comparison{cost: costWord, expr: func(a, b string) string {
				return fmt.Sprintf("(%s == %s || %s != nil && %s != nil && *%s == *%s)", a, b, a, b, a, b)
			}}, nil
		}
		return operator(costWord), nil
	case *types.Chan:
		return operator(costWord), nil
	case *types.Basic:
		return operator(costWord), nil
	case *types.Map:
		elem, err := g.compare(u.Elem())
		if err != nil {
			return comparison{}, fmt.Errorf("its values: %w", err)
		}
		return g.collection(t, u.Elem(), "maps", elem), nil
	case *types.Slice:
		elem, err := g.compare(u.Elem())
		if err != nil {
			return comparison{}, fmt.Errorf("its elements: %w", err)
		}
		return g.collection(t, u.Elem(), "slices", elem), nil
	}
	if types.Comparable(t) {
		return operator(costComparable), nil
	}
	return comparison{}, fmt.Errorf("%s is not comparable and has no Equal(%s) bool method; give it one, or a +state:equal marker",
		g.typeString(t), g.typeString(t))
}

// collection compares a map or a slice of elem by pkg's Equal, or by its EqualFunc.
func (g *pkgGen) collection(t, elemType types.Type, pkg string, elem comparison) comparison {
	ref := g.imports.add(pkg, pkg)
	if elem.eq {
		return comparison{cost: costCollection, expr: func(a, b string) string {
			return fmt.Sprintf("%s.Equal(%s, %s)", ref, a, b)
		}}
	}
	elemName := g.typeString(elemType)
	return comparison{cost: costCollection, expr: func(a, b string) string {
		return fmt.Sprintf("%s.EqualFunc(%s, %s, func(x, y %s) bool { return %s })", ref, a, b, elemName, elem.expr("x", "y"))
	}}
}

// isVersioned reports whether t is the state package's Versioned.
func (g *pkgGen) isVersioned(t types.Type) bool {
	_, ok := g.versionedValue(t)
	return ok
}

// versionedValue returns F of a state.Versioned[F].
func (g *pkgGen) versionedValue(t types.Type) (types.Type, bool) {
	n, ok := types.Unalias(t).(*types.Named)
	if !ok || !isNamed(n.Origin(), g.cfg.StatePackage, "Versioned") || n.TypeArgs().Len() != 1 {
		return nil, false
	}
	return n.TypeArgs().At(0), true
}

func isNamed(t types.Type, path, name string) bool {
	n, ok := types.Unalias(t).(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == path && n.Obj().Name() == name
}

// hasEqual reports whether t, other than a pointer, has Equal(t) bool declared in source, or is a type whose Equal a
// generated file declares, of the run or of a marked dependency, as its markers say. An Equal declared in a
// dependency's generated file doesn't count: that file may be stale, and the markers alone decide what it declares.
func (g *pkgGen) hasEqual(t types.Type) bool {
	if _, ok := t.Underlying().(*types.Pointer); ok {
		return false
	}
	if n, ok := types.Unalias(t).(*types.Named); ok && g.equal[n.Obj()] {
		return true
	}
	obj, _, _ := types.LookupFieldOrMethod(t, true, g.pkg.Types, "Equal")
	fn, ok := obj.(*types.Func)
	if !ok || filepath.Base(g.pkg.Fset.Position(fn.Pos()).Filename) == g.cfg.OutputFile {
		return false
	}
	sig := fn.Type().(*types.Signature)
	return sig.Params().Len() == 1 && types.Identical(sig.Params().At(0).Type(), t) &&
		sig.Results().Len() == 1 && types.Identical(sig.Results().At(0).Type(), types.Typ[types.Bool])
}

// writeEqual writes m's type's Equal, comparing its fields cheapest first, in declaration order among equal costs.
func (g *pkgGen) writeEqual(w *bytes.Buffer, m *marked) {
	name := m.obj.Name()
	if n, ok := m.obj.Type().(*types.Named); ok {
		for i := range n.NumMethods() {
			if fn := n.Method(i); fn.Name() == "Equal" {
				g.errorf(m.obj.Pos(), "%s has an Equal method at %s; remove it, or the +state marker that generates one",
					name, g.pkg.Fset.Position(fn.Pos()))
				return
			}
		}
	}
	type term struct {
		cost int
		expr string
	}
	var terms []term
	ok := true
	for i := range m.st.NumFields() {
		f := m.st.Field(i)
		if f.Name() == "_" {
			continue
		}
		c, err := g.compare(f.Type())
		if err != nil {
			g.errorf(f.Pos(), "field %s.%s: %v", name, f.Name(), err)
			ok = false
			continue
		}
		terms = append(terms, term{cost: c.cost, expr: c.expr("a."+f.Name(), "b."+f.Name())})
	}
	if !ok {
		return
	}
	slices.SortStableFunc(terms, func(x, y term) int { return x.cost - y.cost })
	exprs := make([]string, len(terms))
	for i, t := range terms {
		exprs[i] = t.expr
	}
	if len(exprs) == 0 {
		exprs = []string{"true"}
	}
	fmt.Fprintf(w, "// Equal reports whether a and b are equal, field by field.\n")
	fmt.Fprintf(w, "func (a %s) Equal(b %s) bool {\n\treturn %s\n}\n\n", name, name, strings.Join(exprs, " &&\n\t\t"))
}

package gen

import (
	"bytes"
	"fmt"
	"go/types"
	"slices"
	"strings"
)

// assignment fills one field of a subset: under conds, each a pointer along the path that must not be nil, it's
// assigned expr.
type assignment struct {
	field string
	conds []string
	expr  string
}

// writeSubset writes m's SubsetSpec, filling its fields from its paths.
func (g *pkgGen) writeSubset(w *bytes.Buffer, m *marked, kinds map[*types.TypeName]*kind) {
	mk := m.subset
	k := g.subsetKind(m, kinds)
	if k == nil {
		return
	}
	name := m.obj.Name()
	if n := m.st.NumFields(); n != len(mk.paths) {
		g.errorf(mk.pos, "+state:subset names %d paths, and %s has %d fields; its fields map to the paths in order", len(mk.paths), name, n)
		return
	}
	var assigns []assignment
	var reads []int
	ok := true
	for i, path := range mk.paths {
		f := m.st.Field(i)
		if f.Name() == "_" {
			g.errorf(f.Pos(), "field %d of %s is blank; a subset fills each of its fields", i, name)
			ok = false
			continue
		}
		a, slot, good := g.assign(k, m, f, path)
		if !good {
			ok = false
			continue
		}
		assigns = append(assigns, a)
		if slot >= 0 && !slices.Contains(reads, slot) {
			reads = append(reads, slot)
		}
	}
	if !ok {
		return
	}
	varName := name + "Subset"
	if !g.declare(varName, mk.pos) {
		return
	}
	slices.Sort(reads)

	fmt.Fprintf(w, "// %s is the subset of the entries of %s that %s holds.\n", varName, k.what(), name)
	fmt.Fprintf(w, "var %s = %s[%s, %s, %s, %s]{\n", varName, g.stateRef("SubsetSpec"),
		g.typeString(k.key), g.typeString(k.object), k.m.obj.Name(), name)
	fmt.Fprintf(w, "\tOf: func(_ %s, e %s) %s {\n\t\tvar s %s\n", g.typeString(k.key), k.entry(), name, name)
	for _, a := range assigns {
		if len(a.conds) == 0 {
			fmt.Fprintf(w, "\t\ts.%s = %s\n", a.field, a.expr)
			continue
		}
		fmt.Fprintf(w, "\t\tif %s {\n\t\t\ts.%s = %s\n\t\t}\n", strings.Join(a.conds, " && "), a.field, a.expr)
	}
	w.WriteString("\t\treturn s\n\t},\n")
	if len(reads) > 0 {
		slots := make([]string, len(reads))
		for i, slot := range reads {
			slots[i] = k.fieldsVar() + "." + k.fields[slot].Name() + ".Slot()"
		}
		fmt.Fprintf(w, "\tReadsDerived: []int{%s},\n", strings.Join(slots, ", "))
	}
	w.WriteString("}\n\n")
}

// subsetKind returns the kind m's subset reads: the package's one, or the one its store= names.
func (g *pkgGen) subsetKind(m *marked, kinds map[*types.TypeName]*kind) *kind {
	all := g.markedKinds(kinds)
	store, named := m.subset.opts["store"]
	switch {
	case len(all) == 0:
		g.errorf(m.subset.pos, "+state:subset of %s reads a store's entries, and the package has no +state:derived type", m.obj.Name())
		return nil
	case named:
		for _, k := range all {
			if k.store == store {
				return k
			}
		}
		g.errorf(m.subset.pos, "+state:subset store=%s names no +state:derived store of the package", store)
		return nil
	case len(all) > 1:
		g.errorf(m.subset.pos, "the package has %d +state:derived types, so +state:subset of %s needs store=Name", len(all), m.obj.Name())
		return nil
	}
	return all[0]
}

// markedKinds returns the kinds in source order.
func (g *pkgGen) markedKinds(kinds map[*types.TypeName]*kind) []*kind {
	var out []*kind
	for _, k := range kinds {
		out = append(out, k)
	}
	slices.SortFunc(out, func(a, b *kind) int { return int(a.m.obj.Pos() - b.m.obj.Pos()) })
	return out
}

// assign returns how the subset field f is filled from path, and the slot of the Derived field the path reads, -1 for
// an Object path.
func (g *pkgGen) assign(k *kind, m *marked, f *types.Var, path string) (assignment, int, bool) {
	fail := func(format string, args ...any) (assignment, int, bool) {
		g.errorf(f.Pos(), "field %s.%s, path %s: %s", m.obj.Name(), f.Name(), path, fmt.Sprintf(format, args...))
		return assignment{}, -1, false
	}
	if g.invalid(f.Type(), f.Pos(), "field "+m.obj.Name()+"."+f.Name()) {
		return assignment{}, -1, false
	}
	segs := strings.Split(path, ".")
	a := assignment{field: f.Name()}
	var t types.Type
	slot := -1
	switch segs[0] {
	case "Object":
		t, a.expr = k.object, "e.Object"
	case "Derived":
		if len(segs) < 2 {
			return fail("a Derived path names a field of %s", k.m.obj.Name())
		}
		t, a.expr = k.m.obj.Type(), "e.Derived"
	default:
		return fail("a path starts at Object or Derived")
	}
	for i, seg := range segs[1:] {
		if p, ok := t.Underlying().(*types.Pointer); ok {
			a.conds = append(a.conds, a.expr+" != nil")
			t = p.Elem()
		}
		obj, index, _ := types.LookupFieldOrMethod(t, false, g.pkg.Types, seg)
		field, ok := obj.(*types.Var)
		if !ok || !field.IsField() {
			return fail("%s has no field %s", g.typeString(t), seg)
		}
		// Spell out a promoted field's embedded fields, each of which may be a pointer to check.
		st, ok := t.Underlying().(*types.Struct)
		if !ok {
			return fail("%s has no field %s", g.typeString(t), seg)
		}
		for j, idx := range index {
			ef := st.Field(idx)
			if i == 0 && j == 0 && segs[0] == "Derived" {
				slot = k.slot(ef)
			}
			a.expr += "." + ef.Name()
			t = ef.Type()
			if j < len(index)-1 {
				if p, ok := t.Underlying().(*types.Pointer); ok {
					a.conds = append(a.conds, a.expr+" != nil")
					t = p.Elem()
				}
				st, _ = t.Underlying().(*types.Struct)
			}
		}
	}
	if value, ok := g.versionedValue(f.Type()); ok {
		switch {
		case segs[0] != "Derived":
			return fail("a Versioned field reads a Derived field's version, and an Object path has none")
		case len(segs) != 2 || len(a.conds) > 0 || strings.Count(a.expr, ".") != 2:
			return fail("a Versioned field reads a whole Derived field, Derived.Name, which has the version")
		case !types.Identical(value, t):
			return fail("%s is a %s, and the field is a %s", path, g.typeString(t), g.typeString(f.Type()))
		}
		handle := k.fieldsVar() + "." + k.fields[slot].Name()
		if k.holdable(k.fields[slot]) {
			// VersionedOf takes the Field a HoldableField embeds.
			handle += ".Field"
		}
		return assignment{field: f.Name(), expr: fmt.Sprintf("%s(%s, e)", g.stateRef("VersionedOf"), handle)}, slot, true
	}
	if !types.Identical(f.Type(), t) {
		return fail("%s is a %s, and the field is a %s", path, g.typeString(t), g.typeString(f.Type()))
	}
	return a, slot, true
}

package gen

import (
	"bytes"
	"fmt"
	"go/token"
	"go/types"
	"strings"
	"unicode"
	"unicode/utf8"
)

// kind is a store's kind, a +state:derived marker's: its Derived struct, key and object types, and the names of what
// the generated file declares for it.
type kind struct {
	m      *marked
	store  string // the marker's store=, empty if it has none
	key    types.Type
	object types.Type
	// prefix is what the kind's declarations are prefixed with: the store, if the package has more than one kind.
	prefix string
	// fields are the Derived struct's fields, by slot.
	fields []*types.Var
	// sources are the source key types of the held fields' holds.
	sources map[*types.Var]types.Type
}

func (k *kind) entry() string  { return k.prefix + "Entry" }
func (k *kind) reader() string { return k.prefix + "Reader" }
func (k *kind) change() string { return k.prefix + "Change" }
func (k *kind) fieldsVar() string {
	return k.prefix + "Fields"
}
func (k *kind) objectStore() string {
	if k.prefix == "" {
		return "objectStore"
	}
	return lowerFirst(k.prefix) + "ObjectStore"
}

// what names the kind's store in doc comments.
func (k *kind) what() string {
	if k.store != "" {
		return "the " + k.store + " store"
	}
	return "the store of " + k.m.obj.Name()
}

// holdable reports whether the Derived struct's field f is marked +state:holds.
func (k *kind) holdable(f *types.Var) bool {
	_, ok := k.m.holds[f]
	return ok
}

// slot returns the slot of the Derived struct's field f, or -1.
func (k *kind) slot(f *types.Var) int {
	for i, field := range k.fields {
		if field == f {
			return i
		}
	}
	return -1
}

func lowerFirst(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToLower(r)) + s[n:]
}

// derivedKinds returns the package's kinds by their Derived type, reporting what's wrong with their markers.
func (g *pkgGen) derivedKinds(marked []*marked) map[*types.TypeName]*kind {
	var kinds []*kind
	for _, m := range marked {
		if m.derived == nil {
			continue
		}
		if k := g.kindOf(m); k != nil {
			kinds = append(kinds, k)
		}
	}
	out := map[*types.TypeName]*kind{}
	stores := map[string]*kind{}
	for _, k := range kinds {
		if len(kinds) > 1 {
			if k.store == "" {
				g.errorf(k.m.derived.pos, "the package has %d +state:derived types, so %s's needs store=Name", len(kinds), k.m.obj.Name())
				continue
			}
			if prev, ok := stores[k.store]; ok {
				g.errorf(k.m.derived.pos, "store=%s is %s's too, at %s", k.store, prev.m.obj.Name(), g.pkg.Fset.Position(prev.m.derived.pos))
				continue
			}
			stores[k.store] = k
			k.prefix = k.store
		}
		out[k.m.obj] = k
	}
	return out
}

// kindOf returns m's kind, resolving its key and object types in the scope of its declaration.
func (g *pkgGen) kindOf(m *marked) *kind {
	k := &kind{m: m, store: m.derived.opts["store"]}
	var ok bool
	if k.key, ok = g.resolveType(m.derived.pos, m.obj.Pos(), "derived", "key", m.derived.opts["key"]); !ok {
		return nil
	}
	if !types.Comparable(k.key) {
		g.errorf(m.derived.pos, "+state:derived key=%s is not comparable", m.derived.opts["key"])
		return nil
	}
	if k.object, ok = g.resolveType(m.derived.pos, m.obj.Pos(), "derived", "object", m.derived.opts["object"]); !ok {
		return nil
	}
	for i := range m.st.NumFields() {
		f := m.st.Field(i)
		if f.Name() == "_" {
			continue
		}
		if g.invalid(f.Type(), f.Pos(), "field "+m.obj.Name()+"."+f.Name()) {
			return nil
		}
		if h, ok := m.holds[f]; ok {
			if why := g.notContribution(f.Type()); why != "" {
				g.errorf(h.pos, "%s field %s.%s: %s", holdsMarker, m.obj.Name(), f.Name(), why)
				return nil
			}
			source := k.key
			if h.source != "" {
				if source, ok = g.resolveType(h.pos, m.obj.Pos(), "holds", "source", h.source); !ok {
					return nil
				}
				if !types.Comparable(source) {
					g.errorf(h.pos, "%s source=%s is not comparable", holdsMarker, h.source)
					return nil
				}
			}
			if k.sources == nil {
				k.sources = map[*types.Var]types.Type{}
			}
			k.sources[f] = source
		}
		k.fields = append(k.fields, f)
	}
	return k
}

// notContribution returns why t isn't its own Contribution, as a field held on is, empty if it is: its methods are
// Update(field, prev t) t, Equal(t) bool and Covers(t) bool.
func (g *pkgGen) notContribution(t types.Type) string {
	if n, ok := types.Unalias(t).(*types.Named); ok && g.selfContributions[n.Obj()] {
		return ""
	}
	name := g.typeString(t)
	want := map[string]string{
		"Update": "Update(field " + name + ", prev " + name + ") " + name,
		"Equal":  "Equal(" + name + ") bool",
		"Covers": "Covers(" + name + ") bool",
	}
	mset := types.NewMethodSet(t)
	var missing []string
	for _, method := range []string{"Update", "Equal", "Covers"} {
		sel := mset.Lookup(nil, method)
		if sel == nil || !g.contributes(sel.Type().(*types.Signature), method, t) {
			missing = append(missing, want[method])
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return name + " is not a state.Contribution of itself: it has no method " + strings.Join(missing, ", nor ")
}

// contributes reports whether sig is the signature of a Contribution's method of t.
func (g *pkgGen) contributes(sig *types.Signature, method string, t types.Type) bool {
	params, results := sig.Params(), sig.Results()
	if method == "Update" {
		return params.Len() == 2 && types.Identical(params.At(0).Type(), t) && types.Identical(params.At(1).Type(), t) &&
			results.Len() == 1 && types.Identical(results.At(0).Type(), t)
	}
	return params.Len() == 1 && types.Identical(params.At(0).Type(), t) &&
		results.Len() == 1 && types.Identical(results.At(0).Type(), types.Typ[types.Bool])
}

// resolveType resolves expr, a marker's type, in the scope at pos.
func (g *pkgGen) resolveType(markerPos, pos token.Pos, marker, opt, expr string) (types.Type, bool) {
	tv, err := types.Eval(g.pkg.Fset, g.pkg.Types, pos, expr)
	switch {
	case err != nil:
		g.errorf(markerPos, "+state:%s %s=%s doesn't resolve: %v; import its package in the file", marker, opt, expr, err)
		return nil, false
	case !tv.IsType():
		g.errorf(markerPos, "+state:%s %s=%s is not a type", marker, opt, expr)
		return nil, false
	}
	return tv.Type, true
}

// writeDerived writes the kind's aliases and Fields.
func (g *pkgGen) writeDerived(w *bytes.Buffer, k *kind) {
	pos := k.m.derived.pos
	for _, name := range []string{k.entry(), k.reader(), k.change(), k.objectStore(), k.fieldsVar()} {
		if !g.declare(name, pos) {
			return
		}
	}
	d := k.m.obj.Name()
	key, object := g.typeString(k.key), g.typeString(k.object)
	params := key + ", " + object + ", " + d
	fmt.Fprintf(w, "// %s is an entry of %s: a %s and its %s.\n", k.entry(), k.what(), object, d)
	fmt.Fprintf(w, "type %s = %s[%s, %s]\n\n", k.entry(), g.stateRef("Entry"), object, d)
	fmt.Fprintf(w, "// %s reads %s.\n", k.reader(), k.what())
	fmt.Fprintf(w, "type %s = %s[%s]\n\n", k.reader(), g.stateRef("Reader"), params)
	fmt.Fprintf(w, "// %s is a change of an entry of %s.\n", k.change(), k.what())
	fmt.Fprintf(w, "type %s = %s[%s]\n\n", k.change(), g.stateRef("Change"), params)
	fmt.Fprintf(w, "// %s is %s and its writes.\n", k.objectStore(), k.what())
	fmt.Fprintf(w, "type %s = %s[%s]\n\n", k.objectStore(), g.stateRef("Store"), params)

	var decl, init strings.Builder
	for slot, f := range k.fields {
		t := g.typeString(f.Type())
		name := g.pkg.Name + "." + d + "." + f.Name()
		ptr := fmt.Sprintf("func(d *%s) *%s { return &d.%s }", d, t, f.Name())
		if k.holdable(f) {
			source := g.typeString(k.sources[f])
			fmt.Fprintf(&decl, "\t%s %s[%s, %s, %s]\n", f.Name(), g.stateRef("HoldableField"), source, params, t)
			fmt.Fprintf(&init, "\t%s: %s[%s, %s](%d, %q, %s),\n", f.Name(), g.stateRef("HoldableFieldAt"), source, params, slot, name, ptr)
			continue
		}
		eq, err := g.compare(f.Type())
		if err != nil {
			g.errorf(f.Pos(), "+state:derived field %s.%s, which a commit compares to version it: %v", d, f.Name(), err)
			continue
		}
		equal := fmt.Sprintf("func(a, b %s) bool { return %s }", t, eq.expr("a", "b"))
		fmt.Fprintf(&decl, "\t%s %s[%s, %s]\n", f.Name(), g.stateRef("Field"), d, t)
		fmt.Fprintf(&init, "\t%s: %s(%d, %q, %s, %s),\n", f.Name(), g.stateRef("FieldAt"), slot, name, ptr, equal)
	}
	fmt.Fprintf(w, "// %s are %s's fields, by slot, in declaration order: a state.HoldableField for one marked %s,\n", k.fieldsVar(), d, holdsMarker)
	fmt.Fprintf(w, "// which holds are made on, and a state.Field for any other.\n")
	fmt.Fprintf(w, "var %s = struct {\n%s}{\n%s}\n\n", k.fieldsVar(), decl.String(), init.String())
}

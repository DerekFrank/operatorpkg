package gen

import (
	"bytes"
	"fmt"
	"go/token"
	"go/types"
	"strings"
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
	// notes is the kind's Notes struct, its marker's notes=, nil for a kind without notes, and noteFields its fields,
	// by slot after the Derived struct's: a store's Derived and note fields share its slots.
	notes      *marked
	noteFields []*types.Var
	// sources are the source key types of the permit and note fields' permits and notes.
	sources map[*types.Var]types.Type
}

func (k *kind) entry() string  { return k.prefix + "Entry" }
func (k *kind) reader() string { return k.prefix + "Reader" }
func (k *kind) fieldsVar() string {
	return k.prefix + "Fields"
}
func (k *kind) storeType() string { return k.prefix + "Store" }

// what names the kind's store in doc comments.
func (k *kind) what() string {
	if k.store != "" {
		return "the " + k.store + " store"
	}
	return "the store of " + k.m.obj.Name()
}

// writer returns the marker of the Derived struct's field f, +state:permits, and whether it has one.
func (k *kind) writer(f *types.Var) (string, bool) {
	h, ok := k.m.writers[f]
	return h.marker, ok
}

// notesType returns the kind's Notes type as the generated file spells it, struct{} for a kind without notes.
func (k *kind) notesType() string {
	if k.notes == nil {
		return "struct{}"
	}
	return k.notes.obj.Name()
}

// derivedKinds returns the package's kinds by their Derived type, reporting what's wrong with their markers.
func (g *pkgGen) derivedKinds(all []*marked) map[*types.TypeName]*kind {
	var kinds []*kind
	for _, m := range all {
		if m.derived == nil {
			continue
		}
		if k := g.kindOf(m); k != nil {
			kinds = append(kinds, k)
		}
	}
	notes := map[string]*marked{}
	for _, m := range all {
		if m.notes {
			notes[m.obj.Name()] = m
		}
	}
	claimed := map[*types.TypeName]*kind{}
	for _, k := range kinds {
		name, ok := k.m.derived.opts["notes"]
		if !ok {
			continue
		}
		n := notes[name]
		switch {
		case n == nil:
			g.errorf(k.m.derived.pos, "+state:derived notes=%s names no struct of the package whose fields are marked %s", name, notesMarker)
			continue
		case claimed[n.obj] != nil:
			g.errorf(k.m.derived.pos, "+state:derived notes=%s is %s's notes too: a Notes struct is one kind's", name, claimed[n.obj].m.obj.Name())
			continue
		}
		claimed[n.obj] = k
		g.notesOf(k, n)
	}
	for _, m := range all {
		if m.notes && claimed[m.obj] == nil {
			g.errorf(m.obj.Pos(), "%s has fields marked %s, but no +state:derived names it notes=%s", m.obj.Name(), notesMarker, m.obj.Name())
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
	k := &kind{m: m, store: m.derived.opts["store"], sources: map[*types.Var]types.Type{}}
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
		if h, ok := m.writers[f]; ok {
			source, ok := g.writerSource(k, m, f, h)
			if !ok {
				return nil
			}
			k.sources[f] = source
		}
		k.fields = append(k.fields, f)
	}
	return k
}

// notesOf records n as k's Notes struct, each of whose fields is a note field, resolving their sources, and reporting
// a field without +state:notes or one named as a field of k's Derived struct, which share k's Fields.
func (g *pkgGen) notesOf(k *kind, n *marked) {
	derived := map[string]bool{}
	for _, f := range k.fields {
		derived[f.Name()] = true
	}
	var fields []*types.Var
	for i := range n.st.NumFields() {
		f := n.st.Field(i)
		if f.Name() == "_" {
			continue
		}
		if g.invalid(f.Type(), f.Pos(), "field "+n.obj.Name()+"."+f.Name()) {
			return
		}
		h, ok := n.writers[f]
		switch {
		case !ok:
			g.errorf(f.Pos(), "field %s.%s of a Notes struct has no %s: each field of a kind's Notes is a note, which its Notetaker writes",
				n.obj.Name(), f.Name(), notesMarker)
			return
		case derived[f.Name()]:
			g.errorf(h.pos, "note field %s.%s has the name of %s.%s, and the two share Fields", n.obj.Name(), f.Name(), k.m.obj.Name(), f.Name())
			return
		}
		source, ok := g.writerSource(k, n, f, h)
		if !ok {
			return
		}
		k.sources[f] = source
		fields = append(fields, f)
	}
	k.notes, k.noteFields = n, fields
}

// writerSource returns the source key type of m's field f, which h marks +state:permits or +state:notes, of k: the
// marker's source=, or k's key. It reports a field that isn't its own Contribution, or a source that doesn't resolve.
func (g *pkgGen) writerSource(k *kind, m *marked, f *types.Var, h fieldMarker) (types.Type, bool) {
	if why := g.notContribution(f.Type()); why != "" {
		g.errorf(h.pos, "%s field %s.%s: %s", h.marker, m.obj.Name(), f.Name(), why)
		return nil, false
	}
	if h.source == "" {
		return k.key, true
	}
	source, ok := g.resolveType(h.pos, m.obj.Pos(), strings.TrimPrefix(h.marker, markerPrefix), "source", h.source)
	if !ok {
		return nil, false
	}
	if !types.Comparable(source) {
		g.errorf(h.pos, "%s source=%s is not comparable", h.marker, h.source)
		return nil, false
	}
	return source, true
}

// notContribution returns why t isn't its own Contribution, as a permit or note field is, empty if it is: its methods are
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
	for _, name := range []string{k.entry(), k.reader(), k.storeType(), k.fieldsVar()} {
		if !g.declare(name, pos) {
			return
		}
	}
	d, n := k.m.obj.Name(), k.notesType()
	key, object := g.typeString(k.key), g.typeString(k.object)
	params := key + ", " + object + ", " + d + ", " + n
	if k.notes != nil {
		fmt.Fprintf(w, "// %s is an entry of %s: a %s, its %s and its %s.\n", k.entry(), k.what(), object, d, n)
	} else {
		fmt.Fprintf(w, "// %s is an entry of %s: a %s and its %s.\n", k.entry(), k.what(), object, d)
	}
	fmt.Fprintf(w, "type %s = %s[%s, %s, %s]\n\n", k.entry(), g.stateRef("Entry"), object, d, n)
	fmt.Fprintf(w, "// %s reads %s.\n", k.reader(), k.what())
	fmt.Fprintf(w, "type %s = %s[%s]\n\n", k.reader(), g.stateRef("Reader"), params)
	fmt.Fprintf(w, "// %s is %s and its writes.\n", k.storeType(), k.what())
	fmt.Fprintf(w, "type %s = %s[%s]\n\n", k.storeType(), g.stateRef("Store"), params)

	var decl, init strings.Builder
	for slot, f := range k.fields {
		t := g.typeString(f.Type())
		name := g.pkg.Name + "." + d + "." + f.Name()
		ptr := fmt.Sprintf("func(d *%s) *%s { return &d.%s }", d, t, f.Name())
		if _, ok := k.writer(f); ok {
			source := g.typeString(k.sources[f])
			fmt.Fprintf(&decl, "\t%s %s[%s, %s, %s]\n", f.Name(), g.stateRef("PermitField"), source, params, t)
			fmt.Fprintf(&init, "\t%s: %s[%s, %s, %s, %s](%d, %q, %s),\n", f.Name(), g.stateRef("PermitFieldAt"), source, key, object, n, slot, name, ptr)
			continue
		}
		eq, err := g.compare(f.Type())
		if err != nil {
			g.errorf(f.Pos(), "+state:derived field %s.%s, which a commit compares to version it: %v", d, f.Name(), err)
			continue
		}
		equal := fmt.Sprintf("func(a, b %s) bool { return %s }", t, eq.expr("a", "b"))
		fmt.Fprintf(&decl, "\t%s %s[%s, %s]\n", f.Name(), g.stateRef("DerivedField"), params, t)
		fmt.Fprintf(&init, "\t%s: %s[%s, %s, %s](%d, %q, %s, %s),\n", f.Name(), g.stateRef("DerivedFieldAt"), key, object, n, slot, name, ptr, equal)
	}
	for i, f := range k.noteFields {
		t := g.typeString(f.Type())
		name := g.pkg.Name + "." + n + "." + f.Name()
		ptr := fmt.Sprintf("func(n *%s) *%s { return &n.%s }", n, t, f.Name())
		source := g.typeString(k.sources[f])
		fmt.Fprintf(&decl, "\t%s %s[%s, %s, %s]\n", f.Name(), g.stateRef("NoteField"), source, params, t)
		fmt.Fprintf(&init, "\t%s: %s[%s, %s, %s, %s](%d, %q, %s),\n", f.Name(), g.stateRef("NoteFieldAt"), source, key, object, d, len(k.fields)+i, name, ptr)
	}
	if k.notes != nil {
		fmt.Fprintf(w, "// %s are %s's fields, by slot, in declaration order, and then %s's: a state.PermitField for\n", k.fieldsVar(), d, n)
		fmt.Fprintf(w, "// one marked %s, which an Issuer issues permits on, a state.DerivedField, which only\n", permitsMarker)
		fmt.Fprintf(w, "// Derivers write, for any other of %s's, and a state.NoteField, which a Notetaker writes, for each of %s's.\n", d, n)
	} else {
		fmt.Fprintf(w, "// %s are %s's fields, by slot, in declaration order: a state.PermitField for one marked\n", k.fieldsVar(), d)
		fmt.Fprintf(w, "// %s, which an Issuer issues permits on, and a state.DerivedField, which only Derivers\n", permitsMarker)
		fmt.Fprintf(w, "// write, for any other.\n")
	}
	fmt.Fprintf(w, "var %s = struct {\n%s}{\n%s}\n\n", k.fieldsVar(), decl.String(), init.String())
}

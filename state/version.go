/*
Copyright The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package state

import (
	"fmt"
	"reflect"
	"slices"
	"sync"
	"unsafe"
)

// A field's slot is its index among the fields of its type, a Derived or a Notes type: what its version is kept at. A
// store's Derived and note fields share its slots, which its handles supply. Only a top-level field of a struct has one,
// or the whole Derived of a type that isn't a struct: a FieldAt of a field nested in
// another, or of a promoted one, panics. Slots are per type, not per store, so a Field names its field in every store
// of the type, and a generated handle supplies its slot. A field is told apart from the type's other fields by the
// address its ptr returns within one probe value of the type.
var (
	slotsMu sync.Mutex
	// slots are the fields of each Derived type that have a slot, by the type's nil pointer.
	slots = map[any]*typeSlots{}
)

// typeSlots are the fields of one Derived type that have taken a slot: the probe value of the type, and the address
// within it of each field, at its slot.
type typeSlots struct {
	probe  any
	fields []any
	// changed are, by slot, the func(a, b *D) bool a FieldAt gives a field, which returns whether the field differs
	// in b from a, nil for a field no FieldAt named.
	changed []any
}

// topLevelLocked returns the address field, a FieldAt's ptr, picks out of t's probe, and panics unless it's a top-level
// field of D of type F, or the whole of a D that isn't a struct: only those have a slot.
func topLevelLocked[D, F any](t *typeSlots, field func(*D) *F) any {
	probe := t.probe.(*D)
	at := field(probe)
	d, f := reflect.TypeFor[D](), reflect.TypeFor[F]()
	if d.Kind() != reflect.Struct {
		if any(at) != any(probe) && d == f {
			panic(fmt.Sprintf("a field func of %s returns another %s than the one it's given", d, f))
		}
		if d != f {
			panic(fmt.Sprintf("a field func of %s, which isn't a struct, returns a %s rather than the whole Derived", d, f))
		}
		return at
	}
	v := reflect.ValueOf(probe).Elem()
	addr := reflect.ValueOf(at).Pointer()
	for i := range d.NumField() {
		if fv := v.Field(i); fv.Type() == f && fv.Addr().Pointer() == addr {
			return at
		}
	}
	panic(fmt.Sprintf("a field func of %s returns a %s that isn't one of its top-level fields: only a top-level Derived field has a version slot, so make it one", d, f))
}

// typeSlotsLocked returns D's fields with a slot, under slotsMu.
func typeSlotsLocked[D any]() *typeSlots {
	t, ok := slots[(*D)(nil)]
	if !ok {
		t = &typeSlots{probe: new(D)}
		slots[(*D)(nil)] = t
	}
	return t
}

// fieldVersions are an entry's Derived field versions, by slot: a slot past its end, or at 0, is a field no commit has
// changed. A stored one is never modified, so that an entry holds its versions as it holds its Derived, shared and
// unchanging, and two entries whose versions are one slice have every field at the same version.
type fieldVersions []uint64

// of returns the version of the field at slot.
func (v fieldVersions) of(slot int) uint64 {
	if slot < len(v) {
		return v[slot]
	}
	return 0
}

// with returns v with the field at slot at version, in a new slice.
func (v fieldVersions) with(slot int, version uint64) fieldVersions {
	next := make(fieldVersions, max(len(v), slot+1))
	copy(next, v)
	next[slot] = version
	return next
}

// same returns whether v and o are one set of versions: one slice, or both empty. Versions only change in a new slice,
// so entries whose versions are the same hold every Derived field at the same version.
func (v fieldVersions) same(o fieldVersions) bool {
	return len(v) == len(o) && (len(v) == 0 || &v[0] == &o[0])
}

// registeredField is one field of a store's entries that some writer writes, a Derived field or a note field,
// registered with the store once, however many Derivers write it: what a commit that writes the field compares and
// versions. A Derived field and a note field share the store's slots, one slot space per store, so a field's version
// is at its slot in Entry.versions whichever struct it's in.
type registeredField[D, N any] struct {
	slot int
	name string
	// changed returns whether a Derived field differs in b from a, by the equal FieldAt gave its slot: a false unequal
	// costs only a version. It's nil for a note field.
	changed func(a, b *D) bool
	// notesChanged is changed of a note field, which is in Entry.Notes, nil for a Derived field.
	notesChanged func(a, b *N) bool
	// notes is whether the field is a note field, in Entry.Notes, which a Notetaker alone writes and the entry's fields
	// without permits keep. permits is whether an Issuer issues permits on the field, which the entry's fields without
	// permits (Entry.unheld) leave out, set once, as the store is built, under its lock.
	notes, permits bool
}

// newRegisteredField returns the registeredField of f, which compares it with the equal FieldAt gave it.
func newRegisteredField[K comparable, O, D, N, F any](f Field[K, O, D, N, F]) *registeredField[D, N] {
	slotsMu.Lock()
	defer slotsMu.Unlock()
	r := &registeredField[D, N]{slot: f.slot, name: f.describe(), notes: f.note}
	if f.note {
		r.notesChanged = typeSlotsLocked[N]().changed[f.slot].(func(a, b *N) bool)
	} else {
		r.changed = typeSlotsLocked[D]().changed[f.slot].(func(a, b *D) bool)
	}
	return r
}

// fieldLocked returns the store's registered field of f's slot, registering f if none is: every Deriver of one
// field versions it as one. It panics if a Derived field and a note field take one slot, which would share a version.
func (c *core[K, O, D, N]) fieldLocked(f *registeredField[D, N]) *registeredField[D, N] {
	for _, g := range c.fields {
		if g.slot == f.slot {
			if g.notes != f.notes {
				panic(fmt.Sprintf("%s and %s take slot %d of a store of %s and %s: a Derived field and a note field share "+
					"a store's slots, so give them distinct ones", g.name, f.name, f.slot, reflect.TypeFor[D](), reflect.TypeFor[N]()))
			}
			return g
		}
	}
	c.fields = append(c.fields, f)
	return f
}

// versionLocked returns next's versions with f at a new version if the write changed it from cur's: the store's
// versions only grow, so a field's version never repeats, even across the entry's going and coming back.
func (c *core[K, O, D, N]) versionLocked(f *registeredField[D, N], cur, next *Entry[O, D, N]) fieldVersions {
	if f.notes {
		if !f.notesChanged(&cur.Notes, &next.Notes) {
			return next.versions
		}
	} else if !f.changed(&cur.Derived, &next.Derived) {
		return next.versions
	}
	c.version++
	return next.versions.with(f.slot, c.version)
}

// Field is a handle on one top-level field of a store of K, O, D and N: of its Derived type D, or of its Notes type N
// for a note field: its slot, its name and its address in a D or an N. K and O name the store, so that a DeriverOf
// infers its target from the handle it writes. It's the base the three kinds of field handle embed, DerivedField,
// PermitField and NoteField, which a reader of any of them names, as its VersionOf does. Make one with FieldAt, as a
// generated handle does, as a package-level value.
type Field[K comparable, O, D, N, F any] struct {
	slot int
	name string
	// note is whether the field is in Entry.Notes rather than Entry.Derived.
	note bool
	// set is whether a constructor made the field, which the zero Field, naming no field, isn't.
	set bool
	// offset is the field's offset in a D, or an N for a note field: a read through it (at) takes the fields' address
	// without calling the field func, which escape analysis can't see through, so that reading a field of an entry, as
	// a commit does on every change, copies no entry to the heap.
	offset uintptr
}

// at returns the field in d, or in n for a note field.
func (f Field[K, O, D, N, F]) at(d *D, n *N) *F {
	if f.note {
		return (*F)(unsafe.Add(unsafe.Pointer(n), f.offset))
	}
	return (*F)(unsafe.Add(unsafe.Pointer(d), f.offset))
}

// VersionOf returns the version of the field in e: it moves on every commit that writes the field to a value the
// equal its FieldAt was given says differs from the one before, whoever wrote it: a Deriver's contribution, a permit
// Issue issued or one that ended, or a note Jot wrote or one that ended. A commit whose contribution is Equal to the
// one before writes nothing, so it moves nothing. A field no commit has changed is at version 0, and a field's
// version never repeats within its store, nor moves with writes of the entry's object or its other fields. It doesn't
// allocate. A handle reaches it through the Field it embeds: Fields.X.VersionOf(e).
func (f Field[K, O, D, N, F]) VersionOf(e Entry[O, D, N]) uint64 {
	return e.versions.of(f.slot)
}

// slotAt registers the field ptr picks out of a T, named name, at slot, among T's fields with a slot, compared with
// equal, and returns its offset in a T. It panics if the field has another slot, slot another field, or the field
// isn't a top-level field of T.
func slotAt[T, F any](slot int, name string, ptr func(*T) *F, equal func(a, b F) bool) uintptr {
	slotsMu.Lock()
	defer slotsMu.Unlock()
	t := typeSlotsLocked[T]()
	at := topLevelLocked(t, ptr)
	if i := slices.Index(t.fields, at); i >= 0 && i != slot {
		panic(fmt.Sprintf("field %s of %s is at slot %d, not %d", name, reflect.TypeFor[T](), i, slot))
	}
	if slot >= len(t.fields) {
		t.fields = append(t.fields, make([]any, slot+1-len(t.fields))...)
	}
	if t.fields[slot] != nil && t.fields[slot] != at {
		panic(fmt.Sprintf("slot %d of %s is another field than %s", slot, reflect.TypeFor[T](), name))
	}
	t.fields[slot] = at
	if slot >= len(t.changed) {
		t.changed = append(t.changed, make([]any, slot+1-len(t.changed))...)
	}
	probe := t.probe.(*T)
	offset := uintptr(unsafe.Pointer(ptr(probe))) - uintptr(unsafe.Pointer(probe))
	t.changed[slot] = func(a, b *T) bool {
		return !equal(*(*F)(unsafe.Add(unsafe.Pointer(a), offset)), *(*F)(unsafe.Add(unsafe.Pointer(b), offset)))
	}
	return offset
}

// FieldAt returns the Field of the Derived field ptr picks out of a D, named name, at slot, which a commit compares
// with equal to tell whether a write changed it, and so moves its version: equal is pure and cheap, and a false unequal
// costs only a version. K, O and N are the store's, which the caller names. It panics if the field has another slot,
// slot another field, or the field isn't a top-level field of D.
func FieldAt[K comparable, O, N, D, F any](slot int, name string, ptr func(*D) *F, equal func(a, b F) bool) Field[K, O, D, N, F] {
	return Field[K, O, D, N, F]{slot: slot, name: name, set: true, offset: slotAt(slot, name, ptr, equal)}
}

// noteFieldAt is FieldAt of a note field, ptr picking it out of an N, the store's Notes. Its slot is in the store's one
// slot space, which its Derived fields share.
func noteFieldAt[K comparable, O, D, N, F any](slot int, name string, ptr func(*N) *F, equal func(a, b F) bool) Field[K, O, D, N, F] {
	return Field[K, O, D, N, F]{slot: slot, name: name, note: true, set: true, offset: slotAt(slot, name, ptr, equal)}
}

// FieldHandle is a field's handle, a DerivedField, a PermitField or a NoteField, the generated one in its Fields, or
// the Field they embed: what DeriverOf and SelfDeriverOf name the field they write by, a Derived field: they panic on a
// NoteField, which its Notetaker alone writes.
type FieldHandle[K comparable, O, D, N, F any] interface {
	field() Field[K, O, D, N, F]
}

func (f Field[K, O, D, N, F]) field() Field[K, O, D, N, F] { return f }

// handleOf returns h's Field, and panics if it's the zero Field, which names no field, or a note field.
func handleOf[K comparable, O, D, N, F any](h FieldHandle[K, O, D, N, F]) Field[K, O, D, N, F] {
	f := h.field()
	if !f.set {
		panic(fmt.Sprintf("a Deriver of the zero Field of %s: name the field by its handle in the generated Fields", reflect.TypeFor[D]()))
	}
	if f.note {
		panic(fmt.Sprintf("a Deriver of %s, a note field: a note field is written by its one Notetaker alone, and a "+
			"value a Deriver computes is a Derived field", f.describe()))
	}
	return f
}

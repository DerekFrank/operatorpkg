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
	"iter"
	"slices"

	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// Equaler is a value that compares itself with another of its type, as a Subset's value does.
type Equaler[T any] interface {
	Equal(T) bool
}

// Subset is the part of each entry a reader depends on, in one store: fn(key, entry) picks it out of the entry, a T,
// and T's Equal reports whether two are the same to the reader. A change of an entry that leaves its subset equal is no
// change to what reads the subset: a Source of it enqueues nothing, and a DerivedField of it recomputes nothing. A
// false equal loses a change; a false unequal costs a recompute. fn and Equal are pure and cheap, never block, and only
// read the entry, which is the store's own. A Subset is tied to its store by type, so a DerivedField and a Source take
// only a Subset of the store they read. Make one with SubsetOf, ObjectSubset, or the In of a SubsetSpec.
type Subset[K comparable, O, D any, T Equaler[T]] struct {
	store Reader[K, O, D]
	fn    func(K, Entry[O, D]) T
	// reads are the slots of the only Derived fields fn reads, from a SubsetSpec, nil for a subset that may read any:
	// a change that keeps the entry's object and each of their versions leaves the subset equal without computing it.
	reads []int
	// entry is whether the subset is the whole entry, EntrySubset's, which a DerivedField recomputes on every change
	// rather than compare: an entry's subset moves on nearly every change, so comparing it costs more than it saves.
	entry bool
}

// SubsetOf returns the Subset fn picks out of store's entries.
func SubsetOf[K comparable, O, D any, T Equaler[T]](store Reader[K, O, D], fn func(K, Entry[O, D]) T) *Subset[K, O, D, T] {
	return &Subset[K, O, D, T]{store: store, fn: fn}
}

// Object is the subset of an entry that is its object, compared by identity, which ObjectSubset picks out: a pointer to
// an API object is a new one on each version the store applies, so a change of the entry's Derived, or a touch
// a sweep makes, leaves it equal.
type Object[O comparable] struct{ Object O }

// Equal reports whether o and other are the same object.
func (o Object[O]) Equal(other Object[O]) bool { return o.Object == other.Object }

// ObjectSubset returns the Subset of store's entries that is their object, for a reader of the object alone, such as a
// DerivedField whose key and contribution read only the object.
func ObjectSubset[K comparable, O comparable, D any](store Reader[K, O, D]) *Subset[K, O, D, Object[O]] {
	return SubsetOf(store, func(_ K, e Entry[O, D]) Object[O] { return Object[O]{Object: e.Object} })
}

// Semantic is a subset value compared as equality.Semantic.DeepEqual compares, for a Subset, such as a controller's
// Source, of a value without an Equal of its own.
type Semantic struct{ V any }

// Equal compares the values semantically.
func (s Semantic) Equal(o Semantic) bool { return equality.Semantic.DeepEqual(s.V, o.V) }

// SemanticSubsetOf returns the Subset of what fn returns of store's entries, compared semantically.
func SemanticSubsetOf[K comparable, O, D any](store Reader[K, O, D], fn func(K, Entry[O, D]) any) *Subset[K, O, D, Semantic] {
	return SubsetOf(store, func(k K, e Entry[O, D]) Semantic { return Semantic{V: fn(k, e)} })
}

// subset is a Subset of a store's entries, whatever its value: what Source narrows a store to.
type subset[K comparable, O, D any] interface {
	reader() Reader[K, O, D]
	// same returns whether a change of an entry that exists before and after it leaves the subset equal.
	same(c Change[K, O, D]) bool
}

func (t *Subset[K, O, D, T]) reader() Reader[K, O, D] { return t.store }

func (t *Subset[K, O, D, T]) same(c Change[K, O, D]) bool {
	if t.reads != nil && c.Existed && c.Exists && c.Old.objectVersion == c.New.objectVersion &&
		!slices.ContainsFunc(t.reads, func(slot int) bool { return c.Old.versions.of(slot) != c.New.versions.of(slot) }) {
		return true
	}
	return t.fn(c.Key, c.Old).Equal(t.fn(c.Key, c.New))
}

// SubsetSpec is the part of each entry of a store of K, O and D a reader depends on, as a package-level value, such as
// a generated one of a +state:subset struct: Of picks it out of an entry, and ReadsDerived are the slots (Field.Slot)
// of the Derived fields Of reads, every one of them, or nil for an Of that may read any. In returns its Subset of a
// store.
type SubsetSpec[K comparable, O, D any, T Equaler[T]] struct {
	Of           func(K, Entry[O, D]) T
	ReadsDerived []int
}

// In returns the Subset s picks out of store's entries: SubsetOf(store, s.Of), which a change keeping an entry's object
// and the version of each field of ReadsDerived leaves equal without computing it.
func (s SubsetSpec[K, O, D, T]) In(store Reader[K, O, D]) *Subset[K, O, D, T] {
	reads := s.ReadsDerived
	if reads == nil {
		return SubsetOf(store, s.Of)
	}
	return &Subset[K, O, D, T]{store: store, fn: s.Of, reads: slices.Clip(reads)}
}

// load returns the store's slot for k, the subset of its entry, and whether the entry exists. The slot is what the
// store holds under k, nil for none, so that a commit can check it's still current.
func (t *Subset[K, O, D, T]) load(k K) (any, T, bool) {
	v, _ := t.store.s.slots.Load(k)
	sl, _ := v.(*slot[O, D])
	if sl == nil || !sl.exists {
		var zero T
		return v, zero, false
	}
	return v, t.fn(k, sl.entry), true
}

// value returns the subset of k's entry as the store holds it, and whether it exists.
func (t *Subset[K, O, D, T]) value(k K) (T, bool) {
	_, v, ok := t.load(k)
	return v, ok
}

// uidOf returns the UID of the source object a slot load returned holds, the empty UID for a source that isn't an API
// object, and whether the source exists.
func (t *Subset[K, O, D, T]) uidOf(v any) (types.UID, bool) {
	sl, ok := v.(*slot[O, D])
	if !ok || !sl.exists {
		return "", false
	}
	if o, ok := any(sl.entry.Object).(metav1.Object); ok {
		return o.GetUID(), true
	}
	return "", true
}

func (t *Subset[K, O, D, T]) current(k K) any {
	v, _ := t.store.s.slots.Load(k)
	return v
}

func (t *Subset[K, O, D, T]) keys() iter.Seq[K] {
	return func(yield func(K) bool) {
		for k := range t.store.list() {
			if !yield(k) {
				return
			}
		}
	}
}

func (t *Subset[K, O, D, T]) synced() bool { return t.store.Synced() }

func (t *Subset[K, O, D, T]) core() any { return t.store.s }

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

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// Equaler is a value that compares itself with another of its type, as a Subset's value does.
type Equaler[T any] interface {
	Equal(T) bool
}

// Subset is the part of each entry a reader depends on, in one store: fn(key, entry) picks it out of the entry, a T,
// and T's Equal reports whether two are the same to the reader. A change of an entry that leaves its subset equal is no
// change to what reads the subset: a Source of it enqueues nothing, and a Deriver of it recomputes nothing. A
// false equal loses a change; a false unequal costs a recompute. fn and Equal are pure and cheap, never block, and only
// read the entry, which is the store's own. A Subset is tied to its store by type, so a Deriver and a Source take
// only a Subset of the store they read. Make one with SubsetOf or ObjectSubset.
type Subset[K comparable, O, D, N any, T Equaler[T]] struct {
	store Reader[K, O, D, N]
	fn    func(K, Entry[O, D, N]) T
	// entry is whether the subset is the whole entry, a Reader's, which a Deriver recomputes on every change
	// rather than compare: an entry's subset moves on nearly every change, so comparing it costs more than it saves.
	entry bool
}

// SubsetOf returns the Subset fn picks out of store's entries.
func SubsetOf[K comparable, O, D, N any, T Equaler[T]](store Reader[K, O, D, N], fn func(K, Entry[O, D, N]) T) *Subset[K, O, D, N, T] {
	return &Subset[K, O, D, N, T]{store: store, fn: fn}
}

// Object is the subset of an entry that is its object, compared by identity, which ObjectSubset picks out: a pointer to
// an API object is a new one on each version the store applies, so a change of the entry's Derived, or a touch
// a sweep makes, leaves it equal.
type Object[O comparable] struct{ Object O }

// Equal reports whether o and other are the same object.
func (o Object[O]) Equal(other Object[O]) bool { return o.Object == other.Object }

// ObjectSubset returns the Subset of store's entries that is their object, for a reader of the object alone, such as a
// Deriver whose key and contribution read only the object.
func ObjectSubset[K comparable, O comparable, D, N any](store Reader[K, O, D, N]) *Subset[K, O, D, N, Object[O]] {
	return SubsetOf(store, func(_ K, e Entry[O, D, N]) Object[O] { return Object[O]{Object: e.Object} })
}

// subset is a Subset of a store's entries, whatever its value: what Source narrows a store to.
type subset[K comparable, O, D, N any] interface {
	reader() Reader[K, O, D, N]
	// same returns whether a change of an entry that exists before and after it leaves the subset equal.
	same(c entryChange[K, O, D, N]) bool
	// sameWithoutPermits returns whether such a change leaves the subset of the entry's fields without holds equal.
	sameWithoutPermits(c entryChange[K, O, D, N]) bool
}

func (t *Subset[K, O, D, N, T]) reader() Reader[K, O, D, N] { return t.store }

func (t *Subset[K, O, D, N, T]) same(c entryChange[K, O, D, N]) bool {
	return t.fn(c.Key, c.Old).Equal(t.fn(c.Key, c.New))
}

// sameWithoutPermits compares the subsets only when the fields without holds may differ: an entry keeps them apart from
// its Derived fields only while something's held, so a change of an entry that holds nothing costs a comparison of
// two pointers.
func (t *Subset[K, O, D, N, T]) sameWithoutPermits(c entryChange[K, O, D, N]) bool {
	if c.Old.unheld == c.New.unheld {
		return true
	}
	return t.fn(c.Key, c.Old.withoutPermits()).Equal(t.fn(c.Key, c.New.withoutPermits()))
}

// load returns the store's slot for k, the subset of its entry, and whether the entry exists. The slot is what the
// store holds under k, nil for none, so that a commit can check it's still current.
func (t *Subset[K, O, D, N, T]) load(k K) (any, T, bool) {
	sl, ok := t.store.s.slots.Load(k)
	if !ok {
		var zero T
		return nil, zero, false
	}
	if !sl.exists {
		var zero T
		return sl, zero, false
	}
	return sl, t.fn(k, sl.entry), true
}

// uidOf returns the UID of the source object a slot load returned holds, the empty UID for a source that isn't an API
// object, and whether the source exists.
func (t *Subset[K, O, D, N, T]) uidOf(v any) (types.UID, bool) {
	sl, ok := v.(*slot[O, D, N])
	if !ok || !sl.exists {
		return "", false
	}
	if o, ok := any(sl.entry.Object).(metav1.Object); ok {
		return o.GetUID(), true
	}
	return "", true
}

// watch calls fn with the key of each change of the store's entries that may move the subset: any but a touch, or a
// change of an entry that exists before and after it with its subset equal.
func (t *Subset[K, O, D, N, T]) watch(fn func(K)) func() {
	return t.store.subscribe(func(c entryChange[K, O, D, N]) {
		if c.touched || c.Existed && c.Exists && t.same(c) {
			return
		}
		fn(c.Key)
	})
}

func (t *Subset[K, O, D, N, T]) current(k K) any {
	if sl, ok := t.store.s.slots.Load(k); ok {
		return sl
	}
	return nil
}

func (t *Subset[K, O, D, N, T]) keys() iter.Seq[K] {
	return func(yield func(K) bool) {
		for k := range t.store.list() {
			if !yield(k) {
				return
			}
		}
	}
}

func (t *Subset[K, O, D, N, T]) synced() bool { return t.store.Synced() }

func (t *Subset[K, O, D, N, T]) core() any { return t.store.s }

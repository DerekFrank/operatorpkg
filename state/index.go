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
	"iter"
	"reflect"
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Index relates each value of type V that an entry of a store returns to the keys of the entries that return it, such
// as the pods that mount each PVC. It's a description, which holds no entries: make one with IndexOn, IndexOnSubset or
// OrderedIndexOn, as a package-level value, build it into any number of stores with WithIndex, and read it with the
// store, as in ByNode.List(store, v).
type Index[K comparable, O, D any, V comparable] struct {
	// newValues returns the values of an index built into one store, and what it forgets of a key that stops existing.
	newValues func() (values func(K, Entry[O, D]) ([]V, bool), forget func(K))
	// cmp orders each value's keys, for an index from OrderedIndexOn, and is nil for one whose keys are unordered.
	cmp func(a, b K) int
}

// indexState is an Index built into one store.
type indexState[K comparable, O, D any, V comparable] struct {
	index *Index[K, O, D, V]
	s     *core[K, O, D]
	// values returns an entry's values, and false, with no values, for one whose values can't have moved since they were
	// last computed: an index from IndexOnSubset's, whose subset is equal to the one they were computed from.
	values func(K, Entry[O, D]) ([]V, bool)
	// forget drops what values keeps of key, once its entry stops existing, and is nil for an index that keeps nothing.
	forget func(K)
	// of are each indexed key's values, unique, under the store's lock.
	of map[K][]V
	// keys are each value's keys, an *indexKeys replaced, never changed, on each change, so that List reads without a
	// lock.
	keys cmap[V, indexKeys[K]]
	// seq orders the keys a value's persistent Map holds by when they were added, under the store's lock.
	seq uint64
	// cmp orders each value's keys, for an index from OrderedIndexOn, and is nil for one whose keys are unordered.
	cmp func(a, b K) int
}

// indexer is an index built into a store, whatever its value type, which the store keeps under its lock.
type indexer[K comparable, O, D any] interface {
	// descriptor is the Index or LabelIndex the index is of, the Index of its Terms.
	descriptor() any
	// updateLocked moves key to next's values, and appends to touched, unless it's nil, the Term of each value key moved
	// into or out of.
	updateLocked(key K, next *slot[O, D], touched *[]Term)
}

// IndexOn is an index of a store's entries by the values values returns of each, such as the pods by each Node they're
// bound to, so that List returns the entries that return a value. It's unbound: WithIndex builds it into one store,
// from its first entry, so it never indexes entries a store held before it; a second WithIndex of it panics, and List
// of it before panics. The store keeps it under its lock on every change of an entry: an entry that exists is indexed
// under each of its values, and one that stops existing leaves every value. values runs under the store's lock, so
// it's pure, cheap and never blocks; it may return a value more than once.
func IndexOn[K comparable, O, D any, V comparable](values func(K, Entry[O, D]) []V) *Index[K, O, D, V] {
	return &Index[K, O, D, V]{newValues: func() (func(K, Entry[O, D]) ([]V, bool), func(K)) { return entryValues(values), nil }}
}

// IndexOnSubset is IndexOn of the subset fn picks out of each entry: values sees only the subset, and runs only when an
// entry's subset isn't Equal to the one its values were last computed from, so that a write that leaves the subset,
// such as a DerivedField's write of the entry's Derived or a status patch, computes and allocates nothing for the
// index, as a DerivedField recomputes nothing. The index keeps each entry's subset, under the store's lock, until the
// entry stops existing.
func IndexOnSubset[K comparable, O, D any, T Equaler[T], V comparable](fn func(K, Entry[O, D]) T, values func(K, T) []V) *Index[K, O, D, V] {
	return &Index[K, O, D, V]{newValues: func() (func(K, Entry[O, D]) ([]V, bool), func(K)) {
		subsets := map[K]T{} // under the store's lock
		return func(k K, e Entry[O, D]) ([]V, bool) {
			t := fn(k, e)
			if prev, ok := subsets[k]; ok && prev.Equal(t) {
				return nil, false
			}
			subsets[k] = t
			return values(k, t), true
		}, func(k K) { delete(subsets, k) }
	}}
}

// OrderedIndexOn is IndexOn whose List returns each value's entries ordered by their keys, by cmp, such as a
// Node's pods by name: each write that moves a key into a value inserts it in order, which costs what
// IndexOn's append does, so a reader that wants the order doesn't sort on every read.
func OrderedIndexOn[K comparable, O, D any, V comparable](values func(K, Entry[O, D]) []V, cmp func(a, b K) int) *Index[K, O, D, V] {
	return &Index[K, O, D, V]{newValues: func() (func(K, Entry[O, D]) ([]V, bool), func(K)) { return entryValues(values), nil }, cmp: cmp}
}

// entryValues is the values of an index of whole entries, which runs on every change of one.
func entryValues[K comparable, O, D any, V comparable](values func(K, Entry[O, D]) []V) func(K, Entry[O, D]) ([]V, bool) {
	return func(k K, e Entry[O, D]) ([]V, bool) { return values(k, e), true }
}

// bindLocked builds the index into c, a store being built, which holds no entry yet.
func (x *Index[K, O, D, V]) bindLocked(c *core[K, O, D]) {
	if _, ok := c.indexStates[x]; ok {
		panic(fmt.Sprintf("WithIndex of one Index of %s twice into a store", reflect.TypeFor[O]()))
	}
	values, forget := x.newValues()
	st := &indexState[K, O, D, V]{index: x, s: c, values: values, forget: forget, of: map[K][]V{}, cmp: x.cmp}
	c.indexStates[x] = st
	c.indexes = append(slices.Clip(c.indexes), st)
}

// in returns the index's state in c, and panics if WithIndex didn't build it into c. A store's indexes are built
// before it's shared, so this reads without the lock.
func (x *Index[K, O, D, V]) in(c *core[K, O, D]) *indexState[K, O, D, V] {
	st, ok := c.indexStates[x].(*indexState[K, O, D, V])
	if !ok {
		panic(fmt.Sprintf("an Index of %s read of a store WithIndex didn't build it into", reflect.TypeFor[O]()))
	}
	return st
}

func (x *indexState[K, O, D, V]) descriptor() any { return x.index }

// List returns the entries of store that exist and that return v, such as the pods bound to a Node: matching a field is
// the index's List, where the client's would take client.MatchingFields. An index from OrderedIndexOn lists them
// ordered by key, by its cmp; any other lists them in the order their keys came to return v, the earliest first, a key
// that stops returning v and returns it again coming last, however many keys v has.
//
// List reads v's keys once, without a lock, when it's called: they're a version of the index that no later write
// changes, so ranging the sequence, now, later or again, yields from the same keys, whatever was written since. It Gets
// each key's entry as it yields, so it skips a key whose entry has since gone, and each entry is from one moment, as
// Reader.List's are; an entry that changed since the keys were read may no longer return v, so a reader re-checks it.
//
// It takes the options Reader.List does, and copies each entry as Reader.List does. It panics if WithIndex didn't
// build the index into store, on client.MatchingFields or any other option Reader.List doesn't take, and on a label
// selector of a store whose O isn't a metav1.Object.
func (x *Index[K, O, D, V]) List(store Reader[K, O, D], v V, opts ...client.ListOption) iter.Seq2[K, Entry[O, D]] {
	o := listOptionsOf[O](opts)
	r := Reader[K, O, D]{store.s}
	ks, _ := x.in(store.s).keys.Load(v)
	return func(yield func(K, Entry[O, D]) bool) {
		for k := range ks.list() {
			e, ok := r.get(k)
			if !ok || !o.matches(e.Object) {
				continue
			}
			if o.withoutHolds {
				var exists bool
				if e, exists = r.unheld(k); !exists {
					continue
				}
			}
			if !o.unsafeDisableDeepCopy {
				e.Object = deepCopy(e.Object)
			}
			if !yield(k, e) {
				return
			}
		}
	}
}

// listOptions are the options a store's List takes.
type listOptions struct {
	// selector filters by the object's labels, nil for every object.
	selector labels.Selector
	// unsafeDisableDeepCopy is client.UnsafeDisableDeepCopy: the read returns the store's own objects.
	unsafeDisableDeepCopy bool
	// withoutHolds is WithoutHolds: the read leaves out what's held.
	withoutHolds bool
}

// listOptionsOf parses the options a Reader's List and an Index's List take: client.UnsafeDisableDeepCopy, WithoutHolds,
// and a label
// selector, client.MatchingLabels or client.MatchingLabelsSelector, which needs O to be a metav1.Object. Any other
// option panics, naming it, such as client.MatchingFields, which an Index's List serves, and client.InNamespace.
func listOptionsOf[O any](opts []client.ListOption) listOptions {
	var parsed client.ListOptions
	var unheld bool
	for _, opt := range opts {
		switch opt.(type) {
		case withoutHolds:
			unheld = true
		case client.MatchingLabels, client.MatchingLabelsSelector, client.UnsafeDisableDeepCopyOption:
			opt.ApplyToList(&parsed)
		case client.MatchingFields, client.MatchingFieldsSelector:
			panic(fmt.Sprintf("a store's List doesn't take a %T: match a field with an Index's List", opt))
		default:
			panic(fmt.Sprintf("a store's List doesn't take a %T", opt))
		}
	}
	o := listOptions{selector: parsed.LabelSelector, unsafeDisableDeepCopy: parsed.UnsafeDisableDeepCopy != nil && *parsed.UnsafeDisableDeepCopy,
		withoutHolds: unheld}
	if o.selector != nil && !reflect.TypeFor[O]().Implements(reflect.TypeFor[metav1.Object]()) {
		panic(fmt.Sprintf("a label selector on a store of %s, which isn't a metav1.Object", reflect.TypeFor[O]()))
	}
	return o
}

// getOptionsOf parses the options a Reader's Get takes, client.UnsafeDisableDeepCopy and WithoutHolds, and returns
// whether each is set. Any other option panics, naming it. It reads the option's value rather than applying it to a client.GetOptions, which
// allocates, since a hot read such as a scrape's per-pod Node lookup takes it.
func getOptionsOf(opts []client.GetOption) (unsafeDisableDeepCopy, unheld bool) {
	for _, opt := range opts {
		switch o := opt.(type) {
		case client.UnsafeDisableDeepCopyOption:
			unsafeDisableDeepCopy = bool(o)
		case withoutHolds:
			unheld = true
		default:
			panic(fmt.Sprintf("a store's Get doesn't take a %T", opt))
		}
	}
	return unsafeDisableDeepCopy, unheld
}

// matches returns whether obj is one the options select.
func (o listOptions) matches(obj any) bool {
	return o.selector == nil || o.selector.Matches(labels.Set(obj.(metav1.Object).GetLabels()))
}

// lookup returns v's keys.
func (x *indexState[K, O, D, V]) lookup(v V) keySet[K] {
	if ks, ok := x.keys.Load(v); ok {
		return ks.set
	}
	return keySet[K]{}
}

// indexLocked moves key in each index to the values of next, the slot about to be stored under it from cur, and
// appends to c.touched the Terms the move touched, for the store's selector DerivedFields: none while it has none, and
// none of an index none of them registers on.
func (c *core[K, O, D]) indexLocked(key K, cur, next *slot[O, D]) {
	if len(c.listeners) == 0 || len(c.watched) == 0 {
		for _, x := range c.indexes {
			x.updateLocked(key, next, nil)
		}
		return
	}
	for _, x := range c.indexes {
		if c.watched[x.descriptor()] > 0 {
			x.updateLocked(key, next, &c.touched)
		} else {
			x.updateLocked(key, next, nil)
		}
	}
}

// updateLocked moves key from the values it's indexed under to next's: none if next's entry doesn't exist.
func (x *indexState[K, O, D, V]) updateLocked(key K, next *slot[O, D], touched *[]Term) {
	var values []V
	switch {
	case next.exists:
		var moved bool
		if values, moved = x.values(key, next.entry); !moved {
			return
		}
	case x.forget != nil:
		x.forget(key)
	}
	prev := x.of[key]
	// prev holds each value once, so values that equal it do too, and a write that moves none, such as a status patch
	// of an entry of many values, costs their compare alone.
	if slices.Equal(prev, values) {
		return
	}
	values = unique(values)
	if slices.Equal(prev, values) {
		return
	}
	// An entry moves few values, such as a pod's Node and namespace, so the diff fills buffers on the stack.
	var removedBuf, addedBuf [4]V
	removed, added := diffInto(prev, values, removedBuf[:0], addedBuf[:0])
	for _, v := range removed {
		x.removeLocked(v, key)
	}
	for _, v := range added {
		x.addLocked(v, key)
	}
	if touched != nil && len(removed)+len(added) != 0 {
		*touched = append(*touched, Term{Index: x.index, Value: anyValue{}})
		for _, v := range removed {
			*touched = append(*touched, Term{Index: x.index, Value: v})
		}
		for _, v := range added {
			*touched = append(*touched, Term{Index: x.index, Value: v})
		}
	}
	if len(values) == 0 {
		delete(x.of, key)
	} else {
		x.of[key] = values
	}
}

func (x *indexState[K, O, D, V]) addLocked(v V, key K) {
	x.keys.Store(v, &indexKeys[K]{set: x.lookup(v).with(key, x.cmp, &x.seq)})
}

func (x *indexState[K, O, D, V]) removeLocked(v V, key K) {
	keys, held := x.lookup(v).without(key)
	switch {
	case !held:
	case keys.len() == 0:
		x.keys.Delete(v)
	default:
		x.keys.Store(v, &indexKeys[K]{set: keys})
	}
}

// linearMax is the most values unique and diff compare pairwise: beyond it, they compare through a set, so that an
// entry with many values, such as a pod mounting many PVCs, costs O(values).
const linearMax = 16

// unique returns values without repeats, in their order, copying them only if they repeat, since they can be the
// entry's.
func unique[V comparable](values []V) []V {
	if len(values) > linearMax {
		seen := make(map[V]struct{}, len(values))
		for i, v := range values {
			if _, ok := seen[v]; !ok {
				seen[v] = struct{}{}
				continue
			}
			out := slices.Clone(values[:i])
			for _, v := range values[i+1:] {
				if _, ok := seen[v]; !ok {
					seen[v] = struct{}{}
					out = append(out, v)
				}
			}
			return out
		}
		return values
	}
	for i := 1; i < len(values); i++ {
		if slices.Contains(values[:i], values[i]) {
			out := slices.Clone(values[:i])
			for _, v := range values[i+1:] {
				if !slices.Contains(out, v) {
					out = append(out, v)
				}
			}
			return out
		}
	}
	return values
}

// diff returns the values of prev not in next, and those of next not in prev, each unique.
func diff[V comparable](prev, next []V) (removed, added []V) { return diffInto(prev, next, nil, nil) }

// diffInto is diff appending to removed and added.
func diffInto[V comparable](prev, next, removed, added []V) ([]V, []V) {
	if len(prev) <= linearMax && len(next) <= linearMax {
		for _, v := range prev {
			if !slices.Contains(next, v) {
				removed = append(removed, v)
			}
		}
		for _, v := range next {
			if !slices.Contains(prev, v) {
				added = append(added, v)
			}
		}
		return removed, added
	}
	in := make(map[V]bool, len(prev)+len(next)) // whether each value is in next
	for _, v := range next {
		in[v] = true
	}
	for _, v := range prev {
		if !in[v] {
			removed = append(removed, v)
		}
	}
	for _, v := range prev {
		in[v] = false
	}
	for _, v := range next {
		if in[v] {
			added = append(added, v)
		}
	}
	return removed, added
}

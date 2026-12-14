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
)

// Index relates each value of type V that an entry of a store returns to the keys of the entries that return it, such
// as the pods that mount each PVC. It's a description, which holds no entries: make one with IndexOn, as a
// package-level value, build it into any number of stores with WithIndex, and read it with the store, as in
// ByNode.List(store, v).
type Index[K comparable, O, D, N any, V comparable] struct {
	// values returns an entry's values.
	values func(K, Entry[O, D, N]) []V
}

// indexState is an Index built into one store.
type indexState[K comparable, O, D, N any, V comparable] struct {
	index *Index[K, O, D, N, V]
	s     *core[K, O, D, N]
	// values returns an entry's values.
	values func(K, Entry[O, D, N]) []V
	// of are each indexed key's values, unique, under the store's lock.
	of map[K][]V
	// keys are each value's keys, an *indexKeys replaced, never changed, on each change, so that List reads without a
	// lock.
	keys cmap[V, indexKeys[K]]
	// seq orders the keys a value's persistent Map holds by when they were added, under the store's lock.
	seq uint64
}

// indexer is an index built into a store, whatever its value type, which the store keeps under its lock.
type indexer[K comparable, O, D, N any] interface {
	// descriptor is the Index or LabelIndex the index is of, the Index of its terms.
	descriptor() any
	// updateLocked moves key to next's values, and appends to touched, unless it's nil, the term of each value key moved
	// into or out of.
	updateLocked(key K, next *slot[O, D, N], touched *[]term)
}

// IndexOn is an index of a store's entries by the values values returns of each, such as the pods by each Node they're
// bound to, so that List returns the entries that return a value. It's unbound: WithIndex builds it into one store,
// from its first entry, so it never indexes entries a store held before it; a second WithIndex of it panics, and List
// of it before panics. The store keeps it under its lock on every change of an entry: an entry that exists is indexed
// under each of its values, and one that stops existing leaves every value. values runs under the store's lock, so
// it's pure, cheap and never blocks; it may return a value more than once.
func IndexOn[K comparable, O, D, N any, V comparable](values func(K, Entry[O, D, N]) []V) *Index[K, O, D, N, V] {
	return &Index[K, O, D, N, V]{values: values}
}

// bindLocked builds the index into c, a store being built, which holds no entry yet.
func (x *Index[K, O, D, N, V]) bindLocked(c *core[K, O, D, N]) {
	if _, ok := c.indexStates[x]; ok {
		panic(fmt.Sprintf("WithIndex of one Index of %s twice into a store", reflect.TypeFor[O]()))
	}
	st := &indexState[K, O, D, N, V]{index: x, s: c, values: x.values, of: map[K][]V{}}
	c.indexStates[x] = st
	c.indexes = append(slices.Clip(c.indexes), st)
}

// in returns the index's state in c, and panics if WithIndex didn't build it into c. A store's indexes are built
// before it's shared, so this reads without the lock.
func (x *Index[K, O, D, N, V]) in(c *core[K, O, D, N]) *indexState[K, O, D, N, V] {
	st, ok := c.indexStates[x].(*indexState[K, O, D, N, V])
	if !ok {
		panic(fmt.Sprintf("an Index of %s read of a store WithIndex didn't build it into", reflect.TypeFor[O]()))
	}
	return st
}

func (x *indexState[K, O, D, N, V]) descriptor() any { return x.index }

// List returns the entries of store that exist and that return v, such as the pods bound to a Node: matching a field is
// the index's List, where the client's would take client.MatchingFields. It lists them in the order their keys came to
// return v, the earliest first, a key that stops returning v and returns it again coming last, however many keys v
// has; a reader that wants another order sorts them.
//
// List reads v's keys once, without a lock, when it's called: they're a version of the index that no later write
// changes, so ranging the sequence, now, later or again, yields from the same keys, whatever was written since. It Gets
// each key's entry as it yields, so it skips a key whose entry has since gone, and each entry is from one moment, as
// Reader.List's are; an entry that changed since the keys were read may no longer return v, so a reader re-checks it.
//
// Each object is the store's own, as Reader.List's are, and its fields leave out what's held WithoutPermits. It panics
// if WithIndex didn't build the index into store.
func (x *Index[K, O, D, N, V]) List(store Reader[K, O, D, N], v V, opts ...ReadOption) iter.Seq2[K, Entry[O, D, N]] {
	unheld := withoutPermitsIn(opts)
	r := Reader[K, O, D, N]{store.s}
	ks, _ := x.in(store.s).keys.Load(v)
	return func(yield func(K, Entry[O, D, N]) bool) {
		for k := range ks.list() {
			e, ok := r.get(k)
			if unheld {
				e = e.withoutPermits()
			}
			if ok && !yield(k, e) {
				return
			}
		}
	}
}

// lookup returns v's keys.
func (x *indexState[K, O, D, N, V]) lookup(v V) keySet[K] {
	if ks, ok := x.keys.Load(v); ok {
		return ks.set
	}
	return keySet[K]{}
}

// indexLocked moves key in each index to the values of next, the slot about to be stored under it from cur, and
// appends to c.touched the terms the move touched, for the store's selector Derivers: none while it has none, and
// none of an index none of them registers on.
func (c *core[K, O, D, N]) indexLocked(key K, cur, next *slot[O, D, N]) {
	// An entry at the version it was indexed at has the values it was indexed under, as values is pure.
	if cur.exists && next.exists && cur.entry.Equal(next.entry) {
		return
	}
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
func (x *indexState[K, O, D, N, V]) updateLocked(key K, next *slot[O, D, N], touched *[]term) {
	var values []V
	if next.exists {
		values = x.values(key, next.entry)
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
		*touched = append(*touched, term{Index: x.index, Value: anyValue{}})
		for _, v := range removed {
			*touched = append(*touched, term{Index: x.index, Value: v})
		}
		for _, v := range added {
			*touched = append(*touched, term{Index: x.index, Value: v})
		}
	}
	if len(values) == 0 {
		delete(x.of, key)
	} else {
		x.of[key] = values
	}
}

func (x *indexState[K, O, D, N, V]) addLocked(v V, key K) {
	x.keys.Store(v, &indexKeys[K]{set: x.lookup(v).with(key, &x.seq)})
}

func (x *indexState[K, O, D, N, V]) removeLocked(v V, key K) {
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

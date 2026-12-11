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
	"hash/maphash"
	"math/bits"
	"sync/atomic"

	"k8s.io/apimachinery/pkg/types"
)

// cmap is a hash map from K to a *V that one writer at a time changes, under the lock of the store that owns it, and
// any number of readers read without a lock, as a store's slots and an index's keys are. It's what a sync.Map would be
// to them, at less cost: a key is stored once, in its own entry, never boxed in an interface, and a write of a key it
// holds stores the value in that entry, so that it allocates nothing, where a sync.Map allocates a node, and boxes the
// key, on every Store. A read hashes the key and probes a flat table, a cache miss or two, where a sync.Map's descends
// its trie of nodes.
//
// The table is open-addressed, of entries that never move between keys: a Delete clears its entry's value and leaves
// the entry in place, as a tombstone the key's next Store reuses, and the writer rebuilds the table, without the
// tombstones, once live entries and tombstones fill three quarters of it. A rebuild copies the entries' pointers, not
// the entries, so a reader that still ranges the table before it reads the values the writer stores since.
type cmap[K comparable, V any] struct {
	table atomic.Pointer[ctable[K, V]]
	// live and dead count the table's entries with a value and its tombstones, under the writer's lock.
	live, dead int
}

type ctable[K comparable, V any] struct {
	entries []atomic.Pointer[centry[K, V]]
	mask    uint64
}

type centry[K comparable, V any] struct {
	hash uint64
	key  K
	// val is the key's value, nil once deleted.
	val atomic.Pointer[V]
}

// cmapSeed hashes every cmap's keys.
var cmapSeed = maphash.MakeSeed()

// hashOf hashes key without boxing it: a store's keys, a name or a namespaced name, hash their strings, and any other
// key hashes through maphash.Comparable.
func hashOf[K comparable](key K) uint64 {
	switch k := any(key).(type) {
	case string:
		return maphash.String(cmapSeed, k)
	case types.NamespacedName:
		return maphash.String(cmapSeed, k.Namespace) ^ bits.RotateLeft64(maphash.String(cmapSeed, k.Name), 31)*0x9e3779b97f4a7c15
	default:
		return maphash.Comparable(cmapSeed, key)
	}
}

// Load returns key's value, and whether the map holds one.
func (m *cmap[K, V]) Load(key K) (*V, bool) {
	t := m.table.Load()
	if t == nil {
		return nil, false
	}
	h := hashOf(key)
	for i := h & t.mask; ; i = (i + 1) & t.mask {
		e := t.entries[i].Load()
		if e == nil {
			return nil, false
		}
		if e.hash == h && e.key == key {
			v := e.val.Load()
			return v, v != nil
		}
	}
}

// Range calls fn with each key and its value, in no particular order, until fn returns false. A key stored while it
// ranges may or may not be called.
func (m *cmap[K, V]) Range(fn func(K, *V) bool) {
	t := m.table.Load()
	if t == nil {
		return
	}
	for i := range t.entries {
		e := t.entries[i].Load()
		if e == nil {
			continue
		}
		if v := e.val.Load(); v != nil && !fn(e.key, v) {
			return
		}
	}
}

// Store sets key's value, under the writer's lock. v isn't nil.
func (m *cmap[K, V]) Store(key K, v *V) {
	t := m.table.Load()
	h := hashOf(key)
	if t != nil {
		for i := h & t.mask; ; i = (i + 1) & t.mask {
			e := t.entries[i].Load()
			if e == nil {
				break
			}
			if e.hash == h && e.key == key {
				if e.val.Swap(v) == nil {
					m.live++
					m.dead--
				}
				return
			}
		}
	}
	if t == nil || (m.live+m.dead+1)*4 > len(t.entries)*3 {
		t = m.rebuild(t, m.live+1)
	}
	e := &centry[K, V]{hash: h, key: key}
	e.val.Store(v)
	t.insert(e)
	m.live++
}

// Delete removes key's value, under the writer's lock, leaving its entry as a tombstone.
func (m *cmap[K, V]) Delete(key K) {
	t := m.table.Load()
	if t == nil {
		return
	}
	h := hashOf(key)
	for i := h & t.mask; ; i = (i + 1) & t.mask {
		e := t.entries[i].Load()
		if e == nil {
			return
		}
		if e.hash == h && e.key == key {
			if e.val.Swap(nil) != nil {
				m.live--
				m.dead++
			}
			return
		}
	}
}

// rebuild replaces t with a table of the live entries, sized so that live of them fill at most half of it, under the
// writer's lock, and returns it.
func (m *cmap[K, V]) rebuild(t *ctable[K, V], live int) *ctable[K, V] {
	size := 8
	for size < live*2 {
		size <<= 1
	}
	next := &ctable[K, V]{entries: make([]atomic.Pointer[centry[K, V]], size), mask: uint64(size - 1)}
	if t != nil {
		for i := range t.entries {
			if e := t.entries[i].Load(); e != nil && e.val.Load() != nil {
				next.insert(e)
			}
		}
	}
	m.dead = 0
	m.table.Store(next)
	return next
}

// insert puts e in t's first free place from its hash, under the writer's lock: t has one.
func (t *ctable[K, V]) insert(e *centry[K, V]) {
	for i := e.hash & t.mask; ; i = (i + 1) & t.mask {
		if t.entries[i].Load() == nil {
			t.entries[i].Store(e)
			return
		}
	}
}

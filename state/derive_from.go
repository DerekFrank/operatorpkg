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
	"sync"
	"sync/atomic"
)

// KeysOf is a DerivedFieldOf's key, of the source subset: the one key in to that a source contributes to, the zero key
// for none, the set of keys it contributes to, each once, empty for none, or a GenericSelector of them.
type KeysOf[K1 comparable, T any, K2 comparable] interface {
	func(K1, T) K2 | func(K1, T) []K2 | func(K1, T) GenericSelector[K2]
}

// committedSlots holds the source store's slot each source's committed record was computed from, written under the
// target's lock, read without it. A store never changes a slot once stored, so a commit allocates nothing: a change
// that leaves the slot as it was is unchanged, and any other runs the subset of the committed slot's entry again to
// compare. A source keeps its holder while it has a record, so that a commit stores no new map entry. A slot of an
// equal subset takes the committed slot's place when an apply finds it, and when a change that writes the entry's
// object stores it, so that the holder never keeps an object the store replaced (advance).
type committedSlots[K1 comparable, O1, D1 any, T Equaler[T]] struct {
	m      sync.Map // K1 -> *atomic.Pointer[slot]
	source *Subset[K1, O1, D1, T]
}

// unchanged returns whether the source slot v of k, of subset t, is the one k's committed record was computed from, or
// of an equal subset. A slot of an equal subset takes the committed slot's place, so that k's committed record keeps
// the slot the store holds rather than one it replaced (advance).
func (c *committedSlots[K1, O1, D1, T]) unchanged(k K1, v any, t T, exists bool) bool {
	var h *atomic.Pointer[slot[O1, D1]]
	var last *slot[O1, D1]
	if held, ok := c.m.Load(k); ok {
		h = held.(*atomic.Pointer[slot[O1, D1]])
		last = h.Load()
	}
	switch {
	case last == nil:
		return !exists
	case !exists:
		return false
	case any(last) == v:
		return true
	}
	if !c.source.fn(k, last.entry).Equal(t) {
		return false
	}
	h.CompareAndSwap(last, v.(*slot[O1, D1]))
	return true
}

// advance moves k's committed slot to next, a slot a change that left k's subset equal stored: from prev, the slot the
// change replaced, or from any slot of next's subset. A slot holds its entry's object and Derived fields, so a
// committed slot no change moved on, such as the first slot of a subset that never moves, would keep that version of
// the entry, a superseded object and the maps of its Derived fields, for as long as its key exists. Only a change that
// writes the object advances, which looks the holder up: one of Derived fields alone, the commonest, leaves the
// committed slot on the entry's object as of its last write, and at most its Derived fields as of then, until the
// next. Without the lock, a commit storing another slot meanwhile wins, and the compare-and-swap moves nothing.
func (c *committedSlots[K1, O1, D1, T]) advance(k K1, prev, next *slot[O1, D1]) {
	if next == nil {
		return
	}
	held, ok := c.m.Load(k)
	if !ok {
		return
	}
	h := held.(*atomic.Pointer[slot[O1, D1]])
	last := h.Load()
	if last == nil || last == next {
		return
	}
	if last == prev || c.source.fn(k, last.entry).Equal(c.source.fn(k, next.entry)) {
		h.CompareAndSwap(last, next)
	}
}

// store holds k's committed record, of the source slot v, or drops k's for a source that's gone.
func (c *committedSlots[K1, O1, D1, T]) store(k K1, v any, exists bool) {
	if !exists {
		if h, ok := c.m.LoadAndDelete(k); ok {
			h.(*atomic.Pointer[slot[O1, D1]]).Store(nil)
		}
		return
	}
	h, ok := c.m.Load(k)
	if !ok {
		h, _ = c.m.LoadOrStore(k, new(atomic.Pointer[slot[O1, D1]]))
	}
	h.(*atomic.Pointer[slot[O1, D1]]).Store(v.(*slot[O1, D1]))
}

// DerivedFieldOf keeps one field of the Derived fields of a store's entries up to date from the subsets of source's
// entries, another store's, such as each pod's requests summed onto its Node's usage. Each source entry contributes
// contribution(key, subset) to field in the Derived fields under each key key(key, subset) returns in the store,
// dispatched to the contribution's Update as Contribution describes. field is the field's generated handle in its
// Fields, a Field or a HoldableField, such as Fields.Usage. A join is a DerivedField onto an entry, such as a Node
// onto the entry of each pod bound to it.
//
// key returns one key, a zero key meaning a source contributes to nothing, a set of keys, a single key being a set of
// one and the zero key the empty set, a key it returns twice counting once, or a GenericSelector, which the commit
// resolves under the target's lock. On each recompute of a source keyed by a set, a key in both its old and new sets
// takes next.Update(field, prev), one only in the old takes zero.Update(field, prev), and one only in the new takes
// next.Update(field, zero), all committed once under the target's lock.
//
// The subset is the part of the source entry key and contribution read, and nothing else of the store: ObjectSubset for
// the object alone, EntrySubset, or the source store's Reader, for the whole entry, or a SubsetOf. A subset that
// depends on another store's entries reads them from the source's own entry, where a DerivedField of that store carries
// them, as a pod's Volumes carry its PVCs' drivers; a key that depends on them is a GenericSelector, which a write of
// the target re-resolves.
//
// A change of a source entry that exists before and after it computes the subset of both its old and its new entry, and
// is skipped if the two are Equal, or if a SubsetSpec's ReadsDerived shows the subset unmoved without computing it. Any
// other change recomputes key and contribution from the entry the store holds then and commits them, and an unchanged
// contribution to the same keys moves no field and notifies no one. A sweep's touch, and a commit redone because its
// source slot changed, instead compare the subset with the one the source's committed record was computed from, without
// the target's lock, and an equal one commits nothing. A source that holds a hold Reserve granted is skipped as any is
// on a change that leaves its subset Equal, which moves no contribution, but its touch or redone commit skips the
// comparison and commits, so the hold ends on the commit whose contribution covers it, or when its object goes. A
// recompute that read a source slot before it changed is refused at commit, and the change's own recompute holds. An
// EntrySubset is never compared: each change and touch of its source recomputes it.
//
// key and contribution run under no store's lock, on the goroutine that changed the source, after it released source's
// lock, or on the one building the store, for its sweep of source's entries. So they may block, and may read or write
// any store, source included: a source write they make is a change of its own, and the recompute it overtakes is
// refused at commit and redone from the newer entry. Blocking delays that change's commit, and in the sweep delays
// WithDerived and the store's sync, until they return. The subset and its Equal run there too, and also under the
// target's lock, when a commit compares the subset with the one its committed record was computed from, so they're pure
// and cheap and never block, as Subset says. A GenericSelector's Resolve, Terms and Equal, and field, run under the
// target's lock too. What key and contribution read of a store other than through the subset isn't followed: a change
// of it recomputes nothing.
//
// The DerivedField is unbound: WithDerived builds it into one store, of K2 and O2, which Go can't infer from the
// arguments and the caller names, as in DerivedFieldOf[string, *corev1.Node](...). The store applies source's entries
// as it's built, and each change of them after source's lock is released, so it can briefly lag source; it's synced
// once source is. A HoldableField's Holds hold on the field it writes, as provisional contributions of its sources,
// which their real ones cover.
//
// It panics if an opt doesn't configure a DerivedField, or if field is the zero Field. Building it into a store panics
// if it's built into that store already.
func DerivedFieldOf[K2 comparable, O2 any, K1 comparable, O1, D1 any, T Equaler[T], D2, F any, C Contribution[F, C], KS KeysOf[K1, T, K2]](
	source sourceOf[K1, O1, D1, T], key KS, contribution func(K1, T) C, field FieldHandle[D2, F],
	opts ...DeriveOption) *DerivedField[K1, K2, O2, D2, C] {
	cfg := deriveConfigOf[O1](opts)
	f := handleOf(field)
	keyOf, selOf, set := recordKeys[K1, T, K2, C](any(key))
	src := source.sourceSubset()
	how := compared
	if src.entry {
		how = never
	}
	return &DerivedField[K1, K2, O2, D2, C]{build: func(to *Store[K2, O2, D2]) *builtField[K1, K2, O2, D2, C] {
		d := &builtField[K1, K2, O2, D2, C]{}
		derive(d, src, how, to, keyOf, selOf, set, contribution, f, cfg)
		return d
	}}
}

// DeriveFromSelf is DerivedFieldOf of the store it's built into, from the subset subset picks out of each of its
// entries, such as a Node's repair matches onto its own entry: key, contribution and field, its generated handle, are
// DerivedFieldOf's, of that subset.
// key and contribution run under no store's lock, as DerivedFieldOf's do, so they may block and may read or write any
// store, this one included; subset may run under this store's lock, as DerivedFieldOf's subset may under its target's,
// and field does, so they're pure and cheap and never block. It panics as DerivedFieldOf does.
func DeriveFromSelf[K comparable, O, D any, T Equaler[T], F any, C Contribution[F, C], KS KeysOf[K, T, K]](
	subset func(K, Entry[O, D]) T, key KS, contribution func(K, T) C, field FieldHandle[D, F],
	opts ...DeriveOption) *DerivedField[K, K, O, D, C] {
	cfg := deriveConfigOf[O](opts)
	f := handleOf(field)
	keyOf, selOf, set := recordKeys[K, T, K, C](any(key))
	return &DerivedField[K, K, O, D, C]{build: func(to *Store[K, O, D]) *builtField[K, K, O, D, C] {
		d := &builtField[K, K, O, D, C]{}
		derive(d, SubsetOf(to.Reader, subset), compared, to, keyOf, selOf, set, contribution, f, cfg)
		return d
	}}
}

// sourceOf is what a DerivedFieldOf reads: a Subset of another store's entries, or its Reader, whose subset is the
// whole entry, EntrySubset.
type sourceOf[K comparable, O, D any, T Equaler[T]] interface {
	sourceSubset() *Subset[K, O, D, T]
}

func (r Reader[K, O, D]) sourceSubset() *Subset[K, O, D, Entry[O, D]] { return EntrySubset(r) }

func (t *Subset[K, O, D, T]) sourceSubset() *Subset[K, O, D, T] { return t }

// DerivedField is how one field of the Derived fields of a store's entries is kept up to date from the subsets of
// another store's entries, or of its own: what DerivedFieldOf and DeriveFromSelf return, and WithDerived builds into a
// store. It holds no state of its own, so one DerivedField can be built into any number of stores, each following its
// source from the moment it's built, though into each only once.
type DerivedField[K1, K2 comparable, O2, D2, C any] struct {
	build func(to *Store[K2, O2, D2]) *builtField[K1, K2, O2, D2, C]
}

// in returns d's state in to, and panics if WithDerived didn't build d into to.
func (d *DerivedField[K1, K2, O2, D2, C]) in(to *Store[K2, O2, D2]) *builtField[K1, K2, O2, D2, C] {
	to.s.mu.Lock()
	e, ok := to.s.derived[d].(*builtField[K1, K2, O2, D2, C])
	to.s.mu.Unlock()
	if !ok {
		panic(fmt.Sprintf("a DerivedField of %s read of a store WithDerived didn't build it into", reflect.TypeFor[D2]()))
	}
	return e
}

// bind builds d into to, as WithDerived does.
func (d *DerivedField[K1, K2, O2, D2, C]) bind(to *Store[K2, O2, D2]) {
	c := to.s
	c.mu.Lock()
	_, built := c.derived[d]
	c.mu.Unlock()
	if built {
		panic(fmt.Sprintf("WithDerived of one DerivedField into a store of %s twice", reflect.TypeFor[D2]()))
	}
	e := d.build(to)
	c.mu.Lock()
	c.derived[d] = e
	c.mu.Unlock()
}

// derive builds d, a DerivedField's state in to, from the subsets of src's entries: keyOf or selOf, whichever isn't
// nil, returns a source's record or selector, of its subset, set is whether the record is keyed by a set, and
// contribution is the record's value. how is how it compares subsets.
func derive[K1, K2 comparable, O1, D1 any, T Equaler[T], O2, D2, F any, C Contribution[F, C]](d *builtField[K1, K2, O2, D2, C],
	src *Subset[K1, O1, D1, T], how comparing, to *Store[K2, O2, D2], keyOf func(K1, T) record[K2, C],
	selOf func(K1, T) GenericSelector[K2], set bool, contribution func(K1, T) C, field Field[D2, F], cfg deriveConfig) {
	compares := how == compared
	d.uidOf = src.uidOf
	d.update = func(fields *D2, next, prev C) {
		f := field.ptr(fields)
		*f = next.Update(*f, prev)
	}
	d.equal = func(prev, next C) bool { return next.Equal(prev) }
	d.current = src.current
	d.fromSynced = src.synced
	d.to = to.s
	d.slots = map[K1]sourceSlot[K2, C]{}
	d.covers = func(real, held C) bool { return real.Covers(held) }
	d.onExpire = cfg.expired
	d.set = set
	if g, ok := src.core().(gated); ok && to.s.inherited == nil {
		// The target joins the gate its first source joined, if it joins none WithGate.
		to.s.inherited = g.joined()
	}
	if src.core() == any(to.s) {
		// A DerivedField from a store onto itself, such as a Node's repair matches onto its entry, is synced once its
		// sweep is: the store reports its own feed's sync.
		d.fromSynced = func() bool { return true }
	}
	if selOf != nil {
		d.selected = newSelection[K1, K2]()
	}
	committed := &committedSlots[K1, O1, D1, T]{source: src}
	// unchanged returns whether k's slot v, of subset t, is what k's committed record was computed from, for a
	// DerivedField that compares.
	unchanged := func(k K1, v any, t T, exists bool) bool { return compares && committed.unchanged(k, v, t, exists) }
	// compute computes k's record from the source slot v, of subset t.
	compute := func(k K1, t T, exists bool) (record[K2, C], GenericSelector[K2], bool) {
		if !exists {
			return record[K2, C]{set: set}, nil, false
		}
		next, sel, contributes := recordOf(k, t, keyOf, selOf)
		if contributes {
			next.value = contribution(k, t)
		}
		return next, sel, contributes
	}
	// commit commits a recompute of k from the source slot v under to's lock, if v is still current, and, with compare,
	// k holds a hold or its subset isn't unchanged. Without it, a recompute of a change that moved the subset commits what
	// may be committed already, which moves no field and notifies no one.
	commit := func(k K1, v any, t T, exists bool, next record[K2, C], sel GenericSelector[K2], contributes, compare bool) int {
		d.to.lock()
		defer d.to.unlock()
		if d.current(k) != v {
			// A recompute from a source slot that changed since is refused.
			return subsetRefused
		}
		if d.removed {
			return subsetSkipped
		}
		if d.slots[k].held == nil {
			d.clearMayHold(k)
			if compare && unchanged(k, v, t, exists) {
				return subsetSkipped
			}
		}
		d.commitLocked(k, v, next, sel, contributes)
		if d.slots[k].held == nil {
			d.clearMayHold(k)
		}
		if compares {
			committed.store(k, v, exists)
		}
		return subsetCommitted
	}
	// applySubset applies k's latest entry. compare is whether to compare its subset with the committed record's first,
	// without the lock, which a change that moved the subset has no need of: the commit compares them again under it.
	applySubset := func(k K1, compare bool) {
		for ; ; compare = true {
			v, t, exists := src.load(k)
			if compare && !d.mayHoldFor(k) && unchanged(k, v, t, exists) {
				return
			}
			next, sel, contributes := compute(k, t, exists)
			switch commit(k, v, t, exists, next, sel, contributes, compare) {
			case subsetRefused:
				continue
			case subsetSkipped:
				return
			}
			// A change of k stored while the commit ran may have compared its subset with the record before this one and
			// skipped: the commit stands only while its slot is current. Without compares, no change skips.
			if !compares || src.current(k) == v {
				return
			}
		}
	}
	d.applyFrom = func(k K1) { applySubset(k, true) }
	d.to.lock()
	d.field = d.to.fieldLocked(newRegisteredField(field))
	d.to.writers[d.field.slot] = append(d.to.writers[d.field.slot], d)
	d.addToTargetLocked()
	d.to.unlock()
	// A change of an entry that existed and still does, with its subset equal before and after, is skipped from the change
	// alone: any change that moves the subset is applied, and reads the slot as it is then, without comparing it with the
	// committed record first. A hold needs no change skipped here: a store replaces an object under another UID, which
	// ends the hold, as a removal and an add, neither skipped, and their apply checks the hold. A sweep's touch changes
	// nothing, and is applied comparing the slot with the committed record, so that the sweep has applied the key by the
	// time the store reports synced even when the change that moved its subset is still being notified on another
	// goroutine.
	d.unsubscribe = src.store.subscribe(func(c Change[K1, O1, D1]) {
		switch {
		case c.touched:
			applySubset(c.Key, true)
		case how == never || !c.Existed || !c.Exists || !src.same(c):
			applySubset(c.Key, false)
		case c.Old.objectVersion != c.New.objectVersion:
			committed.advance(c.Key, c.oldSlot, c.newSlot)
		}
	})
	for k := range src.keys() {
		d.apply(k)
	}
	d.swept.Store(true)
}

// comparing is how a DerivedField compares its source's subsets.
type comparing int

const (
	// never compares: an EntrySubset, the whole entry, moves on nearly every change, so it recomputes on every change and
	// touch, and keeps no committed record to compare with, which on the cluster benchmarks costs more than it saves.
	never comparing = iota
	// compared compares a change's subsets, and the subset of the slot an apply reads with the one its committed record
	// was computed from: a DerivedField's.
	compared
)

// What a DerivedField's commit did with a recompute.
const (
	subsetRefused = iota
	subsetSkipped
	subsetCommitted
)

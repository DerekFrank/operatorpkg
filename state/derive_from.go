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
)

// KeysOf is an DeriverOf's key, of the source subset: the one key in to that a source contributes to, the zero key
// for none, the set of keys it contributes to, each once, empty for none, or a GenericSelector of them.
type KeysOf[K1 comparable, T any, K2 comparable] interface {
	func(K1, T) K2 | func(K1, T) []K2 | func(K1, T) GenericSelector[K2]
}

// DeriverOf keeps one field of the Derived fields of a store's entries up to date from the subsets of source's
// entries, another store's, such as each pod's requests summed onto its Node's usage. Each source entry contributes
// contribution(key, subset) to field in the Derived fields under each key key(key, subset) returns in the store,
// dispatched to the contribution's Update as Contribution describes. field is the field's generated handle in its
// Fields, a DerivedField or a PermitField, such as Fields.Usage. A join is a Deriver onto an entry, such as a Node
// onto the entry of each pod bound to it.
//
// key returns one key, a zero key meaning a source contributes to nothing, a set of keys, a single key being a set of
// one and the zero key the empty set, a key it returns twice counting once, or a GenericSelector, which the commit
// resolves under the target's lock. On each recompute of a source keyed by a set, a key in both its old and new sets
// takes next.Update(field, prev), one only in the old takes zero.Update(field, prev), and one only in the new takes
// next.Update(field, zero), all committed once under the target's lock.
//
// The subset is the part of the source entry key and contribution read, and nothing else of the store: ObjectSubset for
// the object alone, the source store's Reader for the whole entry, or a SubsetOf. A subset that
// depends on another store's entries reads them from the source's own entry, where a Deriver of that store carries
// them, as a pod's Volumes carry its PVCs' drivers; a key that depends on them is a GenericSelector, which a write of
// the target re-resolves.
//
// A change of a source entry that exists before and after it computes the subset of both its old and its new entry, and
// is skipped if the two are Equal. Any other change recomputes key and contribution from the entry the store holds then and commits them, and an unchanged
// contribution to the same keys moves no field and notifies no one. A sweep's touch, and a commit redone because its
// source slot changed, instead compare the subset with the one the source's committed record was computed from, under
// the target's lock, and an equal one commits nothing; a source whose record contributes nothing and has no permit keeps
// no subset to compare with, so that a pod that counts nowhere costs the target nothing, and recomputes. A source that
// has a permit or a note is skipped as any is on a change that leaves its subset Equal, which moves no
// contribution, but its touch or redone commit skips the comparison and commits, so a permit ends on the commit whose
// contribution covers it, or when its object goes. A recompute that read a source slot before it changed is refused at
// commit, and the change's own recompute holds. A Reader's whole entry is never compared: each change and touch of its
// source recomputes it.
//
// key and contribution run under no store's lock, on the goroutine that changed the source, after it released source's
// lock, or on the one building the store, for its sweep of source's entries. So they may block, and may read or write
// any store, source included: a source write they make is a change of its own, and the recompute it overtakes is
// refused at commit and redone from the newer entry. Blocking delays that change's commit, and in the sweep delays
// WithDeriver and the store's sync, until they return. The subset and its Equal run there too, and also under the
// target's lock, when a commit compares the subset with the one its committed record was computed from, so they're pure
// and cheap and never block, as Subset says. A GenericSelector's resolve, terms and Equal, and field, run under the
// target's lock too. What key and contribution read of a store other than through the subset isn't followed: a change
// of it recomputes nothing.
//
// The Deriver is unbound: WithDeriver builds it into one store, of K2 and O2, the store field's handle names. The
// store applies source's entries
// as it's built, and each change of them after source's lock is released, so it can briefly lag source; it's synced
// once source is. A PermitField's Issuer issues permits on the field it writes, as provisional contributions of its
// sources, which their real ones cover. A Deriver's value is a function of the stores' facts: rebuilding the store from
// its objects gives the same value. A value that fails this is a permit or a note.
//
// It panics if field is the zero Field, or a NoteField, which its Notetaker alone writes. Building it into a store panics
// if it's built into that store already.
func DeriverOf[K2 comparable, O2 any, K1 comparable, O1, D1, N1 any, T Equaler[T], D2, N2, F any, C Contribution[F, C], KS KeysOf[K1, T, K2]](
	source sourceOf[K1, O1, D1, N1, T], key KS, contribution func(K1, T) C, field FieldHandle[K2, O2, D2, N2, F]) *Deriver[K1, K2, O2, D2, N2, C] {
	f := handleOf(field)
	keyOf, selOf, set := recordKeys[K1, T, K2, C](any(key))
	src := source.sourceSubset()
	how := compared
	if src.entry {
		how = never
	}
	return &Deriver[K1, K2, O2, D2, N2, C]{build: func(to *Store[K2, O2, D2, N2]) *builtField[K1, K2, O2, D2, N2, C] {
		d := &builtField[K1, K2, O2, D2, N2, C]{}
		derive(d, src, how, to, keyOf, selOf, set, contribution, f)
		return d
	}}
}

// SelfDeriverOf is DeriverOf of the store it's built into, from the subset subset picks out of each of its
// entries, such as a Node's repair matches onto its own entry: key, contribution and field, its generated handle, are
// DeriverOf's, of that subset.
// key and contribution run under no store's lock, as DeriverOf's do, so they may block and may read or write any
// store, this one included; subset may run under this store's lock, as DeriverOf's subset may under its target's,
// and field does, so they're pure and cheap and never block. It panics as DeriverOf does.
func SelfDeriverOf[K comparable, O, D, N any, T Equaler[T], F any, C Contribution[F, C], KS KeysOf[K, T, K]](
	subset func(K, Entry[O, D, N]) T, key KS, contribution func(K, T) C, field FieldHandle[K, O, D, N, F]) *Deriver[K, K, O, D, N, C] {
	f := handleOf(field)
	keyOf, selOf, set := recordKeys[K, T, K, C](any(key))
	return &Deriver[K, K, O, D, N, C]{build: func(to *Store[K, O, D, N]) *builtField[K, K, O, D, N, C] {
		d := &builtField[K, K, O, D, N, C]{}
		derive(d, SubsetOf(to.Reader, subset), compared, to, keyOf, selOf, set, contribution, f)
		return d
	}}
}

// sourceOf is what an DeriverOf reads: a Subset of another store's entries, or its Reader, whose subset is the
// whole entry, entrySubset.
type sourceOf[K comparable, O, D, N any, T Equaler[T]] interface {
	sourceSubset() *Subset[K, O, D, N, T]
}

func (r Reader[K, O, D, N]) sourceSubset() *Subset[K, O, D, N, Entry[O, D, N]] { return entrySubset(r) }

func (t *Subset[K, O, D, N, T]) sourceSubset() *Subset[K, O, D, N, T] { return t }

// Deriver is how one field of the Derived fields of a store's entries is kept up to date from the subsets of
// another store's entries, or of its own: what DeriverOf and SelfDeriverOf return, and WithDeriver builds into a
// store. It holds no state of its own, so one Deriver can be built into any number of stores, each following its
// source from the moment it's built, though into each only once. A Deriver's value is a function of the stores' facts:
// rebuilding the store from its objects gives the same value. A value that fails this is a permit or a note.
type Deriver[K1, K2 comparable, O2, D2, N2, C any] struct {
	build func(to *Store[K2, O2, D2, N2]) *builtField[K1, K2, O2, D2, N2, C]
}

// in returns d's state in to, and panics if WithDeriver didn't build d into to.
func (d *Deriver[K1, K2, O2, D2, N2, C]) in(to *Store[K2, O2, D2, N2]) *builtField[K1, K2, O2, D2, N2, C] {
	to.s.mu.Lock()
	e, ok := to.s.derived[d].(*builtField[K1, K2, O2, D2, N2, C])
	to.s.mu.Unlock()
	if !ok {
		panic(fmt.Sprintf("a Deriver of %s read of a store WithDeriver didn't build it into", reflect.TypeFor[D2]()))
	}
	return e
}

// bind builds d into to, as WithDeriver does.
func (d *Deriver[K1, K2, O2, D2, N2, C]) bind(to *Store[K2, O2, D2, N2]) {
	c := to.s
	c.mu.Lock()
	_, built := c.derived[d]
	c.mu.Unlock()
	if built {
		panic(fmt.Sprintf("WithDeriver of one Deriver into a store of %s twice", reflect.TypeFor[D2]()))
	}
	e := d.build(to)
	c.mu.Lock()
	c.derived[d] = e
	c.mu.Unlock()
}

// derive builds d, a Deriver's state in to, from the subsets of src's entries: keyOf or selOf, whichever isn't
// nil, returns a source's record or selector, of its subset, set is whether the record is keyed by a set, and
// contribution is the record's value. how is how it compares subsets.
func derive[K1, K2 comparable, O1, D1, N1 any, T Equaler[T], O2, D2, N2, F any, C Contribution[F, C]](d *builtField[K1, K2, O2, D2, N2, C],
	src *Subset[K1, O1, D1, N1, T], how comparing, to *Store[K2, O2, D2, N2], keyOf func(K1, T) record[K2, C],
	selOf func(K1, T) GenericSelector[K2], set bool, contribution func(K1, T) C, field Field[K2, O2, D2, N2, F]) {
	compares := how == compared
	d.uidOf = src.uidOf
	d.update = func(fields *D2, notes *N2, next, prev C) {
		f := field.at(fields, notes)
		*f = next.Update(*f, prev)
	}
	d.equal = func(prev, next C) bool { return next.Equal(prev) }
	d.current = src.current
	d.fromSynced = src.synced
	d.to = to.s
	d.slots = map[K1]sourceSlot[K2, C]{}
	d.covers = func(real, held C) bool { return real.Covers(held) }
	d.set = set
	if g, ok := src.core().(gated); ok && to.s.inherited == nil {
		// The target joins the gate its first source joined, if it joins none WithGate.
		to.s.inherited = g.joined()
	}
	if src.core() == any(to.s) {
		// A Deriver from a store onto itself, such as a Node's repair matches onto its entry, is synced once its
		// sweep is: the store reports its own feed's sync.
		d.fromSynced = func() bool { return true }
	}
	if selOf != nil {
		d.selected = newSelection[K1, K2]()
	}
	// committed are the subsets each source's committed record was computed from, under to's lock, for a Deriver
	// that compares: only of a source the target keeps a slot for, with a real record or a hold, so that a source that
	// contributes nothing, such as a terminal pod, keeps nothing, and an apply that finds it recomputes its record, which
	// is none. A subset holds only what the Deriver reads, never the source's slot, so no version of the source
	// entry, its object or its Derived fields, outlives the store's replacing it, however the entry changes.
	committed := map[K1]T{}
	// unchangedLocked returns whether k's subset t is the one its committed record was computed from, for a Deriver
	// that compares, and holds t in its place, so that the record keeps the subset of the newest slot it was found equal
	// to.
	unchangedLocked := func(k K1, t T, exists bool) bool {
		if !compares {
			return false
		}
		last, ok := committed[k]
		switch {
		case !ok:
			return !exists
		case !exists || !last.Equal(t):
			return false
		}
		committed[k] = t
		return true
	}
	// unchanged is unchangedLocked for an apply, which holds no lock: it takes to's, and finds a source that holds a hold
	// changed, so that its apply checks the hold.
	unchanged := func(k K1, t T, exists bool) bool {
		if !compares {
			return false
		}
		d.to.mu.Lock()
		defer d.to.mu.Unlock()
		return d.slots[k].held == nil && unchangedLocked(k, t, exists)
	}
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
		if compare && d.slots[k].held == nil && unchangedLocked(k, t, exists) {
			return subsetSkipped
		}
		d.commitLocked(k, v, next, sel, contributes)
		if compares {
			_, kept := d.slots[k]
			if kept && exists {
				committed[k] = t
			} else {
				delete(committed, k)
			}
		}
		return subsetCommitted
	}
	// applySubset applies k's latest entry. compare is whether to compare its subset with the committed record's first,
	// before computing the record, which a change that moved the subset has no need of: the commit compares them again.
	applySubset := func(k K1, compare bool) {
		for ; ; compare = true {
			v, t, exists := src.load(k)
			if compare && unchanged(k, t, exists) {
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
	d.unsubscribe = src.store.subscribe(func(c entryChange[K1, O1, D1, N1]) {
		switch {
		case c.touched:
			applySubset(c.Key, true)
		case how == never || !c.Existed || !c.Exists || !src.same(c):
			applySubset(c.Key, false)
		}
	})
	for k := range src.keys() {
		d.apply(k)
	}
	d.swept.Store(true)
}

// comparing is how a Deriver compares its source's subsets.
type comparing int

const (
	// never compares: a Reader's whole entry moves on nearly every change, so it recomputes on every change and
	// touch, and keeps no committed record to compare with, which on the cluster benchmarks costs more than it saves.
	never comparing = iota
	// compared compares a change's subsets, and the subset of the slot an apply reads with the one its committed record
	// was computed from: a Deriver's.
	compared
)

// What a Deriver's commit did with a recompute.
const (
	subsetRefused = iota
	subsetSkipped
	subsetCommitted
)

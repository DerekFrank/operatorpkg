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
	"slices"
)

// term is one value of one index of a target store: Index is the index, an *Index or a *LabelIndex, and Value a value
// it indexes entries under. A GenericSelector's terms are those whose change can change what it resolves to.
type term struct {
	Index any
	Value any
}

// anyValue is the Value of the term of every value of an index: anyTerm.
type anyValue struct{}

// GenericSelector is a source's reference to the entries of a target store: the keys it names now, resolved through
// the target store's indexes. A Deriver whose key returns one contributes to each key it resolves to, and keeps
// that set current as the source changes its selector and as the target's entries change the index values it reads.
// Containing and MatchingLabels make one; there is no other kind.
type GenericSelector[K comparable] interface {
	// resolve returns the keys of the target entries the selector names now, each once or more, read through l. It's
	// pure and cheap, never blocks and does no I/O: it runs under the target store's lock, as terms and equal may.
	resolve(l lookup[K]) iter.Seq[K]
	// terms are the index terms a change of which, for some entry, can change what resolve returns: a target write that
	// moves an entry into or out of one of them re-resolves the selector.
	terms() []term
	// equal reports whether the other selector resolves as this one does, from any target state, so that a source change
	// that leaves it equal resolves nothing. A false equal loses a change; a false unequal costs a resolve.
	equal(other GenericSelector[K]) bool
}

// keyMatcher is a GenericSelector whose answer for one key reads only that key's entry and its index values, such as a
// label selector: matchesKey returns whether resolve would return key. A target write re-checks only the key it wrote,
// in place of a whole resolve, which a selector without it runs on every touch of one of its terms. The re-check moves
// the key into or out of the source's keys by a set lookup of the key, O(1) however many keys the selector resolves to,
// so a write costs one matchesKey per source the key's terms register; a source that holds a hold also moves the
// hold's keys, in time linear in them. matchesKey agrees with resolve, or the Deriver's keys drift from resolve's.
type keyMatcher[K comparable] interface {
	matchesKey(l lookup[K], key K) bool
}

// lookup is a target store as a GenericSelector reads it, under the store's lock: the keys each index term holds, and
// whether an entry exists. keys, count and holds of a term whose index isn't built into the store panic.
type lookup[K comparable] struct {
	c lookupCore[K]
}

// lookupCore is a store's core, of whatever object and fields, as a lookup reads it.
type lookupCore[K comparable] interface {
	existsLocked(key K) bool
	// stateLocked returns the state in the store of index, a term's Index, or nil for an index not built into the store.
	stateLocked(index any) any
}

// postings is an index of a store, whatever its type, as a lookup reads it under the store's lock.
type postings[K comparable] interface {
	// postingsLocked returns the keys indexed under value.
	postingsLocked(value any) iter.Seq[K]
	// countLocked returns how many keys are indexed under value.
	countLocked(value any) int
	// holdsLocked returns whether key is indexed under value.
	holdsLocked(value any, key K) bool
}

// watcher is an index that keeps only the values some selector references, such as a LabelIndex: watchLocked adds delta
// to the selectors referencing value.
type watcher interface {
	watchLocked(value any, delta int)
}

// postingsOf returns t's index, checking that it indexes l's store.
func (l lookup[K]) postingsOf(t term) postings[K] {
	p, ok := l.c.stateLocked(t.Index).(postings[K])
	if !ok {
		panic(fmt.Sprintf("a term of %T, which isn't an index of the store a selector resolves through", t.Index))
	}
	return p
}

// keys returns the keys of the entries t's index holds under t's value, in no particular order.
func (l lookup[K]) keys(t term) iter.Seq[K] { return l.postingsOf(t).postingsLocked(t.Value) }

// count returns how many keys keys returns.
func (l lookup[K]) count(t term) int { return l.postingsOf(t).countLocked(t.Value) }

// holds returns whether t's index holds key under t's value.
func (l lookup[K]) holds(t term, key K) bool { return l.postingsOf(t).holdsLocked(t.Value, key) }

func (c *core[K, O, D, N]) existsLocked(key K) bool {
	sl, _ := c.load(key)
	return sl.exists
}

func (c *core[K, O, D, N]) stateLocked(index any) any { return c.indexStates[index] }

// termOf is the term of v in idx.
func termOf[K comparable, O, D, N any, V comparable](idx *Index[K, O, D, N, V], v V) term {
	return term{Index: idx, Value: v}
}

// anyTerm is the term of every value of x: a write that moves an entry into or out of any of x's values touches it,
// for a selector whose post-filter reads values it can't name, such as a Node's taints, any of which a DaemonSet may
// not tolerate.
func (x *Index[K, O, D, N, V]) anyTerm() term { return term{Index: x, Value: anyValue{}} }

// anyTermer is an *Index, of whatever key, object, fields and value, as a labelFilter's Reads name it.
type anyTermer interface{ anyTerm() term }

func (x *indexState[K, O, D, N, V]) postingsLocked(value any) iter.Seq[K] {
	return x.lookup(value.(V)).all()
}

func (x *indexState[K, O, D, N, V]) countLocked(value any) int { return x.lookup(value.(V)).len() }

// holdsLocked reads the value's keys rather than the key's values, which can be many, such as the PVCs a pod mounts,
// where a value's keys are a keySet.
func (x *indexState[K, O, D, N, V]) holdsLocked(value any, key K) bool {
	return x.lookup(value.(V)).has(key)
}

// containing is the selector of the entries an index holds under one value.
type containing[K comparable, O, D, N any, V comparable] struct {
	idx *Index[K, O, D, N, V]
	v   V
}

// Containing is the reverse lookup: the selector of the entries of idx's store whose values in idx include v, such as
// the pods whose mounted claims include a PVC, from the PVC's side. It registers v's term, so a target entry that
// starts or stops returning v is re-checked alone. Resolving it through a store WithIndex didn't build idx into panics.
func Containing[K comparable, O, D, N any, V comparable](idx *Index[K, O, D, N, V], v V) GenericSelector[K] {
	return containing[K, O, D, N, V]{idx: idx, v: v}
}

func (c containing[K, O, D, N, V]) resolve(l lookup[K]) iter.Seq[K] {
	return l.keys(termOf(c.idx, c.v))
}

func (c containing[K, O, D, N, V]) matchesKey(l lookup[K], key K) bool {
	return l.holds(termOf(c.idx, c.v), key)
}

func (c containing[K, O, D, N, V]) terms() []term { return []term{termOf(c.idx, c.v)} }

// indexKeysLocked returns the keys idx holds under v, the keySet the index holds itself, which a record shares.
func (c containing[K, O, D, N, V]) indexKeysLocked(l lookup[K]) keySet[K] {
	st, ok := l.c.stateLocked(c.idx).(*indexState[K, O, D, N, V])
	if !ok {
		panic(fmt.Sprintf("a Containing of %T, which isn't an index of the store a selector resolves through", c.idx))
	}
	return st.lookup(c.v)
}

// indexedSelector is a selector that resolves to the keys one index holds under one value, as Containing does: its
// source's record shares the index's keySet, never changed once stored, rather than copying it, and a touch of one key
// takes the index's keySet as of the write, rather than moving the key in a copy of its own, so that a value many
// entries return, such as a Node every pending pod could schedule to, is held once, by its index.
type indexedSelector[K comparable] interface {
	indexKeysLocked(l lookup[K]) keySet[K]
}

func (c containing[K, O, D, N, V]) equal(o GenericSelector[K]) bool {
	other, ok := o.(containing[K, O, D, N, V])
	return ok && other.idx == c.idx && other.v == c.v
}

// termListener is a Deriver keyed by selectors onto a store, which a write that moves an entry's index values
// tells, under the store's lock, once the entry is stored.
type termListener[K comparable] interface {
	touchedLocked(key K, terms []term)
}

// watchTermLocked adds delta to the terms of t's index some listener registers on.
func (c *core[K, O, D, N]) watchTermLocked(t term, delta int) {
	if c.watched == nil {
		c.watched = map[any]int{}
	}
	if c.watched[t.Index] += delta; c.watched[t.Index] <= 0 {
		delete(c.watched, t.Index)
	}
}

// addListenerLocked has the store tell l of each write's touched terms.
func (c *core[K, O, D, N]) addListenerLocked(l termListener[K]) {
	c.listeners = append(slices.Clip(c.listeners), l)
}

func (c *core[K, O, D, N]) removeListenerLocked(l termListener[K]) {
	c.listeners = slices.DeleteFunc(slices.Clone(c.listeners), func(o termListener[K]) bool { return o == l })
}

// selections is a selector Deriver's state, under the target's lock: each contributing source's selector, and the
// sources registered on each term.
type selections[K1, K2 comparable] struct {
	of     map[K1]GenericSelector[K2]
	byTerm map[term]map[K1]struct{}
	// pos are each source's keys by their position in its real record's keys, which a touch of one key moves in place:
	// a record's keys are read only under the target's lock, so a selector of many entries, such as a DaemonSet's Nodes,
	// moves one key in O(1). A source of an indexedSelector has none: its record shares its index's keys.
	pos map[K1]map[K2]int
}

func newSelection[K1, K2 comparable]() *selections[K1, K2] {
	return &selections[K1, K2]{of: map[K1]GenericSelector[K2]{}, byTerm: map[term]map[K1]struct{}{}, pos: map[K1]map[K2]int{}}
}

// placeLocked records the positions of source's keys, a record's keys as a commit set them, or drops them once source
// contributes nothing, or its record shares an index's keys.
func (s *selections[K1, K2]) placeLocked(source K1, keys keySet[K2], contributes bool) {
	if _, shared := s.of[source].(indexedSelector[K2]); !contributes || shared {
		delete(s.pos, source)
		return
	}
	pos := make(map[K2]int, len(keys.few))
	for i, k := range keys.few {
		pos[k] = i
	}
	s.pos[source] = pos
}

func (d *builtField[K1, K2, O2, D2, N2, C]) lookup() lookup[K2] { return lookup[K2]{c: d.to} }

// resolveLocked returns the keys source's selector sel resolves to, registering source on sel's terms in place of its
// old selector's. A selector Equal to the one source holds keeps the keys its record holds, which touches keep current,
// and its registrations, and takes the old one's place, so that what the old one was built from, such as a superseded
// version of the source's object, isn't kept for as long as the selector stays Equal.
func (d *builtField[K1, K2, O2, D2, N2, C]) resolveLocked(source K1, sel GenericSelector[K2], s sourceSlot[K2, C]) keySet[K2] {
	if old, ok := d.selected.of[source]; ok && s.hasReal && old.equal(sel) {
		d.selected.of[source] = sel
		return s.real.keys
	}
	d.unregisterLocked(source)
	d.selected.of[source] = sel
	for _, t := range sel.terms() {
		sources, ok := d.selected.byTerm[t]
		if !ok {
			sources = map[K1]struct{}{}
			d.selected.byTerm[t] = sources
			d.to.watchTermLocked(t, 1)
			if w, ok := d.to.stateLocked(t.Index).(watcher); ok {
				w.watchLocked(t.Value, 1)
			}
		}
		sources[source] = struct{}{}
	}
	return d.resolveAllLocked(sel)
}

// resolveAllLocked returns every key sel resolves to, each once: the index's own keySet for an indexedSelector, and a
// slice for any other.
func (d *builtField[K1, K2, O2, D2, N2, C]) resolveAllLocked(sel GenericSelector[K2]) keySet[K2] {
	var zero K2
	if is, ok := sel.(indexedSelector[K2]); ok {
		if keys := is.indexKeysLocked(d.lookup()); !keys.has(zero) {
			return keys
		}
	}
	keys := slices.DeleteFunc(slices.Collect(sel.resolve(d.lookup())), func(k K2) bool { return k == zero })
	return sliceKeys(unique(keys))
}

// unregisterLocked drops source's selector and its registrations.
func (d *builtField[K1, K2, O2, D2, N2, C]) unregisterLocked(source K1) {
	old, ok := d.selected.of[source]
	if !ok {
		return
	}
	delete(d.selected.of, source)
	for _, t := range old.terms() {
		sources := d.selected.byTerm[t]
		delete(sources, source)
		if len(sources) == 0 {
			delete(d.selected.byTerm, t)
			d.to.watchTermLocked(t, -1)
			if w, ok := d.to.stateLocked(t.Index).(watcher); ok {
				w.watchLocked(t.Value, -1)
			}
		}
	}
}

// touchedLocked re-resolves each source registered on one of terms, which a write of key's entry touched, under the
// target's lock and in the same commit as the write: a keyMatcher re-checks key alone, and any other selector resolves
// anew.
func (d *builtField[K1, K2, O2, D2, N2, C]) touchedLocked(key K2, terms []term) {
	if d.removed {
		return
	}
	// Each term's sources are a set, so only a source registered on more than one of terms can be seen twice.
	var seen map[K1]struct{}
	if len(terms) > 1 {
		seen = map[K1]struct{}{}
	}
	var sources []K1
	for _, t := range terms {
		for s := range d.selected.byTerm[t] {
			if seen != nil {
				if _, ok := seen[s]; ok {
					continue
				}
				seen[s] = struct{}{}
			}
			sources = append(sources, s)
		}
	}
	for _, s := range sources {
		d.reresolveLocked(s, key)
	}
}

// reresolveLocked re-resolves source after a write of key's entry, and moves its contribution, and its hold, to the
// keys it resolves to now.
func (d *builtField[K1, K2, O2, D2, N2, C]) reresolveLocked(source K1, key K2) {
	sel, ok := d.selected.of[source]
	s := d.slots[source]
	if !ok || !s.hasReal {
		return
	}
	if m, ok := sel.(keyMatcher[K2]); ok {
		in := m.matchesKey(d.lookup(), key)
		if s.held != nil {
			d.moveHoldLocked(&s, sliceKeys(withKey(s.held.record.keys.few, key, in)))
		}
		if _, ok := sel.(indexedSelector[K2]); ok {
			d.shareKeyLocked(&s, sel, key, in)
		} else {
			d.placeKeyLocked(source, &s, key, in)
		}
		d.storeSlotLocked(source, s)
		return
	}
	real := d.resolveAllLocked(sel)
	if s.held != nil {
		d.moveHoldLocked(&s, real)
	}
	if !sameKeys(s.real.keys, real) {
		prev := s.real
		s.real.keys = real
		d.moveLocked(prev, true, s.real, true, s.realWrite())
		d.selected.placeLocked(source, real, true)
	}
	d.storeSlotLocked(source, s)
}

// placeKeyLocked moves key into or out of source's real record, as in says, in place and in O(1), and its contribution
// with it unless a hold counts in its place.
func (d *builtField[K1, K2, O2, D2, N2, C]) placeKeyLocked(source K1, s *sourceSlot[K2, C], key K2, in bool) {
	pos, ok := d.selected.pos[source]
	if !ok {
		pos = map[K2]int{}
		d.selected.pos[source] = pos
	}
	i, had := pos[key]
	if in == had {
		return
	}
	keys := s.real.keys.few
	if in {
		pos[key] = len(keys)
		s.real.keys = sliceKeys(append(keys, key))
		var zero C
		d.to.derivedLocked(d.field, key, func(f *D2) { d.update(f, s.real.value, zero) }, 1, s.realWrite())
		return
	}
	last := len(keys) - 1
	keys[i] = keys[last]
	pos[keys[i]] = i
	delete(pos, key)
	s.real.keys = sliceKeys(keys[:last])
	d.to.derivedLocked(d.field, key, func(f *D2) { d.remove(f, s.real.value) }, -1, s.realWrite())
}

// shareKeyLocked moves key into or out of source's real record, as in says, for an indexedSelector: the record takes
// the keys its index holds as of this write, which differ from those it held by key alone, as each write of the target
// touches the source, and its contribution moves at key unless a hold counts in its place. Keys that differ by more,
// which no write should leave, move the contribution through a diff of the two.
func (d *builtField[K1, K2, O2, D2, N2, C]) shareKeyLocked(s *sourceSlot[K2, C], sel GenericSelector[K2], key K2, in bool) {
	prev := s.real
	next := d.resolveAllLocked(sel)
	s.real.keys = next
	had := prev.keys.has(key)
	moved := 0
	switch {
	case in && !had:
		moved = 1
	case !in && had:
		moved = -1
	}
	w := s.realWrite()
	if next.len() != prev.keys.len()+moved || next.has(key) != in {
		d.moveLocked(prev, true, s.real, true, w)
		return
	}
	switch moved {
	case 1:
		var zero C
		d.to.derivedLocked(d.field, key, func(f *D2) { d.update(f, s.real.value, zero) }, 1, w)
	case -1:
		d.to.derivedLocked(d.field, key, func(f *D2) { d.remove(f, s.real.value) }, -1, w)
	}
}

// moveHoldLocked moves s's hold to keys, what its source's selector resolves to now, taking it out of the keys it
// leaves and putting it into those it joins: a hold applies to whatever its source's selector resolves to, not to the
// keys Issue resolved. This is the one place a hold moves, and it isn't admitted again at its new keys, as the write
// that moves it, such as a relabel, isn't.
func (d *builtField[K1, K2, O2, D2, N2, C]) moveHoldLocked(s *sourceSlot[K2, C], keys keySet[K2]) {
	prev := s.held.record
	if !prev.set || sameKeys(prev.keys, keys) {
		return
	}
	next := prev
	// A hold's keys are a slice of their own, which never aliases its real record's, which a touch moves in place.
	next.keys = sliceKeys(slices.Clone(keys.slice()))
	d.unmarkLocked(s.held)
	d.moveLocked(prev, true, next, true, writeHeld)
	s.held.record = next
	d.markLocked(s.held)
}

// withKey returns keys with key in it or not, as in says: keys itself if it already is, or a new slice.
func withKey[K comparable](keys []K, key K, in bool) []K {
	i := slices.Index(keys, key)
	switch {
	case in && i < 0:
		return append(slices.Clip(keys), key)
	case !in && i >= 0:
		return slices.Delete(slices.Clone(keys), i, i+1)
	}
	return keys
}

// sameKeys returns whether a and b hold the same keys, each once: at once for the same set.
func sameKeys[K comparable](a, b keySet[K]) bool {
	if a.len() != b.len() {
		return false
	}
	if a.len() == 0 || sameSet(a, b) {
		return true
	}
	removed, added := diffSets(a, b)
	return len(removed) == 0 && len(added) == 0
}

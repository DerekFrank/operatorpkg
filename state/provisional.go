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
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// sourceSlot is what one source contributes: its real record, from its entry in the source store, and a provisional
// one, a permit Issue issued or a note Jot wrote for it. The field counts the provisional record while there is one,
// and the real one otherwise.
type sourceSlot[K2 comparable, C any] struct {
	real    record[K2, C]
	hasReal bool
	held    *provisional[K2, C]
}

// provisional is a permit or a note of a source: a permit until its real contribution covers it, Surrender ends it,
// it expires, the source object it's for goes, or the target entries it's on go; a note until Discard, its TTL, its
// source object or its target entries end it.
type provisional[K2 comparable, C any] struct {
	record record[K2, C]
	// expiry is the provisional record's deadline in the store's expiry heap, or nil for one that never expires, as
	// once the Deriver stopped.
	expiry *deadline
	// uid is the UID of the source object the record is for, once bound: the source's at Issue, or, for a source that
	// didn't exist yet, the first that appears. The record ends once the source no longer holds an object of it. A
	// note is bound at once, to the source as it is, so that for a source that doesn't exist it's the empty UID and its
	// absence: any object that appears ends it.
	uid   types.UID
	bound bool
	// pinned is whether it's a note, bound to the source as it was at Jot, rather than a permit.
	pinned bool
	done   bool
}

// counted returns the record the slot counts, and whether it counts one.
func (s sourceSlot[K2, C]) counted() (record[K2, C], bool) {
	if s.held != nil {
		return s.held.record, true
	}
	return s.real, s.hasReal
}

// realWrite is what a move of the slot's real record writes: both the fields that count holds and those without, or,
// while a hold counts in its place, only those without.
func (s sourceSlot[K2, C]) realWrite() write {
	if s.held != nil {
		return writeUnheld
	}
	return writeBoth
}

// storeSlotLocked stores k's slot, or drops it once it has neither a real record nor a hold.
func (d *builtField[K1, K2, O2, D2, N2, C]) storeSlotLocked(k K1, s sourceSlot[K2, C]) {
	if !s.hasReal && s.held == nil {
		delete(d.slots, k)
		return
	}
	d.slots[k] = s
}

// Permit is the receipt of a permit Issue issued for a source: a provisional contribution counted until the source's
// real contribution covers it, Surrender ends it, its TTL passes, the source object it's for goes, or the target
// entries it's on go. Every permit that expires ends: once it's covered, a caller does nothing more with it.
type Permit struct {
	surrender func()
}

// Surrender ends the permit, for a write that definitely failed; an ambiguous failure leaves it to its TTL. Surrender
// of a permit that ended, of the empty Permit Issue returns for a source that is counted already, or of a nil Permit,
// does nothing.
func (p *Permit) Surrender() {
	if p != nil && p.surrender != nil {
		p.surrender()
	}
}

// Issue issues a permit for value as source's contribution to every one of keys, all or none, under the target store's
// lock, as Issuer.Issue says. keys are one key for a Deriver keyed by one, and a set for a Deriver keyed by a
// set. A source whose real contribution already covers value is counted already, and an Issue of no keys is on none,
// so either issues nothing and succeeds, with an empty Permit, ending a permit source had.
func (d *builtField[K1, K2, O2, D2, N2, C]) Issue(source K1, keys []K2, value func(real C, exists bool) C, ttl time.Duration,
	replacing []K1, admit func(key K2, e Entry[O2, D2, N2]) bool) (*Permit, K2, bool) {
	store := d.to
	expires := d.expiresAt(ttl)
	store.lock()
	defer store.unlock()
	return d.reserveLocked(source, keys, value, expires, replacing, false, admit)
}

// Jot writes value as source's note on every one of keys, all or none, under the target store's lock, as
// Notetaker.Jot says.
func (d *builtField[K1, K2, O2, D2, N2, C]) Jot(source K1, keys []K2, value C, ttl time.Duration, admit func(key K2, e Entry[O2, D2, N2]) bool) (K2, bool) {
	store := d.to
	expires := d.expiresAt(ttl)
	store.lock()
	defer store.unlock()
	_, refused, ok := d.reserveLocked(source, keys, func(C, bool) C { return value }, expires, nil, true, admit)
	return refused, ok
}

// JotAt is Jot of a value the caller computed from the field as it read it, at version, as Notetaker.JotAt says: a
// field whose version in the entry of any of keys has moved since rejects the write with a *conflict.
func (d *builtField[K1, K2, O2, D2, N2, C]) JotAt(version uint64, source K1, keys []K2, value C, ttl time.Duration,
	admit func(key K2, e Entry[O2, D2, N2]) bool) (K2, bool, error) {
	store := d.to
	expires := d.expiresAt(ttl)
	store.lock()
	defer store.unlock()
	var none K2
	for _, k := range keys {
		if current := store.entryLocked(k).versions.of(d.field.slot); current != version {
			return none, false, &conflict{read: version, current: current}
		}
	}
	_, refused, ok := d.reserveLocked(source, keys, func(C, bool) C { return value }, expires, nil, true, admit)
	return refused, ok, nil
}

// conflict is JotAt's rejection of a write whose field another write moved since the caller read it.
type conflict struct {
	// read is the version the caller read, and current the field's version at the write.
	read, current uint64
}

func (c *conflict) Error() string {
	return fmt.Sprintf("the field moved from version %d to %d since it was read", c.read, c.current)
}

// IssueEach issues a permit for value for each of sources in turn, as Issue does, under one hold of the target store's
// lock, until one is refused, and returns the permits of those before it, as Issuer.IssueEach says.
func (d *builtField[K1, K2, O2, D2, N2, C]) IssueEach(sources iter.Seq[K1], keys []K2, value func(real C, exists bool) C, ttl time.Duration,
	replacing []K1, admit func(key K2, e Entry[O2, D2, N2]) bool) []*Permit {
	store := d.to
	expires := d.expiresAt(ttl)
	store.lock()
	defer store.unlock()
	var permits []*Permit
	for source := range sources {
		permit, _, ok := d.reserveLocked(source, keys, value, expires, replacing, false, admit)
		if !ok {
			break
		}
		permits = append(permits, permit)
	}
	return permits
}

// expiresAt returns when a provisional record written now for ttl expires, or the zero time, never, for a ttl that isn't positive.
func (d *builtField[K1, K2, O2, D2, N2, C]) expiresAt(ttl time.Duration) time.Time {
	if ttl <= 0 {
		return time.Time{}
	}
	return d.to.now().Add(ttl)
}

// reserveLocked counts value for source, as Issue and Jot do. A pinned record, a note, is bound to the source object as it is
// now, or to its absence: it ends once another object, or any for a source that doesn't exist, takes the source's key.
// An unpinned one, a permit, for a source that doesn't exist yet, binds to the first object that appears.
func (d *builtField[K1, K2, O2, D2, N2, C]) reserveLocked(source K1, keys []K2, value func(real C, exists bool) C, expires time.Time,
	replacing []K1, pinned bool, admit func(key K2, e Entry[O2, D2, N2]) bool) (*Permit, K2, bool) {
	var none K2
	if d.removed {
		return nil, none, false
	}
	if !d.field.notes {
		// A field with permits keeps its fields without permits apart from its Derived fields while they differ; a
		// Notetaker's field never does. An Issuer marks its field as it's attached, and this marks the field of a
		// builtField written without one, the package's specs' of the machinery.
		d.field.permits = true
	}
	s := d.slots[source]
	v := value(s.real.value, s.hasReal)
	before, had := s.counted()
	if len(keys) == 0 || s.hasReal && d.covers(s.real.value, v) {
		// Counted already, or held on no key, which is holding nothing. A hold the source had is replaced with nothing:
		// the field moves back to its real record.
		if s.held != nil {
			d.endLocked(&s)
			d.moveLocked(before, had, s.real, true, writeHeld)
			d.storeSlotLocked(source, s)
		}
		return &Permit{}, none, true
	}
	// A hold is on keys as the caller resolved them. In a Deriver keyed by selectors, a source that exists moves
	// its hold to what its selector resolves to on its next commit or touch, and one that doesn't exist yet, such as a
	// pod about to be created, keeps keys until it appears.
	next := d.recordOf(keys, v)
	credited := make([]record[K2, C], 0, len(replacing))
	for i, r := range replacing {
		if r == source || slices.Contains(replacing[:i], r) {
			continue
		}
		if c, ok := d.slots[r].counted(); ok {
			credited = append(credited, c)
		}
	}
	for i := range next.len() {
		key := next.at(i)
		e := d.to.entryLocked(key)
		for _, c := range credited {
			if c.has(key) {
				d.remove(&e.Derived, &e.Notes, c.value)
			}
		}
		if had && before.has(key) {
			d.update(&e.Derived, &e.Notes, v, before.value)
		} else {
			var zero C
			d.update(&e.Derived, &e.Notes, v, zero)
		}
		if !admit(key, e) {
			return nil, key, false
		}
	}
	held := &provisional[K2, C]{record: next, pinned: pinned}
	held.uid, held.bound = d.uidOf(d.current(source))
	held.bound = held.bound || pinned
	same := s.held != nil && d.sameRecord(s.held.record, next)
	if same && s.held.pinned == pinned {
		// The record counts this already, bound as this write binds it, to the object it's bound to: only its expiry
		// moves.
		held.uid, held.bound = s.held.uid, s.held.bound
	}
	if s.held != nil {
		d.endLocked(&s)
	}
	held.expiry = d.deadlineLocked(source, held, expires)
	s.held = held
	if !same {
		d.moveLocked(before, had, next, true, writeHeld)
	}
	d.storeSlotLocked(source, s)
	return &Permit{surrender: func() { d.release(source, held) }}, none, true
}

// deadlineLocked schedules held to expire at expires, and returns its deadline, or nil for a hold that never expires:
// one whose expires is the zero time, or any once the Deriver stopped.
func (d *builtField[K1, K2, O2, D2, N2, C]) deadlineLocked(source K1, held *provisional[K2, C], expires time.Time) *deadline {
	if d.stopped || expires.IsZero() {
		return nil
	}
	return d.to.scheduleLocked(expires, func() { d.expireLocked(source, held) })
}

// sameRecord returns whether a and b hold one value to the same keys, so that holding b in place of a moves nothing.
func (d *builtField[K1, K2, O2, D2, N2, C]) sameRecord(a, b record[K2, C]) bool {
	if a.len() != b.len() || !d.equal(a.value, b.value) {
		return false
	}
	for i := range a.len() {
		if !b.has(a.at(i)) {
			return false
		}
	}
	return true
}

// targetGoneLocked ends the hold on key of each hold there, once key's object went from the target store, moving the
// field to what the source counts without it, and ends a hold left with no key.
func (d *builtField[K1, K2, O2, D2, N2, C]) targetGoneLocked(key K2) {
	for source, s := range d.slots {
		if s.held == nil || !s.held.record.has(key) {
			continue
		}
		before := s.held.record
		if before.len() > 1 {
			next := before
			next.keys = sliceKeys(slices.DeleteFunc(slices.Clone(before.keys.few), func(k K2) bool { return k == key }))
			s.held.record = next
			d.moveLocked(before, true, next, true, writeHeld)
			continue
		}
		d.endLocked(&s)
		after, has := s.counted()
		d.moveLocked(before, true, after, has, writeHeld)
		d.storeSlotLocked(source, s)
	}
}

// recordOf returns a provisional record of v for keys: a set for a Deriver keyed by a set, and the one key
// otherwise.
func (d *builtField[K1, K2, O2, D2, N2, C]) recordOf(keys []K2, v C) record[K2, C] {
	if d.set {
		return record[K2, C]{keys: sliceKeys(unique(keys)), set: true, value: v}
	}
	switch len(keys) {
	case 0:
		return record[K2, C]{value: v}
	case 1:
		return record[K2, C]{key: keys[0], value: v}
	default:
		panic("an Issue or a Jot of several keys against a Deriver keyed by one")
	}
}

// endLocked drops s's provisional record, for its real contribution covering it, a Surrender or a Discard, its TTL,
// or a Remove.
func (d *builtField[K1, K2, O2, D2, N2, C]) endLocked(s *sourceSlot[K2, C]) {
	s.held.done = true
	d.to.unscheduleLocked(s.held.expiry)
	s.held.expiry = nil
	s.held = nil
}

// Discard ends source's provisional record, a permit or a note, and moves the field back to source's real
// contribution, as Notetaker.Discard says. Discard of a source without one does nothing.
func (d *builtField[K1, K2, O2, D2, N2, C]) Discard(source K1) {
	d.to.lock()
	defer d.to.unlock()
	if held := d.slots[source].held; held != nil {
		d.releaseLocked(source, held)
	}
}

// release ends held, if it's still source's hold, and moves the field back to source's real contribution.
func (d *builtField[K1, K2, O2, D2, N2, C]) release(source K1, held *provisional[K2, C]) {
	d.to.lock()
	defer d.to.unlock()
	d.releaseLocked(source, held)
}

func (d *builtField[K1, K2, O2, D2, N2, C]) releaseLocked(source K1, held *provisional[K2, C]) {
	s := d.slots[source]
	if held.done || s.held != held {
		return
	}
	before, had := s.counted()
	d.endLocked(&s)
	after, has := s.counted()
	d.moveLocked(before, had, after, has, writeHeld)
	d.storeSlotLocked(source, s)
}

// expireLocked ends a provisional record whose TTL passed, from the store's expiry heap.
func (d *builtField[K1, K2, O2, D2, N2, C]) expireLocked(source K1, held *provisional[K2, C]) {
	held.expiry = nil
	if held.done {
		return
	}
	if d.onExpire != nil {
		d.onExpire()
	}
	d.releaseLocked(source, held)
}

// identity is the subset of an entry that is its object's UID, the empty UID for an object that isn't an API object.
type identity struct{ uid types.UID }

// Equal reports whether the UIDs are the same.
func (i identity) Equal(o identity) bool { return i == o }

func identityOf[K comparable, O, D, N any](_ K, e Entry[O, D, N]) identity {
	if o, ok := any(e.Object).(metav1.Object); ok {
		return identity{uid: o.GetUID()}
	}
	return identity{}
}

// noteSource is the store a Notetaker's notes' sources are in, From's, or the notes' own: the subset of each entry
// that is its object's UID (identityOf), which binds each note to its source's object.
type noteSource[KS comparable] interface {
	uidOf(slot any) (types.UID, bool)
	current(KS) any
	synced() bool
	core() any
	watch(fn func(KS)) func()
}

// notesOf builds d, a Notetaker's state in to, writing field, a note field, from src: d holds only notes, no source's
// real record, so each source's slot is its note alone, and a change of src that replaces or removes a source's object
// ends its note.
func notesOf[KS, K comparable, O, D, N any, F Contribution[F, F]](d *builtField[KS, K, O, D, N, F], src noteSource[KS],
	to *Store[K, O, D, N], field Field[K, O, D, N, F]) {
	d.uidOf = src.uidOf
	d.current = src.current
	d.fromSynced = src.synced
	if src.core() == any(to.s) {
		d.fromSynced = func() bool { return true }
	}
	d.update = func(_ *D, notes *N, next, prev F) {
		f := field.at(nil, notes)
		*f = next.Update(*f, prev)
	}
	d.equal = func(prev, next F) bool { return next.Equal(prev) }
	d.to = to.s
	d.slots = map[KS]sourceSlot[K, F]{}
	// No real record covers a note.
	d.covers = func(_, _ F) bool { return false }
	d.set = true
	d.applyFrom = func(k KS) {
		d.to.lock()
		defer d.to.unlock()
		if d.removed || d.slots[k].held == nil {
			return
		}
		// The commit of no real record ends the note if its source object went or another replaced it.
		d.commitLocked(k, d.current(k), record[K, F]{set: true}, nil, false)
	}
	d.to.lock()
	d.field = d.to.fieldLocked(newRegisteredField(field))
	d.addToTargetLocked()
	d.to.unlock()
	d.unsubscribe = src.watch(d.apply)
	d.swept.Store(true)
}

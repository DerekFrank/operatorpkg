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
	"time"

	"k8s.io/apimachinery/pkg/types"
)

// sourceSlot is what one source contributes: its real record, from its entry in the source store, and a provisional
// one, a permit Issue issued for it. The field counts the provisional record while there is one, and the real one
// otherwise.
type sourceSlot[K2 comparable, C any] struct {
	real    record[K2, C]
	hasReal bool
	held    *provisional[K2, C]
}

// provisional is a permit of a source, until its real contribution replaces it, Surrender ends it, it expires, the
// source object it's for goes, or the target entries it's on go.
type provisional[K2 comparable, C any] struct {
	record record[K2, C]
	// expiry is the provisional record's deadline in the store's expiry heap, or nil for one that never expires, as
	// once the Deriver stopped, and until is when: each entry it's on records it (markLocked), so that a read hides it
	// once it's past, before the heap ends it.
	expiry *deadline
	until  time.Time
	// uid is the UID of the source object the record is for, once bound: the source's at Issue, or, for a source that
	// didn't exist yet, the first that appears. The record ends once the source no longer holds an object of it.
	uid   types.UID
	bound bool
	done  bool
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
// real contribution replaces it, Surrender ends it, its Until passes, the source object it's for goes, or the target
// entries it's on go. Every permit that expires ends: once it's issued, a caller does nothing more with it.
type Permit struct {
	surrender func()
}

// Surrender ends the permit, for a write that definitely failed; an ambiguous failure leaves it to its Until. Surrender
// of a permit that ended, of the empty Permit Issue returns for a source that is counted already, or of a nil Permit,
// does nothing.
func (p *Permit) Surrender() {
	if p != nil && p.surrender != nil {
		p.surrender()
	}
}

// Issue issues a permit for value as source's contribution to every one of keys, all or none, under the target store's
// lock, as Issuer.Issue says, until expires, the zero time never. keys are one key for a Deriver keyed by one, and a
// set for a Deriver keyed by a set. A source whose real contribution isn't zero is counted already, and an
// Issue of no keys is on none, so either issues nothing and succeeds, with an empty Permit, ending a permit source had.
func (d *builtField[K1, K2, O2, D2, N2, C]) Issue(source K1, keys []K2, value func(real C, exists bool) C, expires time.Time,
	replacing []K1, admit func(key K2, e Entry[O2, D2, N2]) bool) (*Permit, K2, bool) {
	store := d.to
	store.lock()
	defer store.unlock()
	return d.reserveLocked(source, keys, value, expires, replacing, admit)
}

// IssueEach issues a permit for value for each of sources in turn, as Issue does, under one hold of the target store's
// lock, until one is refused, and returns the permits of those before it, as Issuer.IssueEach says.
func (d *builtField[K1, K2, O2, D2, N2, C]) IssueEach(sources iter.Seq[K1], keys []K2, value func(real C, exists bool) C, expires time.Time,
	replacing []K1, admit func(key K2, e Entry[O2, D2, N2]) bool) []*Permit {
	store := d.to
	store.lock()
	defer store.unlock()
	var permits []*Permit
	for source := range sources {
		permit, _, ok := d.reserveLocked(source, keys, value, expires, replacing, admit)
		if !ok {
			break
		}
		permits = append(permits, permit)
	}
	return permits
}

// reserveLocked counts value for source, as Issue does. A permit for a source that doesn't exist yet binds to the first
// object that appears.
func (d *builtField[K1, K2, O2, D2, N2, C]) reserveLocked(source K1, keys []K2, value func(real C, exists bool) C, expires time.Time,
	replacing []K1, admit func(key K2, e Entry[O2, D2, N2]) bool) (*Permit, K2, bool) {
	var none K2
	if d.removed {
		return nil, none, false
	}
	// A field with permits keeps its fields without permits apart from its Derived fields while they differ. An Issuer
	// marks its field as it's attached, and this marks the field of a builtField written without one, the package's
	// specs' of the machinery.
	d.field.permits = true
	s := d.slots[source]
	v := value(s.real.value, s.hasReal)
	before, had := s.counted()
	if len(keys) == 0 || s.hasReal && d.replaces(s.real.value) {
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
				d.remove(&e.Derived, c.value)
			}
		}
		if had && before.has(key) {
			d.update(&e.Derived, v, before.value)
		} else {
			var zero C
			d.update(&e.Derived, v, zero)
		}
		if !admit(key, e) {
			return nil, key, false
		}
	}
	held := &provisional[K2, C]{record: next}
	held.uid, held.bound = d.uidOf(d.current(source))
	same := s.held != nil && d.sameRecord(s.held.record, next)
	if same {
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
	d.markLocked(held)
	d.storeSlotLocked(source, s)
	return &Permit{surrender: func() { d.release(source, held) }}, none, true
}

// deadlineLocked schedules held to expire at expires, and returns its deadline, or nil for a hold that never expires:
// one whose expires is the zero time, or any once the Deriver stopped.
func (d *builtField[K1, K2, O2, D2, N2, C]) deadlineLocked(source K1, held *provisional[K2, C], expires time.Time) *deadline {
	if d.stopped || expires.IsZero() {
		return nil
	}
	held.until = expires
	return d.to.scheduleLocked(expires, func() { d.expireLocked(source, held) })
}

// markLocked records held's deadline on each entry it's on, with the end that takes its value out of the field, so
// that a read hides it once it's past (core.visible), as it hides a note: its real contribution is the zero C while
// it's held, so the field without it is the field with the zero C in its place. A hold that never expires records
// nothing.
func (d *builtField[K1, K2, O2, D2, N2, C]) markLocked(held *provisional[K2, C]) {
	if held.expiry == nil {
		return
	}
	value := held.record.value
	end := func(f *D2) {
		var zero C
		d.update(f, zero, value)
	}
	for i := range held.record.len() {
		d.to.holdLocked(held.record.at(i), held, held.until, end)
	}
}

// unmarkLocked takes held's deadline off each entry it's on, once it ends, moves, or no longer expires.
func (d *builtField[K1, K2, O2, D2, N2, C]) unmarkLocked(held *provisional[K2, C]) {
	if held.until.IsZero() {
		return
	}
	for i := range held.record.len() {
		d.to.holdLocked(held.record.at(i), held, time.Time{}, nil)
	}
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
			d.unmarkLocked(s.held)
			s.held.record = next
			d.moveLocked(before, true, next, true, writeHeld)
			d.markLocked(s.held)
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
		panic("an Issue of several keys against a Deriver keyed by one")
	}
}

// endLocked drops s's provisional record, for its real contribution covering it, a Surrender, its Until, or a Remove.
func (d *builtField[K1, K2, O2, D2, N2, C]) endLocked(s *sourceSlot[K2, C]) {
	d.unmarkLocked(s.held)
	s.held.done = true
	d.to.unscheduleLocked(s.held.expiry)
	s.held.expiry = nil
	s.held = nil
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

// expireLocked ends a provisional record whose Until passed, from the store's expiry heap.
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

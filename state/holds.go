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
	"time"
)

// HoldableField is a Field of the Derived fields of a store of K, O and D that holds can be made on: one whose type is
// its own Contribution, so that what's held for a source is the field's own value, which the source's real contribution
// covers. KS is the key type of the holds' sources: the store's own K for a record about the entry itself, or another
// store's, such as the pods a nomination is held for on a NodeClaim's entry. Make one with HoldableFieldAt, as a
// generated handle of a field marked +state:holds is, with source=KS for a source of another key type.
type HoldableField[KS, K comparable, O, D any, F Contribution[F, F]] struct {
	Field[D, F]
}

// HoldableFieldAt returns the HoldableField of the field ptr picks out of a D, named name, at slot, as FieldAt does,
// compared with F's own Equal. KS is its holds' source key type, and K and O are the store's, which the caller names.
func HoldableFieldAt[KS, K comparable, O, D any, F Contribution[F, F]](slot int, name string, ptr func(*D) *F) HoldableField[KS, K, O, D, F] {
	return HoldableField[KS, K, O, D, F]{Field: FieldAt(slot, name, ptr, func(a, b F) bool { return a.Equal(b) })}
}

// Holds returns the holds on f in s, for writes; read-only code reads the field through a Reader. The holds belong to
// the field, and f has one claimant per store: a second Holds of f in s panics. Any number of the DerivedFields WithDerived
// built into s may also write f. A hold is a provisional contribution of a source keyed by KS, counted in place of the
// source's real one from the first of them, in construction order, from a source keyed by KS contributing an F, so that
// the source's real contribution there covers what's held for it, and the hold binds to that source's object by its UID.
// With none, a field whose KS is the store's K is held-only for its holds, as a record about an object, such as a
// NodePool's drift back-off, which only what's Set for an entry, under its own key, sets, bound to the object Set sees;
// one of another KS panics, as no source binds its holds.
func (f HoldableField[KS, K, O, D, F]) Holds(s *Store[K, O, D]) *Holds[KS, K, O, D, F] {
	c := s.s
	slot := f.Slot()
	c.mu.Lock()
	if c.holds[slot] {
		c.mu.Unlock()
		panic(fmt.Sprintf("a second Holds of %s in one store", f.describe()))
	}
	c.holds[slot] = true
	for _, w := range c.writers[slot] {
		if d, ok := w.(*derivation[KS, K, O, D, F]); ok {
			c.mu.Unlock()
			return &Holds[KS, K, O, D, F]{d: d}
		}
	}
	c.mu.Unlock()
	if reflect.TypeFor[KS]() != reflect.TypeFor[K]() {
		panic(fmt.Sprintf("Holds of %s, whose holds are of sources keyed by %s, which no DerivedField from a source keyed by %s contributing a %s writes, so no source binds them",
			f.describe(), reflect.TypeFor[KS](), reflect.TypeFor[KS](), reflect.TypeFor[F]()))
	}
	held := DeriveFromSelf(identityOf[K, O, D], func(K, identity) K {
		var none K
		return none
	}, func(K, identity) F {
		var zero F
		return zero
	}, f.ptr)
	return &Holds[KS, K, O, D, F]{d: any(held.build(s)).(*derivation[KS, K, O, D, F])}
}

// describe names the field, by its name, or its type and slot for a field without one.
func (f Field[D, F]) describe() string {
	if f.name != "" {
		return f.name
	}
	return fmt.Sprintf("the field of %s at slot %d", reflect.TypeFor[D](), f.slot)
}

// Holds are the holds on one HoldableField of a store's entries: provisional contributions of its sources, keyed by KS, each held until the source's real contribution covers it (Contribution.Covers), Release ends it, its TTL
// passes, the source object it's for goes, or the entries it's held on go. Make one with HoldableField.Holds.
type Holds[KS, K comparable, O, D any, F Contribution[F, F]] struct {
	d *derivation[KS, K, O, D, F]
}

// Reserve holds value as source's contribution to every one of keys, all or none, under the store's lock, for a
// decision whose object will record it: such as the name of a NodeClaim about to be created, or of one about to be
// patched. value is computed from source's real contribution, if it has one, so that a provisional contribution over
// an object that already counts, such as a reboot's, carries everything else the object contributes. keys are one key
// for a field whose DerivedField is keyed by one, and a set for one keyed by a set.
//
// The hold holds until the first of: source's real contribution covers it; Release; ttl on the store's clock, a ttl
// that isn't positive never expiring, nor any hold once the store closes; the source object it's for going, or another
// UID replacing it, the object being the one source holds at Reserve, or, for a source that doesn't exist yet, the
// first that appears; and the entry of a key going, which ends the hold on that key, and the hold once it holds no
// key.
//
// admit sees each key's entry with the hold counted in its Derived fields: source's current contribution there, and
// what replacing contribute there, taken out, and value put in. It must not change the entry. replacing are sources
// that stop contributing before source counts, such as the nodes a disruption replaces, each credited once. One
// refusal holds nothing, leaves a hold source had as it was, and returns the key that refused.
//
// A source whose real contribution already covers value is counted already, so Reserve holds nothing and succeeds,
// with an empty Hold. A Reserve for a source that holds already replaces its hold, all or none, as one move of the
// field: a decision that narrows or redoes what it holds. One that holds what the hold holds, to the same keys, only
// moves its expiry to ttl from now, and writes and notifies nothing. Removed Holds grant nothing.
func (h *Holds[KS, K, O, D, F]) Reserve(source KS, keys []K, value func(real F, exists bool) F, ttl time.Duration,
	replacing []KS, admit func(key K, e Entry[O, D]) bool) (*Hold, K, bool) {
	return h.d.Reserve(source, keys, value, ttl, replacing, admit)
}

// ReserveEach holds value for each of sources in turn, as Reserve does, under one hold of the store's lock, until one
// is refused, and returns the holds of those before it, so sources may yield names as they're asked for, under the
// lock, cheaply and without blocking: a decision for several objects at once, such as a static NodePool's replicas,
// that no other admission interleaves with. admit sees the entries with the holds granted before each counted.
func (h *Holds[KS, K, O, D, F]) ReserveEach(sources iter.Seq[KS], keys []K, value func(real F, exists bool) F, ttl time.Duration,
	replacing []KS, admit func(key K, e Entry[O, D]) bool) []*Hold {
	return h.d.ReserveEach(sources, keys, value, ttl, replacing, admit)
}

// Set holds value as source's contribution to every one of keys, all or none, under the store's lock, as Reserve does,
// for a held-only field: one no source's real contribution ever covers, so that only what's Set sets it, such as a
// NodePool's drift back-off. It returns no Hold: what Set holds ends by Release(source), at ttl on the store's clock
// (never, for a ttl that isn't positive), with the source object or another UID replacing it, or with the entry of a
// key, so a writer whose values replace each other needn't keep each one's Hold. It's bound to the source object Set
// sees, never a later one: what's Set for a source that doesn't exist ends once an object appears for it, so that a
// value written about an object never outlives the object, nor passes to one recreated under its key. admit sees each
// key's entry with value counted in place of what source held, and one refusal holds nothing, leaves what source held
// as it was, and returns the key that refused. A Set for a source that holds already replaces what it holds, and one
// that holds what it holds, to the same keys, only moves its expiry to ttl from now, writing and notifying nothing.
func (h *Holds[KS, K, O, D, F]) Set(source KS, keys []K, value F, ttl time.Duration, admit func(key K, e Entry[O, D]) bool) (K, bool) {
	return h.d.Set(source, keys, value, ttl, admit)
}

// SetAt is Set of a value the caller computed from the field as it read it, at version, its VersionOf in the entry it
// read: a read-modify-write of the field. If the field's version in the entry of any of keys has moved since, the
// write is rejected with a *Conflict, holding nothing and leaving what source held as it was. SetAt doesn't retry: the
// caller rereads the field and decides, whether to recompute its value and SetAt again, or to drop the write, as a
// write whose effect the other one already made would. Without a conflict, it's Set: one refusal returns the key that
// refused, and nil.
func (h *Holds[KS, K, O, D, F]) SetAt(version uint64, source KS, keys []K, value F, ttl time.Duration,
	admit func(key K, e Entry[O, D]) bool) (K, bool, error) {
	return h.d.SetAt(version, source, keys, value, ttl, admit)
}

// Release ends the hold source holds, whichever Reserve or Set made it, and moves the field back to source's real
// contribution, for a writer that ends a value it holds without keeping each Reserve's Hold: one whose holds replace
// each other, such as a NodePool's drift back-off, which each failure re-reserves at its next level. Release of a source
// that holds nothing does nothing.
func (h *Holds[KS, K, O, D, F]) Release(source KS) { h.d.Release(source) }

// Remove ends every hold, moving the field back to each source's real contribution, and grants nothing after: for a
// writer whose holds are replaced wholesale, such as on a reconfiguration.
func (h *Holds[KS, K, O, D, F]) Remove() { h.d.releaseAll() }

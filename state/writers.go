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
	"sync"
	"time"
)

// DerivedField is a Field of the Derived fields of a store of K, O and D that only Derivers write, with no permits or
// notes: a field marked +state:derived alone, such as a NodePool's NodeClaims' cost. A Deriver's value is a function of
// the stores' facts: rebuilding the store from its objects gives the same value. A value that fails this is a permit or
// a note. Make one with DerivedFieldAt, as a generated handle is.
type DerivedField[K comparable, O, D, F any] struct {
	Field[K, O, D, F]
}

// DerivedFieldAt returns the DerivedField of the field ptr picks out of a D, named name, at slot, compared with equal,
// as FieldAt does.
func DerivedFieldAt[K comparable, O, D, F any](slot int, name string, ptr func(*D) *F, equal func(a, b F) bool) DerivedField[K, O, D, F] {
	return DerivedField[K, O, D, F]{Field: FieldAt[K, O](slot, name, ptr, equal)}
}

// PermitField is a Field of the Derived fields of a store of K, O and D that permits are issued on: one whose type is
// its own Contribution, so that what a permit counts for a source is the field's own value, which the source's real
// contribution covers. KS is the key type of the permits' sources: the store's own K for a permit about the entry
// itself, or another store's, such as the NodeClaims a NodePool's limits are permitted for. Make one with
// PermitFieldAt, as a generated handle of a field marked +state:permits is, with source=KS for a source of another key
// type. Its one Issuer is IssuerOf it.
type PermitField[KS, K comparable, O, D any, F Contribution[F, F]] struct {
	Field[K, O, D, F]
}

// PermitFieldAt returns the PermitField of the field ptr picks out of a D, named name, at slot, as FieldAt does,
// compared with F's own Equal. KS is its permits' source key type, and K and O are the store's, which the caller names.
func PermitFieldAt[KS, K comparable, O, D any, F Contribution[F, F]](slot int, name string, ptr func(*D) *F) PermitField[KS, K, O, D, F] {
	return PermitField[KS, K, O, D, F]{Field: FieldAt[K, O](slot, name, ptr, func(a, b F) bool { return a.Equal(b) })}
}

// NoteField is a Field of the Derived fields of a store of K, O and D that only notes write: a record about an object,
// such as a NodePool's drift back-off, that nothing real covers. KS is the key type of the notes' sources: the store's
// own K, a note about the entry itself, or, with source=KS, another store's, such as the pods a NodeClaim is nominated
// for, whose objects a Deriver from that store binds the notes to. Make one with NoteFieldAt, as a generated
// handle of a field marked +state:notes is. Its one Notetaker is NotetakerOf it.
type NoteField[KS, K comparable, O, D any, F Contribution[F, F]] struct {
	Field[K, O, D, F]
}

// NoteFieldAt returns the NoteField of the field ptr picks out of a D, named name, at slot, as FieldAt does, compared
// with F's own Equal. KS is its notes' source key type, and K and O are the store's, which the caller names.
func NoteFieldAt[KS, K comparable, O, D any, F Contribution[F, F]](slot int, name string, ptr func(*D) *F) NoteField[KS, K, O, D, F] {
	return NoteField[KS, K, O, D, F]{Field: FieldAt[K, O](slot, name, ptr, func(a, b F) bool { return a.Equal(b) })}
}

// describe names the field, by its name, or its type and slot for a field without one.
func (f Field[K, O, D, F]) describe() string {
	if f.name != "" {
		return f.name
	}
	return fmt.Sprintf("the field of %s at slot %d", reflect.TypeFor[D](), f.slot)
}

// storeWriter is an Issuer or a Notetaker that WithIssuer or WithNotetaker attaches to a store of K, O and D.
type storeWriter[K comparable, O, D any] interface {
	attach(s *Store[K, O, D])
}

type writerOption[K comparable, O, D any] struct{ writer storeWriter[K, O, D] }

func (writerOption[K, O, D]) storeOption() {}

// WithIssuer attaches iss, an IssuerOf a PermitField, to the store as it's built, after its Derivers, so that iss
// issues the field's permits there. The field needs a Deriver WithDeriver builds into the store, from a source
// keyed by KS contributing an F, whose real contributions cover the permits: without one, the build panics, as it does
// for a field another Issuer or a Notetaker writes there already, and for an Issuer attached already, to this store or
// another.
func WithIssuer[KS, K comparable, O, D any, F Contribution[F, F]](iss *Issuer[KS, K, O, D, F]) StoreOption {
	return writerOption[K, O, D]{writer: iss}
}

// WithNotetaker attaches n, a NotetakerOf a NoteField, to the store as it's built, after its Derivers, so that n
// writes the field's notes there. A note field of the store's own key is written by n alone: a Deriver of it
// panics the build. One of another key type, source=KS, needs a Deriver from a source keyed by KS, which
// contributes nothing and binds the notes to their sources' objects: without one, the build panics. The build panics
// too for a field another Notetaker or an Issuer writes there already, and for a Notetaker attached already, to this
// store or another.
func WithNotetaker[KS, K comparable, O, D any, F Contribution[F, F]](n *Notetaker[KS, K, O, D, F]) StoreOption {
	return writerOption[K, O, D]{writer: n}
}

// attachment is where a writer is attached: the field's state in the store it's attached to, set once, as the store is
// built.
type attachment[KS, K comparable, O, D any, F Contribution[F, F]] struct {
	mu sync.Mutex
	d  *builtField[KS, K, O, D, F]
}

// bind records d as the writer's, and panics if the writer is attached already.
func (a *attachment[KS, K, O, D, F]) bind(what string, f Field[K, O, D, F], d *builtField[KS, K, O, D, F]) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.d != nil {
		panic(fmt.Sprintf("%s of %s attached to a second store", what, f.describe()))
	}
	a.d = d
}

// field returns the field's state in the store the writer is attached to, and panics if it isn't attached.
func (a *attachment[KS, K, O, D, F]) field(what string, f Field[K, O, D, F]) *builtField[KS, K, O, D, F] {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.d == nil {
		panic(fmt.Sprintf("%s of %s used, but never attached to a store: pass it to the store's builder with %s",
			what, f.describe(), map[string]string{"an Issuer": "WithIssuer", "a Notetaker": "WithNotetaker"}[what]))
	}
	return a.d
}

// claimLocked marks f's slot written by a writer in c, unless one writes it already, and returns whether it did: a
// field is written by Derivers only, by Derivers plus one Issuer, or by one Notetaker.
func claimLocked[K comparable, O, D, F any](c *core[K, O, D], f Field[K, O, D, F]) bool {
	if c.written[f.slot] {
		return false
	}
	c.written[f.slot] = true
	return true
}

// secondWriter is the panic of a writer of f, what, in a store where another writes f.
func secondWriter[K comparable, O, D, F any](what string, f Field[K, O, D, F]) string {
	return fmt.Sprintf("%s of %s, which another Issuer or Notetaker writes in the store: a field is written by Derivers "+
		"only, by Derivers plus one Issuer, or by one Notetaker", what, f.describe())
}

// deriverLocked returns the first Deriver built into c that writes f's slot from a source keyed by KS, in
// construction order.
func deriverLocked[KS, K comparable, O, D any, F Contribution[F, F]](c *core[K, O, D], slot int) (*builtField[KS, K, O, D, F], bool) {
	for _, w := range c.writers[slot] {
		if d, ok := w.(*builtField[KS, K, O, D, F]); ok {
			return d, true
		}
	}
	return nil, false
}

// IssuerOption configures an Issuer: OnExpire.
type IssuerOption interface{ issuerOption() }

type onExpire struct{ fn func() }

func (onExpire) issuerOption() {}

// OnExpire is the option of an Issuer that calls fn for each of its permits that expires, under the store's lock, such
// as to count permits whose caller never said what became of the object they were for. fn must not block.
func OnExpire(fn func()) IssuerOption { return onExpire{fn: fn} }

// Issuer issues the permits on one PermitField of a store's entries: provisional contributions of its sources, keyed
// by KS, each counted in place of the source's real contribution until the real one covers it (Contribution.Covers),
// Surrender ends it, its TTL passes, the source object it's for goes, or the entries it's issued on go. Make one with
// IssuerOf, and attach it to its store with WithIssuer; read-only code reads the field through a Reader.
type Issuer[KS, K comparable, O, D any, F Contribution[F, F]] struct {
	field   PermitField[KS, K, O, D, F]
	expired func()
	at      attachment[KS, K, O, D, F]
}

// IssuerOf returns the Issuer of f, for WithIssuer to attach to f's store. It panics if an opt doesn't configure an
// Issuer.
func IssuerOf[KS, K comparable, O, D any, F Contribution[F, F]](f PermitField[KS, K, O, D, F], opts ...IssuerOption) *Issuer[KS, K, O, D, F] {
	iss := &Issuer[KS, K, O, D, F]{field: f}
	for _, opt := range opts {
		switch o := opt.(type) {
		case onExpire:
			iss.expired = o.fn
		default:
			panic(fmt.Sprintf("%T doesn't configure an Issuer of %s", opt, f.describe()))
		}
	}
	return iss
}

// attach attaches the Issuer to s, as WithIssuer does: to the first Deriver built into s that writes the field from
// a source keyed by KS, whose real contributions cover the permits.
func (iss *Issuer[KS, K, O, D, F]) attach(s *Store[K, O, D]) {
	c := s.s
	f := iss.field.Field
	c.mu.Lock()
	d, ok := deriverLocked[KS, K, O, D, F](c, f.slot)
	if !ok {
		c.mu.Unlock()
		panic(fmt.Sprintf("an Issuer of %s, whose permits are of sources keyed by %s, which no Deriver from a source keyed by %s contributing a %s writes, so nothing covers them",
			f.describe(), reflect.TypeFor[KS](), reflect.TypeFor[KS](), reflect.TypeFor[F]()))
	}
	if !claimLocked(c, f) {
		c.mu.Unlock()
		panic(secondWriter("an Issuer", f))
	}
	d.onExpire = iss.expired
	d.field.permits = true
	c.mu.Unlock()
	iss.at.bind("an Issuer", f, d)
}

// Issue issues a permit for value as source's contribution to every one of keys, all or none, under the store's lock,
// for a decision whose object will record it: such as the name of a pod about to be created, or of one about to be
// patched. value is computed from source's real contribution, if it has one, so that a permit over an object that
// already counts, such as a reboot's, carries everything else the object contributes. keys are one key for a field
// whose Deriver is keyed by one, several of which panic, and a set for one keyed by a set.
//
// The permit holds until the first of: source's real contribution covers it; Surrender; ttl on the store's clock, a ttl
// that isn't positive never expiring, nor any permit once the store closes; the source object it's for going, or
// another UID replacing it, the object being the one source holds at Issue, or, for a source that doesn't exist yet,
// the first that appears; and the entry of a key going, which ends the permit on that key, and the permit once it's on
// no key.
//
// admit sees each key's entry with the permit counted in its Derived fields: source's current contribution there, and
// what replacing contribute there, taken out, and value put in. It must not change the entry. replacing are sources
// that stop contributing before source counts, such as the pods a rollout replaces, each credited once. One
// refusal issues nothing, leaves a permit source had as it was, and returns the key that refused.
//
// A source whose real contribution already covers value is counted already, so Issue issues nothing and succeeds,
// with an empty Permit. An Issue for a source that has a permit already replaces it, all or none, as one move of the
// field: a decision that narrows or redoes what it's permitted. One of what the permit counts, to the same keys, only
// moves its expiry to ttl from now, and writes and notifies nothing. It panics if the Issuer was never attached.
func (iss *Issuer[KS, K, O, D, F]) Issue(source KS, keys []K, value func(real F, exists bool) F, ttl time.Duration,
	replacing []KS, admit func(key K, e Entry[O, D]) bool) (*Permit, K, bool) {
	return iss.at.field("an Issuer", iss.field.Field).Issue(source, keys, value, ttl, replacing, admit)
}

// IssueEach issues a permit for value for each of sources in turn, as Issue does, under one hold of the store's lock,
// until one is refused, and returns the permits of those before it, so sources may yield names as they're asked for,
// under the lock, cheaply and without blocking: a decision for several objects at once, such as the pods a controller
// creates together, that no other admission interleaves with. admit sees the entries with the permits issued before
// each counted.
func (iss *Issuer[KS, K, O, D, F]) IssueEach(sources iter.Seq[KS], keys []K, value func(real F, exists bool) F, ttl time.Duration,
	replacing []KS, admit func(key K, e Entry[O, D]) bool) []*Permit {
	return iss.at.field("an Issuer", iss.field.Field).IssueEach(sources, keys, value, ttl, replacing, admit)
}

// Notetaker writes the notes on one NoteField of a store's entries: a value for a source, keyed by KS, that nothing
// real covers, which ends at its TTL, by Discard, or with its source object or the entries it's on. Make one with
// NotetakerOf, and attach it to its store with WithNotetaker; read-only code reads the field through a Reader.
type Notetaker[KS, K comparable, O, D any, F Contribution[F, F]] struct {
	field NoteField[KS, K, O, D, F]
	at    attachment[KS, K, O, D, F]
}

// NotetakerOf returns the Notetaker of f, for WithNotetaker to attach to f's store.
func NotetakerOf[KS, K comparable, O, D any, F Contribution[F, F]](f NoteField[KS, K, O, D, F]) *Notetaker[KS, K, O, D, F] {
	return &Notetaker[KS, K, O, D, F]{field: f}
}

// attach attaches the Notetaker to s, as WithNotetaker does: for a field of s's own key type, which no Deriver
// writes, to a self-Deriver that binds each note to the object its source holds; for one of another key type, to
// the first Deriver built into s from a source keyed by KS that writes the field, which binds its notes.
func (n *Notetaker[KS, K, O, D, F]) attach(s *Store[K, O, D]) {
	c := s.s
	f := n.field.Field
	c.mu.Lock()
	if c.written[f.slot] {
		c.mu.Unlock()
		panic(secondWriter("a Notetaker", f))
	}
	if reflect.TypeFor[KS]() == reflect.TypeFor[K]() {
		if len(c.writers[f.slot]) != 0 {
			c.mu.Unlock()
			panic(fmt.Sprintf("a Notetaker of %s, which a Deriver writes: a note field of the store's own key is written by its Notetaker alone",
				f.describe()))
		}
		claimLocked(c, f)
		c.mu.Unlock()
		self := SelfDeriverOf(identityOf[K, O, D], func(K, identity) K {
			var none K
			return none
		}, func(K, identity) F {
			var zero F
			return zero
		}, f)
		d := any(self.build(s)).(*builtField[KS, K, O, D, F])
		c.mu.Lock()
		d.field.notes = true
		c.mu.Unlock()
		n.at.bind("a Notetaker", f, d)
		return
	}
	d, ok := deriverLocked[KS, K, O, D, F](c, f.slot)
	if !ok {
		c.mu.Unlock()
		panic(fmt.Sprintf("a Notetaker of %s, whose notes are of sources keyed by %s, which no Deriver from a source keyed by %s contributing a %s writes, so no source binds them",
			f.describe(), reflect.TypeFor[KS](), reflect.TypeFor[KS](), reflect.TypeFor[F]()))
	}
	claimLocked(c, f)
	d.field.notes = true
	c.mu.Unlock()
	n.at.bind("a Notetaker", f, d)
}

// Jot writes value as source's note on every one of keys, all or none, under the store's lock, for a note field: one
// no source's real contribution ever covers, such as a NodePool's drift back-off. It returns no receipt: a note ends by
// Discard(source), at ttl on the store's clock (never, for a ttl that isn't positive), with the source object or
// another UID replacing it, or with the entry of a key, so a writer whose values replace each other needn't keep each
// one. It's bound to the source object Jot sees, never a later one: a note for a source that doesn't exist ends once an
// object appears for it, so that a value written about an object never outlives the object, nor passes to one
// recreated under its key. admit sees each key's entry with value counted in place of source's note, and one refusal
// writes nothing, leaves source's note as it was, and returns the key that refused. A Jot for a source that has a note
// already replaces it, and one of the note's value, to the same keys, only moves its expiry to ttl from now, writing
// and notifying nothing. A Jot of no keys writes nothing, and ends source's note. It panics if the Notetaker was never
// attached.
func (n *Notetaker[KS, K, O, D, F]) Jot(source KS, keys []K, value F, ttl time.Duration, admit func(key K, e Entry[O, D]) bool) (K, bool) {
	return n.at.field("a Notetaker", n.field.Field).Jot(source, keys, value, ttl, admit)
}

// JotAt is Jot of a value the caller computed from the field as it read it, at version, its VersionOf in the entry it
// read: a read-modify-write of the field. If the field's version in the entry of any of keys has moved since, the
// write is rejected with an error, writing nothing and leaving source's note as it was. JotAt doesn't retry: the
// caller rereads the field and decides, whether to recompute its value and JotAt again, or to drop the write, as a
// write whose effect the other one already made would. Without a conflict, it's Jot: one refusal returns the key that
// refused, and nil.
func (n *Notetaker[KS, K, O, D, F]) JotAt(version uint64, source KS, keys []K, value F, ttl time.Duration,
	admit func(key K, e Entry[O, D]) bool) (K, bool, error) {
	return n.at.field("a Notetaker", n.field.Field).JotAt(version, source, keys, value, ttl, admit)
}

// Discard ends source's note, for a writer that ends a value without waiting for its TTL: one whose notes replace each
// other, such as a NodePool's drift back-off, which a success resets. Discard of a source without a note does nothing.
func (n *Notetaker[KS, K, O, D, F]) Discard(source KS) {
	n.at.field("a Notetaker", n.field.Field).Discard(source)
}

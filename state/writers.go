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
)

// DerivedField is a Field of the Derived fields of a store of K, O, D and N that only Derivers write, with no
// permits: a field marked +state:derived alone, such as a NodePool's NodeClaims' cost. A Deriver's value is a function
// of the stores' facts: rebuilding the store from its objects gives the same value. A value that fails this is a
// permit or a note. Make one with DerivedFieldAt, as a generated handle is.
type DerivedField[K comparable, O, D, N, F any] struct {
	Field[K, O, D, N, F]
}

// DerivedFieldAt returns the DerivedField of the field ptr picks out of a D, named name, at slot, compared with equal,
// as FieldAt does. K, O and N are the store's, which the caller names.
func DerivedFieldAt[K comparable, O, N, D, F any](slot int, name string, ptr func(*D) *F, equal func(a, b F) bool) DerivedField[K, O, D, N, F] {
	return DerivedField[K, O, D, N, F]{Field: FieldAt[K, O, N](slot, name, ptr, equal)}
}

// PermitField is a Field of the Derived fields of a store of K, O, D and N that permits are issued on: one whose type
// is its own Contribution, so that what a permit counts for a source is the field's own value, which the source's real
// contribution replaces once it isn't the zero F. So a permit field's source contributes the zero F until it counts
// what its permit stood in for, such as a NodeClaim's usage of its NodePool's limits until it has launched, whatever
// it counts then. KS is the key type of the permits' sources: the store's own K for a permit about the entry
// itself, or another store's, such as the NodeClaims a NodePool's limits are permitted for. Make one with
// PermitFieldAt, as a generated handle of a field marked +state:permits is, with source=KS for a source of another key
// type. Its one Issuer is IssuerOf it.
type PermitField[KS, K comparable, O, D, N any, F Contribution[F, F]] struct {
	Field[K, O, D, N, F]
}

// PermitFieldAt returns the PermitField of the field ptr picks out of a D, named name, at slot, as FieldAt does,
// compared with F's own Equal. KS is its permits' source key type, and K, O and N are the store's, which the caller
// names.
func PermitFieldAt[KS, K comparable, O, N, D any, F Contribution[F, F]](slot int, name string, ptr func(*D) *F) PermitField[KS, K, O, D, N, F] {
	return PermitField[KS, K, O, D, N, F]{Field: FieldAt[K, O, N](slot, name, ptr, func(a, b F) bool { return a.Equal(b) })}
}

// describe names the field, by its name, or its type and slot for a field without one.
func (f Field[K, O, D, N, F]) describe() string {
	if f.name != "" {
		return f.name
	}
	return fmt.Sprintf("the field of %s at slot %d", reflect.TypeFor[D](), f.slot)
}

// storeWriter is an Issuer or a Notetaker that WithIssuer or WithNotetaker attaches to a store of K, O, D and N.
type storeWriter[K comparable, O, D, N any] interface {
	attach(s *Store[K, O, D, N])
}

type writerOption[K comparable, O, D, N any] struct{ writer storeWriter[K, O, D, N] }

func (writerOption[K, O, D, N]) storeOption() {}

// WithIssuer attaches iss, an IssuerOf a PermitField, to the store as it's built, after its Derivers, so that iss
// issues the field's permits there. The field needs a Deriver WithDeriver builds into the store, from a source
// keyed by KS contributing an F, whose real contributions cover the permits: without one, the build panics, as it does
// for a field another Issuer writes there already, and for an Issuer attached already, to this store or another.
func WithIssuer[KS, K comparable, O, D, N any, F Contribution[F, F]](iss *Issuer[KS, K, O, D, N, F]) StoreOption {
	return writerOption[K, O, D, N]{writer: iss}
}

// WithNotetaker attaches n, a NotetakerOf a NoteField, to the store as it's built, after its Derivers, so that n
// writes the field's notes there, alone. The build panics for a field another Notetaker writes there already, and for
// a Notetaker attached already, to this store or another.
func WithNotetaker[K comparable, O, D, N, F any, C Contribution[F, C]](n *Notetaker[K, O, D, N, F, C]) StoreOption {
	return writerOption[K, O, D, N]{writer: n}
}

// attachment is where a writer is attached: its field's state in the store it's attached to, a T, set once, as the
// store is built.
type attachment[T any] struct {
	mu sync.Mutex
	d  *T
}

// bind records d as the writer's, what, of field, and panics if the writer is attached already.
func (a *attachment[T]) bind(what, field string, d *T) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.d != nil {
		panic(fmt.Sprintf("%s of %s attached to a second store", what, field))
	}
	a.d = d
}

// field returns the field's state in the store the writer, what, of field, is attached to, and panics if it isn't
// attached.
func (a *attachment[T]) field(what, field string) *T {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.d == nil {
		panic(fmt.Sprintf("%s of %s used, but never attached to a store: pass it to the store's builder with %s",
			what, field, map[string]string{"an Issuer": "WithIssuer", "a Notetaker": "WithNotetaker"}[what]))
	}
	return a.d
}

// claimLocked marks f's slot written by an Issuer in c, unless one writes it already, and returns whether it did: a
// Derived field is written by Derivers only, or by Derivers plus one Issuer.
func claimLocked[K comparable, O, D, N, F any](c *core[K, O, D, N], f Field[K, O, D, N, F]) bool {
	if c.written[f.slot] {
		return false
	}
	c.written[f.slot] = true
	return true
}

// deriverLocked returns the first Deriver built into c that writes f's slot from a source keyed by KS, in
// construction order.
func deriverLocked[KS, K comparable, O, D, N any, F Contribution[F, F]](c *core[K, O, D, N], slot int) (*builtField[KS, K, O, D, N, F], bool) {
	for _, w := range c.writers[slot] {
		if d, ok := w.(*builtField[KS, K, O, D, N, F]); ok {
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
// by KS, each counted in place of the source's real contribution until the real one replaces it,
// Surrender ends it, its Until passes, the source object it's for goes, or the entries it's issued on go. Make
// one with IssuerOf, and attach it to its store with WithIssuer; read-only code reads the field through a Reader.
type Issuer[KS, K comparable, O, D, N any, F Contribution[F, F]] struct {
	field   PermitField[KS, K, O, D, N, F]
	expired func()
	at      attachment[builtField[KS, K, O, D, N, F]]
}

// IssuerOf returns the Issuer of f, for WithIssuer to attach to f's store. A source's real contribution replaces its
// permit once it isn't the zero F, whatever it counts, as PermitField says. It panics if an opt doesn't configure an
// Issuer of f.
func IssuerOf[KS, K comparable, O, D, N any, F Contribution[F, F]](f PermitField[KS, K, O, D, N, F], opts ...IssuerOption) *Issuer[KS, K, O, D, N, F] {
	iss := &Issuer[KS, K, O, D, N, F]{field: f}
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
func (iss *Issuer[KS, K, O, D, N, F]) attach(s *Store[K, O, D, N]) {
	c := s.s
	f := iss.field.Field
	c.mu.Lock()
	d, ok := deriverLocked[KS, K, O, D, N, F](c, f.slot)
	if !ok {
		c.mu.Unlock()
		panic(fmt.Sprintf("an Issuer of %s, whose permits are of sources keyed by %s, which no Deriver from a source keyed by %s contributing a %s writes, so nothing replaces them",
			f.describe(), reflect.TypeFor[KS](), reflect.TypeFor[KS](), reflect.TypeFor[F]()))
	}
	if !claimLocked(c, f) {
		c.mu.Unlock()
		panic(fmt.Sprintf("an Issuer of %s, which another Issuer writes in the store: a Derived field is written by "+
			"Derivers only, or by Derivers plus one Issuer", f.describe()))
	}
	d.onExpire = iss.expired
	d.field.permits = true
	c.mu.Unlock()
	iss.at.bind("an Issuer", f.describe(), d)
}

// Issue issues a permit for value as source's contribution to every one of keys, all or none, under the store's lock,
// for a decision whose object will record it: such as the name of a pod about to be created, or of one about to be
// patched. value is computed from source's real contribution, if it has one, so that a permit over an object that
// already counts, such as a reboot's, carries everything else the object contributes. keys are one key for a field
// whose Deriver is keyed by one, several of which panic, and a set for one keyed by a set.
//
// The permit holds until the first of: source's real contribution, once it isn't the zero F, which replaces it; Surrender; its Until, a deadline on the
// store's clock, without which it never expires, nor does any permit once the store closes; the source object it's for
// going, or another UID replacing it, the object being the one source holds at Issue, or, for a source that doesn't
// exist yet, the first that appears; and the entry of a key going, which ends the permit on that key, and the permit
// once it's on no key. Until is the one option an Issue takes: Since panics.
//
// admit sees each key's entry with the permit counted in its Derived fields: source's current contribution there, and
// what replacing contribute there, taken out, and value put in. It must not change the entry. replacing are sources
// that stop contributing before source counts, such as the pods a rollout replaces, each credited once. One
// refusal issues nothing, leaves a permit source had as it was, and returns the key that refused.
//
// A source whose real contribution isn't the zero F is counted already, so Issue issues nothing and succeeds,
// with an empty Permit. An Issue for a source that has a permit already replaces it, all or none, as one move of the
// field: a decision that narrows or redoes what it's permitted. One of what the permit counts, to the same keys, only
// moves its expiry to its Until, and writes and notifies nothing. It panics if the Issuer was never attached.
func (iss *Issuer[KS, K, O, D, N, F]) Issue(source KS, keys []K, value func(real F, exists bool) F, replacing []KS,
	admit func(key K, e Entry[O, D, N]) bool, opts ...JotOption) (*Permit, K, bool) {
	return iss.at.field("an Issuer", iss.field.describe()).Issue(source, keys, value, untilOf("an Issue", opts), replacing, admit)
}

// IssueEach issues a permit for value for each of sources in turn, as Issue does, under one hold of the store's lock,
// until one is refused, and returns the permits of those before it, so sources may yield names as they're asked for,
// under the lock, cheaply and without blocking: a decision for several objects at once, such as the pods a controller
// creates together, that no other admission interleaves with. admit sees the entries with the permits issued before
// each counted. Each permit holds until the one Until of opts.
func (iss *Issuer[KS, K, O, D, N, F]) IssueEach(sources iter.Seq[KS], keys []K, value func(real F, exists bool) F, replacing []KS,
	admit func(key K, e Entry[O, D, N]) bool, opts ...JotOption) []*Permit {
	return iss.at.field("an Issuer", iss.field.describe()).IssueEach(sources, keys, value, untilOf("an IssueEach", opts), replacing, admit)
}

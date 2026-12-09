// Package state is a stub of github.com/awslabs/operatorpkg/state: the types and functions state-gen's output
// refers to, with the signatures the generator targets, so that the generator's tests compile its output without the
// real package.
package state

import (
	"iter"
	"maps"
	"reflect"
	"time"
)

// Entry is a store's entry: its object and its Derived fields, and the version of each Derived field by slot.
type Entry[O, D any] struct {
	Object   O
	Derived  D
	versions []uint64
}

// NewEntry returns an entry of o and d whose Derived fields are at versions, by slot.
func NewEntry[O, D any](o O, d D, versions ...uint64) Entry[O, D] {
	return Entry[O, D]{Object: o, Derived: d, versions: versions}
}

// Change is a change of one key's entry.
type Change[K comparable, O, D any] struct {
	Key             K
	Old, New        Entry[O, D]
	Existed, Exists bool
}

type core[K comparable, O, D any] struct{}

// Reader reads a store.
type Reader[K comparable, O, D any] struct{ s *core[K, O, D] }

// Store is a store and its writes.
type Store[K comparable, O, D any] struct{ Reader[K, O, D] }

// Field is one field of a Derived struct D, of type F, at a slot.
type Field[D, F any] struct {
	slot int
	name string
	ptr  func(*D) *F
}

// FieldAt returns the Field at slot, named name, that ptr points into a D at.
func FieldAt[D, F any](slot int, name string, ptr func(*D) *F) Field[D, F] {
	return Field[D, F]{slot: slot, name: name, ptr: ptr}
}

// Slot returns the field's slot.
func (f Field[D, F]) Slot() int { return f.slot }

// Name returns the field's name.
func (f Field[D, F]) Name() string { return f.name }

// Contribution is what one entry contributes to a field of type F of another's Derived, as Karpenter's is: Update
// returns field with the receiver in place of prev, the zero C taking prev out, Equal reports whether two would leave
// the field the same, and Covers whether the receiver, a real contribution, counts what a provisional one held.
type Contribution[F, C any] interface {
	Update(field F, prev C) F
	Equal(C) bool
	Covers(provisional C) bool
}

// Equaler is a value that compares itself with another of its type.
type Equaler[T any] interface {
	Equal(T) bool
}

// The contributions below are the reference implementations, copied from Karpenter's pkg/state, of the semantics the
// generated contributions of each kind have: Count and Sum of sum and count, Value of value, and Keyed of keyed.

// Count is a contribution of n to an int field that sums every source's. The zero Count contributes nothing.
type Count int

// Update returns f with n in place of prev.
func (n Count) Update(f int, prev Count) int { return f + int(n) - int(prev) }

// Equal compares counts directly.
func (n Count) Equal(o Count) bool { return n == o }

// Covers returns whether the real count counts anything.
func (n Count) Covers(Count) bool { return n != 0 }

// Sum is a contribution of x to a float64 field that sums every source's. The zero Sum contributes nothing.
type Sum float64

// Update returns f with x in place of prev.
func (x Sum) Update(f float64, prev Sum) float64 { return f + (float64(x) - float64(prev)) }

// Equal compares sums directly.
func (x Sum) Equal(o Sum) bool { return x == o }

// Covers returns whether the real sum adds anything.
func (x Sum) Covers(Sum) bool { return x != 0 }

// Value is a contribution that sets a field to V: Update sets the field to V, so the zero Value, which removes a
// source, zeroes it.
type Value[V any] struct{ V V }

// Update returns the value.
func (v Value[V]) Update(V, Value[V]) V { return v.V }

// Equal compares the values with V's own Equal when V has one, and with reflect.DeepEqual otherwise.
func (v Value[V]) Equal(o Value[V]) bool {
	if e, ok := any(v.V).(Equaler[V]); ok {
		return e.Equal(o.V)
	}
	return reflect.DeepEqual(v.V, o.V)
}

// Covers returns whether the real value isn't the zero V, compared as Equal compares.
func (v Value[V]) Covers(Value[V]) bool { return !v.Equal(Value[V]{}) }

// Map is a persistent map: Set and Delete return a new Map and leave the one they're called on intact. The stub copies;
// Karpenter's shares structure.
type Map[K comparable, V any] struct{ m map[K]V }

// Len returns how many keys m has.
func (m Map[K, V]) Len() int { return len(m.m) }

// Get returns key's value, and whether m has it.
func (m Map[K, V]) Get(key K) (V, bool) {
	v, ok := m.m[key]
	return v, ok
}

// All returns m's keys and values.
func (m Map[K, V]) All() iter.Seq2[K, V] { return maps.All(m.m) }

// Set returns m with key set to v.
func (m Map[K, V]) Set(key K, v V) Map[K, V] {
	n := make(map[K]V, len(m.m)+1)
	maps.Copy(n, m.m)
	n[key] = v
	return Map[K, V]{m: n}
}

// Delete returns m without key.
func (m Map[K, V]) Delete(key K) Map[K, V] {
	if _, ok := m.m[key]; !ok {
		return m
	}
	n := maps.Clone(m.m)
	delete(n, key)
	return Map[K, V]{m: n}
}

// Keyed is a contribution of one source's value to a Map field, under its own key: Update sets Key to Value, and the
// zero Keyed, which removes a source, deletes the key it set.
type Keyed[K comparable, V Equaler[V]] struct {
	Key   K
	Value V
	// Set is whether the source contributes: the zero Keyed contributes nothing.
	Set bool
}

// Update returns f with c's key set in place of prev's.
func (c Keyed[K, V]) Update(f Map[K, V], prev Keyed[K, V]) Map[K, V] {
	if prev.Set && (!c.Set || prev.Key != c.Key) {
		f = f.Delete(prev.Key)
	}
	if c.Set {
		f = f.Set(c.Key, c.Value)
	}
	return f
}

// Equal compares the keys, and the values by their own Equal.
func (c Keyed[K, V]) Equal(o Keyed[K, V]) bool {
	return c.Set == o.Set && (!c.Set || (c.Key == o.Key && c.Value.Equal(o.Value)))
}

// Covers returns whether the real contribution sets a key.
func (c Keyed[K, V]) Covers(Keyed[K, V]) bool { return c.Set }

// HoldableField is a Field of a store's Derived that holds can be made on: one whose type is its own Contribution.
type HoldableField[K comparable, O, D any, F Contribution[F, F]] struct {
	Field[D, F]
}

// HoldableFieldAt returns the HoldableField at slot, named name, that ptr points into a D at.
func HoldableFieldAt[K comparable, O, D any, F Contribution[F, F]](slot int, name string, ptr func(*D) *F) HoldableField[K, O, D, F] {
	return HoldableField[K, O, D, F]{Field: FieldAt(slot, name, ptr)}
}

// Holds returns the field's holds in s.
func (f HoldableField[K, O, D, F]) Holds(s *Store[K, O, D]) *Holds[K, O, D, F] {
	return &Holds[K, O, D, F]{store: s, field: f}
}

// Holds are the holds on one field of a store's entries.
type Holds[K comparable, O, D any, F Contribution[F, F]] struct {
	store *Store[K, O, D]
	field HoldableField[K, O, D, F]
}

// Hold is one hold, which Release ends.
type Hold struct{}

// Release ends the hold.
func (h *Hold) Release() {}

// Reserve holds value against keys for source until ttl, if admit admits each.
func (h *Holds[K, O, D, F]) Reserve(source K, keys []K, value func(real F, exists bool) F, ttl time.Duration,
	admit func(key K, e Entry[O, D]) bool) (*Hold, bool) {
	return &Hold{}, true
}

// ReserveEach reserves for each of sources.
func (h *Holds[K, O, D, F]) ReserveEach(sources iter.Seq[K], keys []K, value func(real F, exists bool) F, ttl time.Duration,
	admit func(key K, e Entry[O, D]) bool) (*Hold, bool) {
	return &Hold{}, true
}

// Set holds value against keys for source until ttl.
func (h *Holds[K, O, D, F]) Set(source K, keys []K, value F, ttl time.Duration) {}

// SetAt holds value against keys for source until at.
func (h *Holds[K, O, D, F]) SetAt(source K, keys []K, value F, at time.Time) {}

// Release ends source's hold.
func (h *Holds[K, O, D, F]) Release(source K) {}

// Remove ends every hold.
func (h *Holds[K, O, D, F]) Remove() {}

// Get returns the field of e's Derived. It's a function rather than a method, since a method can't take Entry's O.
func Get[O, D, F any](f Field[D, F], e Entry[O, D]) F { return *f.ptr(&e.Derived) }

// Versioned is a value and its version, which compares by Version alone.
type Versioned[F any] struct {
	Version uint64
	Value   F
}

// VersionedOf returns the field of e's Derived at its version.
func VersionedOf[O, D, F any](f Field[D, F], e Entry[O, D]) Versioned[F] {
	var v uint64
	if f.slot < len(e.versions) {
		v = e.versions[f.slot]
	}
	return Versioned[F]{Version: v, Value: *f.ptr(&e.Derived)}
}

// SubsetSpec is the part of a store's entries a reader depends on: Of picks it out of each entry, and ReadsDerived are
// the slots of the Derived fields it reads.
type SubsetSpec[K comparable, O, D any, T any] struct {
	Of           func(K, Entry[O, D]) T
	ReadsDerived []int
}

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

// Package state is a stand-in for the state package's builders, stores and holds.
package state

import (
	"context"
	"iter"
	"time"

	"github.com/awslabs/operatorpkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/manager"
)

// Gate is the startup gate every controller that reads stores is registered through.
type Gate struct{}

func NewGate() *Gate { return &Gate{} }

func WithGate(*Gate) StoreOption { return option{} }

func (*Gate) Register(ctx context.Context, m manager.Manager, cs ...controller.Controller) error {
	// The state package registers the controllers it's given.
	for _, c := range cs {
		_ = c.Register(ctx, m)
	}
	return nil
}

func (*Gate) RegisterHydrators(context.Context, manager.Manager, ...controller.Controller) error {
	return nil
}

type Entry[O, D any] struct {
	Object  O
	Derived D
}

type Reader[K comparable, O, D any] struct{}

func (Reader[K, O, D]) Source(any, ...func(K) []K) any { return nil }

// Wake folds its sources into one, calling count on each change.
func Wake(count func(), sources ...any) any { return nil }
func (Reader[K, O, D]) Synced() bool        { return true }
func (Reader[K, O, D]) Get(K, ...ReadOption) (Entry[O, D], bool) {
	return Entry[O, D]{}, false
}
func (Reader[K, O, D]) List(...ReadOption) iter.Seq2[K, Entry[O, D]] {
	return func(func(K, Entry[O, D]) bool) {}
}

// ReadOption is an option of a read.
type ReadOption struct{}

func WithoutHolds() ReadOption { return ReadOption{} }

// Index is a package-level description of an index, which a store's reads take.
type Index[K comparable, O, D any, V comparable] struct{}

func (*Index[K, O, D, V]) List(Reader[K, O, D], V, ...ReadOption) iter.Seq2[K, Entry[O, D]] {
	return func(func(K, Entry[O, D]) bool) {}
}

func IndexOn[K comparable, O, D any, V comparable](func(K, Entry[O, D]) []V) *Index[K, O, D, V] {
	return &Index[K, O, D, V]{}
}

type Store[K comparable, O, D any] struct{ Reader[K, O, D] }

func (s *Store[K, O, D]) Start(context.Context) error { return nil }
func (s *Store[K, O, D]) Close()                      {}

// StoreOption is an option NewStore and NewObjectStore build a store with.
type StoreOption interface{ storeOption() }

type option struct{}

func (option) storeOption() {}

func NewObjectStore[K comparable, O, D any](any, *Gate, ...StoreOption) *Store[K, O, D] {
	return &Store[K, O, D]{}
}

func NewStore[K comparable, O, D any](...StoreOption) *Store[K, O, D] { return &Store[K, O, D]{} }

func WithIndex[K comparable, O, D any, V comparable](*Index[K, O, D, V]) StoreOption { return option{} }

func WithDerived[K1, K2 comparable, O2, D2 any](*DerivedField[K1, K2, O2, D2]) StoreOption {
	return option{}
}

// Contribution is what a DerivedField's records contribute to a field.
type Contribution[F, C any] interface {
	Update(field F, prev C) F
	Equal(C) bool
	Covers(C) bool
}

// Count is a shared contribution, with a law test.
type Count int

func (n Count) Update(f int, prev Count) int { return f + int(n) - int(prev) }
func (n Count) Equal(o Count) bool           { return n == o }
func (n Count) Covers(Count) bool            { return n != 0 }

// Sum is a shared contribution without one.
type Sum float64 // want `Sum is a Contribution without a statetest.ExpectContribution test`

func (x Sum) Update(f float64, prev Sum) float64 { return f + float64(x-prev) }
func (x Sum) Equal(o Sum) bool                   { return x == o }
func (x Sum) Covers(Sum) bool                    { return x != 0 }

// Subset is the part of each entry of a store a reader depends on.
type Subset[K comparable, O, D, T any] struct{}

// Equaler is a Subset's value, which compares by its Equal.
type Equaler[T any] interface{ Equal(T) bool }

func SubsetOf[K comparable, O, D any, T Equaler[T]](Reader[K, O, D], func(K, Entry[O, D]) T) *Subset[K, O, D, T] {
	return &Subset[K, O, D, T]{}
}

// sourceOf is a Subset, or a Reader, whose subset is the whole entry.
type sourceOf[K comparable, O, D, T any] interface {
	sourceSubset() *Subset[K, O, D, T]
}

func (r Reader[K, O, D]) sourceSubset() *Subset[K, O, D, Entry[O, D]] {
	return &Subset[K, O, D, Entry[O, D]]{}
}

func (t *Subset[K, O, D, T]) sourceSubset() *Subset[K, O, D, T] { return t }

// DerivedField keeps a field of the entries of the store WithDerived builds it into up to date.
type DerivedField[K1, K2 comparable, O2, D2 any] struct{}

// Field is a handle on one field of a Derived type.
type Field[D, F any] struct{}

// FieldHandle is a Field or a HoldableField.
type FieldHandle[D, F any] interface {
	field() Field[D, F]
}

func (f Field[D, F]) field() Field[D, F] { return f }

// DerivedFieldOf(source, key, contribution, field, opts...).
func DerivedFieldOf[K2 comparable, O2 any, K1 comparable, O1, D1, T, D2, F any](source sourceOf[K1, O1, D1, T], key, contribution any, field FieldHandle[D2, F], opts ...any) *DerivedField[K1, K2, O2, D2] {
	return &DerivedField[K1, K2, O2, D2]{}
}

// DeriveFromSelf(subset, key, contribution, field, opts...).
func DeriveFromSelf[K comparable, O, D, T, F any](subset func(K, Entry[O, D]) T, key, contribution any, field FieldHandle[D, F], opts ...any) *DerivedField[K, K, O, D] {
	return &DerivedField[K, K, O, D]{}
}

// HoldableField is a field of a store's Derived holds can be made on.
type HoldableField[KS, K comparable, O, D, F any] struct {
	Field[D, F]
}

func (HoldableField[KS, K, O, D, F]) Holds(*Store[K, O, D]) *Holds[KS, K, O, D, F] {
	return &Holds[KS, K, O, D, F]{}
}

// Holds are the holds on one HoldableField of a store's entries.
type Holds[KS, K comparable, O, D, F any] struct{}

func (*Holds[KS, K, O, D, F]) Reserve(source KS, keys []K, value func(F, bool) F, ttl time.Duration, replacing []KS, admit func(K, Entry[O, D]) bool) (*Hold, K, bool) {
	var none K
	return nil, none, false
}

func (*Holds[KS, K, O, D, F]) ReserveEach(sources iter.Seq[KS], keys []K, value func(F, bool) F, ttl time.Duration, replacing []KS, admit func(K, Entry[O, D]) bool) []*Hold {
	return nil
}

func (*Holds[KS, K, O, D, F]) Set(source KS, keys []K, value F, ttl time.Duration, admit func(K, Entry[O, D]) bool) (K, bool) {
	var none K
	return none, false
}

func (*Holds[KS, K, O, D, F]) SetAt(version uint64, source KS, keys []K, value F, ttl time.Duration, admit func(K, Entry[O, D]) bool) (K, bool, error) {
	var none K
	return none, false, nil
}

func (*Holds[KS, K, O, D, F]) Release(KS) {}
func (*Holds[KS, K, O, D, F]) Remove()    {}

// Hold is what Reserve holds.
type Hold struct{}

func (*Hold) Release() {}

// commit is the state package's own: it writes Derived, and reserves for a caller, which only outside it are reported.
func commit[O, D any](e *Entry[O, D], d D, h *Holds[string, string, O, D, int]) {
	e.Derived = d
	h.Reserve("a", nil, nil, 0, nil, nil)
}

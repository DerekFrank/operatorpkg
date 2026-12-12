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

// Package state is a stand-in for the state package's builders, stores and writers.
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

// WakeSource folds its sources into one, calling count on each change.
func WakeSource(count func(), sources ...any) any { return nil }
func (Reader[K, O, D]) Synced() bool              { return true }
func (Reader[K, O, D]) Get(K, ...ReadOption) (Entry[O, D], bool) {
	return Entry[O, D]{}, false
}
func (Reader[K, O, D]) List(...ReadOption) iter.Seq2[K, Entry[O, D]] {
	return func(func(K, Entry[O, D]) bool) {}
}

// ReadOption is an option of a read.
type ReadOption struct{}

func WithoutPermits() ReadOption { return ReadOption{} }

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

func WithDeriver[K1, K2 comparable, O2, D2 any](*Deriver[K1, K2, O2, D2]) StoreOption {
	return option{}
}

// Contribution is what a Deriver's records contribute to a field.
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

// Deriver keeps a field of the entries of the store WithDeriver builds it into up to date.
type Deriver[K1, K2 comparable, O2, D2 any] struct{}

// Field is a handle on one field of a Derived type.
type Field[D, F any] struct{}

// DerivedField is a field only Derivers write.
type DerivedField[D, F any] struct{ Field[D, F] }

// FieldHandle is a DerivedField, a PermitField or a NoteField.
type FieldHandle[D, F any] interface {
	field() Field[D, F]
}

func (f Field[D, F]) field() Field[D, F] { return f }

// DeriverOf(source, key, contribution, field).
func DeriverOf[K2 comparable, O2 any, K1 comparable, O1, D1, T, D2, F any](source sourceOf[K1, O1, D1, T], key, contribution any, field FieldHandle[D2, F]) *Deriver[K1, K2, O2, D2] {
	return &Deriver[K1, K2, O2, D2]{}
}

// SelfDeriverOf(subset, key, contribution, field).
func SelfDeriverOf[K comparable, O, D, T, F any](subset func(K, Entry[O, D]) T, key, contribution any, field FieldHandle[D, F]) *Deriver[K, K, O, D] {
	return &Deriver[K, K, O, D]{}
}

// PermitField is a field of a store's Derived permits are issued on.
type PermitField[KS, K comparable, O, D, F any] struct {
	Field[D, F]
}

// NoteField is a field of a store's Derived notes are written on.
type NoteField[KS, K comparable, O, D, F any] struct {
	Field[D, F]
}

func IssuerOf[KS, K comparable, O, D, F any](PermitField[KS, K, O, D, F], ...IssuerOption) *Issuer[KS, K, O, D, F] {
	return &Issuer[KS, K, O, D, F]{}
}

func NotetakerOf[KS, K comparable, O, D, F any](NoteField[KS, K, O, D, F]) *Notetaker[KS, K, O, D, F] {
	return &Notetaker[KS, K, O, D, F]{}
}

func WithIssuer[KS, K comparable, O, D, F any](*Issuer[KS, K, O, D, F]) StoreOption { return option{} }

func WithNotetaker[KS, K comparable, O, D, F any](*Notetaker[KS, K, O, D, F]) StoreOption {
	return option{}
}

// IssuerOption is an option of an Issuer.
type IssuerOption interface{ issuerOption() }

// Issuer issues the permits on one PermitField of a store's entries.
type Issuer[KS, K comparable, O, D, F any] struct{}

func (*Issuer[KS, K, O, D, F]) Issue(source KS, keys []K, value func(F, bool) F, ttl time.Duration, replacing []KS, admit func(K, Entry[O, D]) bool) (*Permit, K, bool) {
	var none K
	return nil, none, false
}

func (*Issuer[KS, K, O, D, F]) IssueEach(sources iter.Seq[KS], keys []K, value func(F, bool) F, ttl time.Duration, replacing []KS, admit func(K, Entry[O, D]) bool) []*Permit {
	return nil
}

// Notetaker writes the notes on one NoteField of a store's entries.
type Notetaker[KS, K comparable, O, D, F any] struct{}

func (*Notetaker[KS, K, O, D, F]) Jot(source KS, keys []K, value F, ttl time.Duration, admit func(K, Entry[O, D]) bool) (K, bool) {
	var none K
	return none, false
}

func (*Notetaker[KS, K, O, D, F]) JotAt(version uint64, source KS, keys []K, value F, ttl time.Duration, admit func(K, Entry[O, D]) bool) (K, bool, error) {
	var none K
	return none, false, nil
}

func (*Notetaker[KS, K, O, D, F]) Discard(KS) {}

// Permit is what Issue issues.
type Permit struct{}

func (*Permit) Surrender() {}

// commit is the state package's own: it writes Derived, and issues for a caller, which only outside it are reported.
func commit[O, D any](e *Entry[O, D], d D, iss *Issuer[string, string, O, D, int]) {
	e.Derived = d
	iss.Issue("a", nil, nil, 0, nil, nil)
}

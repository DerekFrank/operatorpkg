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

// Package fields declares a store's derived fields, which package readers/controller reads, each as its comment says,
// and the Derivers that compute some of them from others. A field marked unread is one UnreadFields reports.
package fields

import "github.com/awslabs/operatorpkg/state"

// Derived are the fields derived about each fleet.
//
// +state:derived:key=string,object=int
type Derived struct {
	// Reconciled is read in a reconcile.
	Reconciled int
	// Woken is read only in a Source's subset.
	Woken int // unread `fields.Derived.Woken is read only as a source: delete it with the Deriver that computes it, since waking on what it's derived from is its store's Source's job, narrowed`
	// Mapped is read only in a Source's mapTo.
	Mapped int // unread `fields.Derived.Mapped is read only as a source`
	// Counted is read only in a WakeSource's count.
	Counted int // unread `fields.Derived.Counted is read only as a source`
	// Input is read only by the Deriver of Output, which a reconcile reads.
	Input  int
	Output int
	// First is read only by the Deriver of Second, through a Subset in a local, which only a Source of another
	// package reads, through a function that returns its Subset.
	First  int // unread `fields.Derived.First is read only by the Derivers of fields.Derived.Second, none of which has a reader`
	Second int // unread `fields.Derived.Second is read only as a source`
	// Looped and Cycled are each read only by the other's Deriver.
	Looped int // unread `fields.Derived.Looped is read only by the Derivers of fields.Derived.Cycled`
	Cycled int // unread `fields.Derived.Cycled is read only by the Derivers of fields.Derived.Looped`
	// Tested is read only in a test.
	Tested int // unread `fields.Derived.Tested is read only in tests`
	// Unread is never read.
	Unread int // unread `fields.Derived.Unread is never read`
	// Helped is read in a helper a reconcile calls.
	Helped int
	// WokenByHelper is read in a helper only a Source's subset calls.
	WokenByHelper int // unread `fields.Derived.WokenByHelper is read only as a source`
	// Wrapped is read in a func passed to Source, which passes it on to the subset a Source takes.
	Wrapped int // unread `fields.Derived.Wrapped is read only as a source`
	// Indexed is read by an index.
	Indexed int
	// Scraped is read by a metrics collector, which nothing in the program calls.
	Scraped int
	// Sorted is read by a func a reconcile passes to a library.
	Sorted int
	// Both is read by a Source's subset and a reconcile.
	Both int
}

// Value is a Subset's value, whose Equal state-gen writes.
//
// +state:equal
type Value int // want Value:"equal"

// Store is the store of the fleets' entries.
var Store *state.Store[string, int, Derived, struct{}]

// ByIndexed indexes the fleets by Indexed.
var ByIndexed = state.IndexOn(func(_ string, e Entry) []int { return []int{e.Derived.Indexed} })

func key(k string, _ int) string { return k }

func count(_ string, n int) state.Count { return state.Count(n) }

// output derives Output from Input.
var output = state.SelfDeriverOf(func(_ string, e Entry) int { return e.Derived.Input }, key, count, Fields.Output)

// second derives Second from First, through a Subset in a local.
func second() {
	inputs := state.SubsetOf(Store.Reader, func(_ string, e Entry) Value { return Value(e.Derived.First) })
	_ = state.DeriverOf[string, int](inputs, key, count, Fields.Second)
}

// The Derivers of Looped and Cycled read each other.
var (
	looped = state.SelfDeriverOf(func(_ string, e Entry) int { return e.Derived.Cycled }, key, count, Fields.Looped)
	cycled = state.SelfDeriverOf(func(_ string, e Entry) int { return e.Derived.Looped }, key, count, Fields.Cycled)
)

// SecondSubset is the Subset of Second, which a Source of another package takes.
func SecondSubset(r state.Reader[string, int, Derived, struct{}]) *state.Subset[string, int, Derived, struct{}, Value] {
	return state.SubsetOf(r, secondOf)
}

func secondOf(_ string, e Entry) Value { return Value(e.Derived.Second) }

// Source is the Source of the subset on makes of each entry.
func Source(r state.Reader[string, int, Derived, struct{}], on func(string, Entry) int) any {
	return sources(r, on)
}

func sources(r state.Reader[string, int, Derived, struct{}], on func(string, Entry) int) any {
	return r.Source(state.SubsetOf(r, func(k string, e Entry) Value { return Value(on(k, e)) }))
}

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

// Package controllers holds a controller that reads stores, derives them, and writes what they hold.
package controllers

import (
	"context"
	"time"

	"github.com/awslabs/operatorpkg/state"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"objects"
)

// Fields are a store's Derived fields: each collection says what bounds it.
type Fields struct {
	Names map[string]int // bounded: names per fleet
	Pods  []string       // want `Fields.Pods is a collection in a store's fields`
	Usage Usage
}

// Usage is nested in Fields, so its collections are a store's fields too.
type Usage struct {
	// bounded: resources
	Resources map[string]int
	Ports     []int // want `Usage.Ports is a collection in a store's fields`
}

// Unrelated is no store's fields.
type Unrelated struct{ Pods []string }

// Counts are a store's Derived fields that one DerivedField each writes a field of.
type Counts struct {
	Active int
	Usage  Usage
}

type FleetEntry = state.Entry[*objects.Fleet, Fields]

type Fleets = state.Store[string, *objects.Fleet, Fields]

type Controller struct {
	fleets *Fleets
	// wakes is a store built WithDerived read only as a source.
	wakes *state.Store[string, string, Counts]
	// read is a store built WithDerived the controller reads.
	read *state.Store[string, string, Counts]
	// held is a store built WithDerived whose holds the controller takes, which read and write it.
	held  *state.Store[string, string, Counts]
	holds *state.Holds[string, string, string, Counts, int]
}

// active is the handle of Counts' Active.
var active state.Field[Counts, int]

// activeHolds is the holdable field active writes.
var activeHolds state.HoldableField[string, string, string, Counts, int]

// byName is an index of stores of Counts.
var byName = state.IndexOn(func(string, state.Entry[string, Counts]) []string { return nil })

// selfDerived is a package-level store built WithDerived, read only as a source.
var selfDerived = state.NewStore[string, string, Counts](state.WithDerived(state.DeriveFromSelf(func(string, state.Entry[string, Counts]) int { return 0 }, nil, nil, active))) // want `selfDerived is read only as a source`

// Derive derives stores from the fleets.
func (c *Controller) Derive() {
	df := state.DerivedFieldOf[string, string](state.EntrySubset(c.fleets.Reader), nil, nil, active)
	c.wakes = state.NewStore[string, string, Counts](state.WithDerived(df)) // want `wakes is read only as a source`
	c.read = state.NewStore[string, string, Counts](state.WithDerived(state.DerivedFieldOf[string, string](state.EntrySubset(c.fleets.Reader), nil, nil, active)))
	c.held = state.NewStore[string, string, Counts](state.WithDerived(df))
	c.holds = activeHolds.Holds(c.held)
	indexed := state.NewStore[string, string, Counts](state.WithIndex(byName), state.WithDerived(df))
	for range byName.List(indexed.Reader, "a") {
	}
	plain := state.NewStore[string, string, Counts](state.WithIndex(byName))
	_ = plain.Source(nil)
	_ = c.wakes.Source(nil)
	_ = c.wakes.Source(state.SubsetOf(c.wakes.Reader, func(string, state.Entry[string, Counts]) int { return 0 }))
	_ = c.wakes.Synced()
	_ = state.Requires(c.wakes, selfDerived)
	c.wakes.Close()
	_ = selfDerived.Source(nil)
}

// sources are stores built WithDerived in a composite literal, one read only as a source.
type sources struct {
	only, used *state.Store[string, string, Counts]
}

func newSources(fleets *Fleets) sources {
	df := state.DerivedFieldOf[string, string](state.EntrySubset(fleets.Reader), nil, nil, active)
	return sources{
		only: state.NewStore[string, string, Counts](state.WithDerived(df)), // want `only is read only as a source`
		used: state.NewStore[string, string, Counts](state.WithDerived(df)),
	}
}

func (s sources) read() {
	_, _ = s.used.Get("a")
	_ = s.only.Source(nil)
}

// Reconcile reads what Derive derived.
func (c *Controller) Reconcile() Result {
	_, _ = c.read.Get("a")
	return Result{RequeueAfter: time.Minute} // want `RequeueAfter in a controller that reads stores`
}

// Expire requeues at a deadline, on a line that says so.
func (c *Controller) Expire() Result {
	return Result{RequeueAfter: time.Minute} //statelint:deadline a reservation's TTL
}

// Poll requeues to poll what no store holds, on a line that says so.
func (c *Controller) Poll() Result {
	//statelint:poll an API that may not be installed
	return Result{RequeueAfter: time.Minute}
}

func (c *Controller) Requeue(r *Result) {
	r.RequeueAfter = time.Second // want `RequeueAfter in a controller that reads stores`
}

// Result stands in for reconcile.Result.
type Result struct{ RequeueAfter time.Duration }

// tested is a Contribution with a law test.
type tested int

func (t tested) Update(f int, prev tested) int { return f + int(t-prev) }
func (t tested) Equal(o tested) bool           { return t == o }
func (t tested) Covers(tested) bool            { return t != 0 }

// untested is a Contribution without one.
type untested int // want `untested is a Contribution without a statetest.ExpectContribution test`

func (u untested) Update(f int, prev untested) int { return f + int(u-prev) }
func (u untested) Equal(o untested) bool           { return u == o }
func (u untested) Covers(untested) bool            { return u != 0 }

// generatedSum is a Contribution state-gen generates, which owes no law test: state-gen's golden tests check it.
//
// +state:contribution=sum,into=int
type generatedSum struct{ N int }

// notContribution has an Update of another shape.
type notContribution int

func (notContribution) Update(f int, prev int) int { return f }

// writeEntries writes the objects of entries read without a copy, which are the store's, and of entries read with one,
// which are the caller's.
func writeEntries(ctx context.Context, kubeClient client.Writer, fleets *Fleets, idx *state.Index[string, *objects.Fleet, Fields, string]) {
	copied, _ := fleets.Get("a")
	_ = kubeClient.Patch(ctx, copied.Object, nil)
	shared, _ := fleets.Get("a", client.UnsafeDisableDeepCopy)
	_ = kubeClient.Patch(ctx, shared.Object, nil) // want `shared.Object is the informer cache's object, which a client write overwrites`
	_ = kubeClient.Update(ctx, (shared.Object))   // want `shared.Object is the informer cache's object, which a client write overwrites`
	_ = kubeClient.Create(ctx, shared.Object)     // want `shared.Object is the informer cache's object, which a client write overwrites`
	_ = kubeClient.Delete(ctx, shared.Object)     // want `shared.Object is the informer cache's object, which a client write overwrites`
	_ = kubeClient.Delete(ctx, shared.Object.DeepCopy())
	fleet := shared.Object
	_ = kubeClient.Delete(ctx, fleet) // want `fleet is the informer cache's object, which a client write overwrites`
	_ = fleet.StatusConditions()      // want `fleet is the informer cache's object, which StatusConditions\(\) writes`
	_ = fleet.StatusConditions(true)
	_ = fleet.DeepCopy().StatusConditions()
	_ = copied.Object.StatusConditions()
	for _, e := range fleets.List(client.UnsafeDisableDeepCopy) {
		_ = kubeClient.Patch(ctx, e.Object, nil) // want `e.Object is the informer cache's object, which a client write overwrites`
	}
	for _, e := range fleets.List() {
		_ = kubeClient.Patch(ctx, e.Object, nil)
	}
	for _, e := range idx.List(fleets.Reader, "x", client.UnsafeDisableDeepCopy) {
		_ = e.Object.StatusConditions() // want `e.Object is the informer cache's object, which StatusConditions\(\) writes`
	}
	for _, e := range idx.List(fleets.Reader, "x") {
		_ = e.Object.StatusConditions()
	}
}

// fromParameter writes the object of an entry it's passed, which may be a store's own.
func fromParameter(ctx context.Context, kubeClient client.Writer, e FleetEntry, entries []FleetEntry) {
	_ = kubeClient.Delete(ctx, e.Object) // want `e.Object is the informer cache's object, which a client write overwrites`
	_ = kubeClient.Delete(ctx, e.Object.DeepCopy())
	_ = kubeClient.Delete(ctx, entries[0].Object) // want `entries\[0\].Object is the informer cache's object, which a client write overwrites`
}

// listByField matches a field with a store's List, which panics on it.
func listByField(fleets *Fleets, idx *state.Index[string, *objects.Fleet, Fields, string]) {
	for range fleets.List(client.MatchingFields{"status.providerID": "a"}) { // want `client.MatchingFields in a store's List, which panics on it`
	}
	for range idx.List(fleets.Reader, "a", client.UnsafeDisableDeepCopy, client.MatchingFields{"x": "y"}) { // want `client.MatchingFields in a store's List`
	}
	for range idx.List(fleets.Reader, "a", client.MatchingLabels{"x": "y"}) {
	}
	for range fleets.List(client.MatchingLabels{"a": "b"}, client.UnsafeDisableDeepCopy) {
	}
}

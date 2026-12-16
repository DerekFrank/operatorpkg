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

// Package statetest checks the state primitives' contracts in tests, fakes the informers a store follows, and reads a
// store's keys and Derived fields for a spec's assertions.
package statetest

import (
	"iter"

	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	"github.com/awslabs/operatorpkg/state"
	"github.com/awslabs/operatorpkg/state/internal/gatehook"
	impl "github.com/awslabs/operatorpkg/state/internal/statetest"
)

// TB is the part of testing.TB the checks use, so that they take a *testing.T and Ginkgo's GinkgoT() alike.
type TB = impl.TB

// Contribution is state.Contribution, the constraint ExpectContribution checks.
type Contribution[F, C any] = impl.Contribution[F, C]

// Objects are fake informers, a cache.Informers that a test fills in place of the API server's watches, under a real
// overlay client: a store built over the client's Sources, as NewObjectStore takes them, follows what the test Puts and
// Removes, through the overlay, without an API server. Put, Hold, Remove, Drop and Notify change what an informer
// holds, with or without delivering its event; Get and List read it; Client and Source are the overlay client over the
// informers and its Source of a kind; SetSynced reports that NewUnsyncedObjects' informers have synced.
type Objects = impl.Objects

// NewObjects returns Objects whose informers have synced.
func NewObjects() *Objects { return impl.NewObjects() }

// NewUnsyncedObjects returns Objects whose informers report they haven't synced until SetSynced, as informers before
// their first List do.
func NewUnsyncedObjects() *Objects { return impl.NewUnsyncedObjects() }

// ExpectContribution checks that prev and next keep the laws state.Contribution states, on fields that start as base:
// each is Equal to itself, two that are Equal update the fields alike, the zero contribution adds nothing, the zero
// contribution's Update takes out what Update from zero added for each of prev and next, and next.Update in place of
// prev equals the zero contribution's Update taking prev out, then next.Update from zero. Fields compare semantically,
// so a nil and an empty map are equal, as are equal quantities.
func ExpectContribution[F any, C Contribution[F, C]](t TB, base F, prev, next C) {
	t.Helper()
	impl.ExpectContribution(t, base, prev, next)
}

// ExpectContributionWith checks the laws as ExpectContribution does, comparing fields with equal, for fields that
// equality.Semantic can't compare, such as ones with unexported fields.
func ExpectContributionWith[F any, C Contribution[F, C]](t TB, equal func(a, b F) bool, base F, prev, next C) {
	t.Helper()
	impl.ExpectContributionWith(t, equal, base, prev, next)
}

// Notified follows src, a store's Source or a state.WakeSource, as a controller does, and calls fn with each request it
// enqueues from then on: a store's Source enqueues the key of each change of an entry it follows, and a WakeSource an empty
// request for each change of any of its stores. fn runs on the goroutine that made the change, once the store's lock
// is released, so it must be cheap and never block. The requests src enqueues as it starts aren't passed to fn.
// Notified returns the func that stops it, after which fn is never called.
func Notified(src source.SyncingSource, fn func(reconcile.Request)) (stop func()) {
	return impl.Notified(src, fn)
}

// Keys returns the key of each entry seq yields, in its order. seq is a Reader's List or an Index's: Keys of
// podsByNode.List(pods, name) names the pods bound to the Node.
func Keys[K comparable, O, D, N any](seq iter.Seq2[K, state.Entry[O, D, N]]) []K {
	var keys []K
	for k := range seq {
		keys = append(keys, k)
	}
	return keys
}

// DerivedOf returns the fields derived about key in r, read from its entry: they're shared and never change. They count what counts toward key whether or not the store holds its object yet, as Get returns them with
// false, such as the pods bound to a Node the store hasn't seen yet. A spec asserts on them with it:
//
//	Eventually(func() int { return statetest.DerivedOf(nodes, name).Pods }).Should(Equal(2))
func DerivedOf[K comparable, O, D, N any](r state.Reader[K, O, D, N], key K) D {
	e, _ := r.Get(key)
	return e.Derived
}

// Pending returns the first check of g, in the order they joined, that isn't hydrated: its name, the store's or the
// hook's, and what it says it waits on, which is the name for a store. It returns "", "" once every check is hydrated.
// Unlike g.Hydrated, it doesn't open the gate.
func Pending(g *state.Gate) (name, detail string) { return gatehook.Pending(g) }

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

package controllers

import (
	"context"
	"testing"
	"time"

	"github.com/awslabs/operatorpkg/state"
	"github.com/awslabs/operatorpkg/state/statetest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// A test checks a Contribution's laws.
func TestContribution(t *testing.T) {
	statetest.ExpectContribution(t, 0, tested(1), tested(2))
}

// A test's DerivedField writes one field too, and its keys and values may read what they like.
func TestDerivesOneField(t *testing.T) {
	s := state.NewStore[string, string, int]()
	_ = state.NewStore[string, string, int](state.WithDerived(state.DerivedFieldOf[string, string](state.EntrySubset(s.Reader), nil, nil, func(n *int) *int { return n }))) // want `the field func of state.DerivedFieldOf returns its parameter, the whole Derived`
	sub := state.SubsetOf(s.Reader, func(string, state.Entry[string, int]) int { return 0 })
	state.DerivedFieldOf[string, string](sub, nil, func(k string, _ int) int {
		_, _ = s.Get(k)
		return 0
	}, active)
}

// A test requeues, writes held objects through a client, reserves and drops holds, and derives a store it only
// wakes on, unreported.
func TestUnreported(t *testing.T) {
	var fleets *Fleets
	var kubeClient client.Writer
	shared, _ := fleets.Get("a", client.UnsafeDisableDeepCopy)
	_ = kubeClient.Delete(context.Background(), shared.Object)
	_ = shared.Object.StatusConditions()
	_ = Result{RequeueAfter: time.Second}
	var p *NodePools
	p.ReserveNodes("a", 1, 1)
	wakes := state.NewStore[string, string, Counts](state.WithDerived(state.DerivedFieldOf[string, string](state.EntrySubset(fleets.Reader), nil, nil, active)))
	_ = wakes.Source(nil)
	var h *state.Holds[string, string, string, Counts, int]
	h.Reserve("a", nil, nil, 0, nil, nil)
}

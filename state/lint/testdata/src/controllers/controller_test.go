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

// A test's Deriver's keys and values may read what they like.
func TestDerivesFromStores(t *testing.T) {
	s := state.NewStore[string, string, Counts, struct{}]()
	sub := state.SubsetOf(s.Reader, func(string, state.Entry[string, Counts, struct{}]) zero { return zero{} })
	state.DeriverOf[string, string](sub, nil, func(k string, _ zero) int {
		_, _ = s.Get(k)
		return 0
	}, active)
}

// A test requeues, issues and drops permits, and derives a store it only wakes on, unreported. It writes no held
// object, through a client or StatusConditions(), as no other code does.
func TestUnreported(t *testing.T) {
	var fleets *Fleets
	var kubeClient client.Writer
	shared, _ := fleets.Get("a")
	_ = kubeClient.Delete(context.Background(), shared.Object) // want `shared.Object is the informer cache's object, which a client write overwrites`
	_ = shared.Object.StatusConditions()                       // want `shared.Object is the informer cache's object, which StatusConditions\(\) writes`
	_ = Result{RequeueAfter: time.Second}
	var p *NodePools
	p.IssueNodes("a", 1, 1)
	wakes := state.NewStore[string, string, Counts, struct{}](state.WithDeriver(state.DeriverOf[string, string](fleets.Reader, nil, nil, active)))
	_ = wakes.Source(nil)
	var iss *state.Issuer[string, string, string, Counts, struct{}, int]
	iss.Issue("a", nil, nil, 0, nil, nil)
}

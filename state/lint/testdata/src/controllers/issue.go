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
	"errors"
	"slices"

	"github.com/awslabs/operatorpkg/state"
)

// NodePermit permits one node against a pool's limit.
type NodePermit = *state.Permit

// NodePermits are the NodePermits one IssueNodes issued.
type NodePermits []NodePermit

// Surrender surrenders every permit.
func (r NodePermits) Surrender() {
	for _, c := range r {
		c.Surrender()
	}
}

// NodePools issues permits for nodes against each pool's limit.
type NodePools struct {
	nodes *state.Issuer[string, string, string, Counts, struct{}, int]
}

func one(int, bool) int { return 1 }

// IssueNodes issues permits for up to wanted nodes, within limit.
func (p *NodePools) IssueNodes(name string, limit, wanted int) NodePermits {
	var permits NodePermits
	for range max(0, wanted) {
		permit, _, _ := p.nodes.Issue(name, []string{"pool"}, one, 0, nil, func(string, state.Entry[string, Counts, struct{}]) bool { return limit > 0 })
		if permit == nil {
			break
		}
		permits = append(permits, permit)
	}
	return permits
}

// IssueSome issues permits for up to wanted nodes, and returns whether a refusal was over the pool's replicas.
func (p *NodePools) IssueSome(name string, wanted int) (NodePermits, bool) {
	return p.IssueNodes(name, 10, wanted), false
}

// IssueOne issues a permit for one node, or returns nil.
func (p *NodePools) IssueOne(name string) NodePermit {
	permit, _, _ := p.nodes.Issue(name, []string{"pool"}, one, 0, nil, nil)
	return permit
}

// permitter issues permits for nodes, and surrenders, returns, stores or passes on what it was issued on every path, or doesn't.
type permitter struct {
	pools *NodePools
	kept  NodePermits
	last  NodePermit
	queue []NodePermit
}

// surrendered surrenders the permits on the path that drops them, and stores them on the other.
func (r *permitter) surrendered(fail bool) error {
	permits := r.pools.IssueNodes("a", 3, 2)
	if fail {
		permits.Surrender()
		return errors.New("failed")
	}
	r.kept = permits
	return nil
}

// leaked returns early without surrendering what it was issued.
func (r *permitter) leaked(fail bool) error {
	permits := r.pools.IssueNodes("a", 3, 2) // want `the permits IssueNodes returns are dropped on a path to the return at line 93: surrender them, return them, store them or pass them on, on every path`
	if fail {
		return errors.New("failed")
	}
	return use(permits)
}

// discarded never looks at what it was issued.
func (r *permitter) discarded() {
	r.pools.IssueNodes("a", 3, 2) // want `the permits IssueNodes returns are dropped on a path to the end of the function`
}

// discardedEach never looks at the permits an Issuer's IssueEach issued.
func (r *permitter) discardedEach(names []string) {
	r.pools.nodes.IssueEach(slices.Values(names), []string{"pool"}, one, 0, nil, nil) // want `the permits IssueEach returns are dropped on a path to the end of the function`
}

// discardedPermit drops the permit an Issuer's Issue issued, but for its key, and a permit of a package-level Issuer.
func (r *permitter) discardedPermit() string {
	_, key, _ := r.pools.nodes.Issue("a", []string{"pool"}, one, 0, nil, nil) // want `the permits Issue returns are dropped on a path to the return at line 112`
	activeIssuer.Issue("b", nil, one, 0, nil, nil)                            // want `the permits Issue returns are dropped on a path to the return at line 112`
	return key
}

// keptPermit stores the permit a package-level Issuer issued.
func (r *permitter) keptPermit() {
	r.last, _, _ = activeIssuer.Issue("a", nil, one, 0, nil, nil)
}

// guarded returns early only when it was issued nothing, and stores each permit otherwise.
func (r *permitter) guarded() {
	permits := r.pools.IssueNodes("a", 3, 1)
	if len(permits) == 0 {
		return
	}
	for _, c := range permits {
		r.queue = append(r.queue, c)
	}
}

// counted returns early when it counted none, and stores each permit otherwise.
func (r *permitter) counted(names []string) {
	permits := r.pools.IssueNodes("a", 3, len(names))
	n := len(permits)
	if n <= 0 {
		return
	}
	for i := range names[:n] {
		r.queue = append(r.queue, permits[i])
	}
}

// nilGuard returns early only when the permit is nil.
func (r *permitter) nilGuard() {
	c := r.pools.IssueOne("a")
	if c == nil {
		return
	}
	r.last = c
}

// looped skips a pool over its replicas without surrendering what it was issued for it.
func (r *permitter) looped(names []string) {
	for _, name := range names {
		permits, over := r.pools.IssueSome(name, 1) // want `the permits IssueSome returns are dropped on a path back to the call, in a loop`
		if over {
			continue
		}
		r.kept = append(r.kept, permits...)
	}
}

// loopedSurrendered surrenders what it was issued for a pool it skips.
func (r *permitter) loopedSurrendered(names []string) {
	for _, name := range names {
		permits, over := r.pools.IssueSome(name, 1)
		if over {
			permits.Surrender()
			continue
		}
		r.kept = append(r.kept, permits...)
	}
}

// returned returns what it was issued; deferred surrenders it as it returns.
func (r *permitter) returned() NodePermits { return r.pools.IssueNodes("a", 1, 1) }

func (r *permitter) deferred(fail bool) error {
	permits := r.pools.IssueNodes("a", 1, 1)
	defer permits.Surrender()
	if fail {
		return errors.New("failed")
	}
	return nil
}

// panics drops nothing on the path that panics.
func (r *permitter) panics(fail bool) {
	permits := r.pools.IssueNodes("a", 1, 1)
	if fail {
		panic("failed")
	}
	r.kept = permits
}

func use(NodePermits) error { return nil }

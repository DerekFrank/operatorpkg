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

// Reservation holds one node against a pool's limit.
type Reservation = *state.Hold

// Reservations are the Reservations one ReserveNodes granted.
type Reservations []Reservation

// Release releases every reservation.
func (r Reservations) Release() {
	for _, c := range r {
		c.Release()
	}
}

// NodePools reserves nodes against each pool's limit.
type NodePools struct {
	nodes *state.Holds[string, string, string, Counts, int]
}

func one(int, bool) int { return 1 }

// ReserveNodes reserves up to wanted nodes, within limit.
func (p *NodePools) ReserveNodes(name string, limit, wanted int) Reservations {
	var reservations Reservations
	for range max(0, wanted) {
		hold, _, _ := p.nodes.Reserve(name, []string{"pool"}, one, 0, nil, func(string, state.Entry[string, Counts]) bool { return limit > 0 })
		if hold == nil {
			break
		}
		reservations = append(reservations, hold)
	}
	return reservations
}

// ReserveSome reserves up to wanted nodes, and returns whether a refusal was over the pool's replicas.
func (p *NodePools) ReserveSome(name string, wanted int) (Reservations, bool) {
	return p.ReserveNodes(name, 10, wanted), false
}

// ReserveOne reserves one node, or returns nil.
func (p *NodePools) ReserveOne(name string) Reservation {
	hold, _, _ := p.nodes.Reserve(name, []string{"pool"}, one, 0, nil, nil)
	return hold
}

// reserver reserves nodes, and releases, returns, stores or passes on what it reserved on every path, or doesn't.
type reserver struct {
	pools *NodePools
	held  Reservations
	last  Reservation
	queue []Reservation
}

// released releases the holds on the path that drops them, and stores them on the other.
func (r *reserver) released(fail bool) error {
	reservations := r.pools.ReserveNodes("a", 3, 2)
	if fail {
		reservations.Release()
		return errors.New("failed")
	}
	r.held = reservations
	return nil
}

// leaked returns early without releasing what it reserved.
func (r *reserver) leaked(fail bool) error {
	reservations := r.pools.ReserveNodes("a", 3, 2) // want `the holds ReserveNodes returns are dropped on a path to the return at line 93: release them, return them, store them or pass them on, on every path`
	if fail {
		return errors.New("failed")
	}
	return use(reservations)
}

// discarded never looks at what it reserved.
func (r *reserver) discarded() {
	r.pools.ReserveNodes("a", 3, 2) // want `the holds ReserveNodes returns are dropped on a path to the end of the function`
}

// discardedEach never looks at the holds a Holds' ReserveEach granted.
func (r *reserver) discardedEach(names []string) {
	r.pools.nodes.ReserveEach(slices.Values(names), []string{"pool"}, one, 0, nil, nil) // want `the holds ReserveEach returns are dropped on a path to the end of the function`
}

// discardedHold drops the hold a Holds' Reserve granted, but for its key, and a hold of a store's Holds.
func (r *reserver) discardedHold(store *state.Store[string, string, Counts]) string {
	_, key, _ := r.pools.nodes.Reserve("a", []string{"pool"}, one, 0, nil, nil) // want `the holds Reserve returns are dropped on a path to the return at line 112`
	activeHolds.Holds(store).Reserve("b", nil, one, 0, nil, nil)                // want `the holds Reserve returns are dropped on a path to the return at line 112`
	return key
}

// keptHold stores the hold a store's Holds granted.
func (r *reserver) keptHold(store *state.Store[string, string, Counts]) {
	r.last, _, _ = activeHolds.Holds(store).Reserve("a", nil, one, 0, nil, nil)
}

// guarded returns early only when it reserved nothing, and stores each hold otherwise.
func (r *reserver) guarded() {
	reservations := r.pools.ReserveNodes("a", 3, 1)
	if len(reservations) == 0 {
		return
	}
	for _, c := range reservations {
		r.queue = append(r.queue, c)
	}
}

// counted returns early when it counted none, and stores each hold otherwise.
func (r *reserver) counted(names []string) {
	reservations := r.pools.ReserveNodes("a", 3, len(names))
	n := len(reservations)
	if n <= 0 {
		return
	}
	for i := range names[:n] {
		r.queue = append(r.queue, reservations[i])
	}
}

// nilGuard returns early only when the hold is nil.
func (r *reserver) nilGuard() {
	c := r.pools.ReserveOne("a")
	if c == nil {
		return
	}
	r.last = c
}

// looped skips a pool over its replicas without releasing what it reserved for it.
func (r *reserver) looped(names []string) {
	for _, name := range names {
		reservations, over := r.pools.ReserveSome(name, 1) // want `the holds ReserveSome returns are dropped on a path back to the call, in a loop`
		if over {
			continue
		}
		r.held = append(r.held, reservations...)
	}
}

// loopedReleased releases what it reserved for a pool it skips.
func (r *reserver) loopedReleased(names []string) {
	for _, name := range names {
		reservations, over := r.pools.ReserveSome(name, 1)
		if over {
			reservations.Release()
			continue
		}
		r.held = append(r.held, reservations...)
	}
}

// returned returns what it reserved; deferred releases it as it returns.
func (r *reserver) returned() Reservations { return r.pools.ReserveNodes("a", 1, 1) }

func (r *reserver) deferred(fail bool) error {
	reservations := r.pools.ReserveNodes("a", 1, 1)
	defer reservations.Release()
	if fail {
		return errors.New("failed")
	}
	return nil
}

// panics drops nothing on the path that panics.
func (r *reserver) panics(fail bool) {
	reservations := r.pools.ReserveNodes("a", 1, 1)
	if fail {
		panic("failed")
	}
	r.held = reservations
}

func use(Reservations) error { return nil }

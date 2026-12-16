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

package state

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	ginkgo "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"

	"github.com/awslabs/operatorpkg/state/internal/statetest"
)

const holdLimit = 40

func key(name string) types.NamespacedName { return types.NamespacedName{Name: name} }

// launchUsage is a NodeClaim's usage of a NodePool, which it contributes once it has launched, replacing what's held for
// it: an unlaunched NodeClaim contributes nothing, as a permit field's source does until it counts what its permit
// stood in for.
type launchUsage struct {
	usage
	launched bool
}

func (u launchUsage) Update(f poolUsage, prev launchUsage) poolUsage {
	return u.usage.Update(f, prev.usage)
}

func (u launchUsage) Equal(o launchUsage) bool { return u == o }

func launchUsageOf(_ types.NamespacedName, e nodeClaimEntry) launchUsage {
	cpu := e.Object.Status.Capacity.Cpu().Value()
	if cpu == 0 {
		return launchUsage{}
	}
	return launchUsage{usage: usage{CPU: cpu, Count: 1}, launched: true}
}

// cpu holds n CPU and one count for a NodeClaim, whatever it contributes.
func cpu(n int64) func(launchUsage, bool) launchUsage {
	return func(launchUsage, bool) launchUsage { return launchUsage{usage: usage{CPU: n, Count: 1}} }
}

// wokenUsage is a NodePool's usage, as a Subset's value a Source wakes on.
type wokenUsage poolUsage

func (u wokenUsage) Equal(o wokenUsage) bool { return u == o }

func fitsHold(_ string, e Entry[string, poolFields, poolNotes]) bool {
	return e.Derived.CPU <= holdLimit
}

// newHolds returns a store of NodeClaims, and a Deriver of their launch usage onto a store of NodePools on clk, keyed by
// their NodePool label, which counts each expired hold in expired.
func newHolds(clk *clocktesting.FakeClock, expired *atomic.Int32) (*nodeClaimStore, *pools, *builtField[types.NamespacedName, string, string, poolFields, poolNotes, launchUsage]) {
	nodeClaims := newNodeClaims()
	d := DeriverOf[string, string](nodeClaims.Reader, poolOf, launchUsageOf, usageField)
	s := NewStore[string, string, poolFields, poolNotes](WithClock(clk), WithDeriver(d))
	// The field's state takes the expiry count an Issuer's OnExpire would give it.
	built := d.in(s)
	built.onExpire = func() { expired.Add(1) }
	return nodeClaims, s, built
}

var _ = ginkgo.Describe("Permit", func() {
	var clk *clocktesting.FakeClock
	var expired atomic.Int32
	var nodeClaims *nodeClaimStore
	var s *pools
	var d *builtField[types.NamespacedName, string, string, poolFields, poolNotes, launchUsage]
	ginkgo.BeforeEach(func() {
		clk = clocktesting.NewFakeClock(time.Now())
		expired.Store(0)
		nodeClaims, s, d = newHolds(clk, &expired)
	})
	reserve := func(source string, n int64, replacing ...types.NamespacedName) (*Permit, bool) {
		hold, _, ok := d.issue(key(source), []string{"x"}, cpu(n), time.Minute, replacing, fitsHold)
		return hold, ok
	}

	ginkgo.It("should keep the contribution laws for launch usage", func() {
		statetest.ExpectContribution(ginkgo.GinkgoT(), poolUsage{CPU: 3, Count: 1},
			launchUsage{usage: usage{CPU: 2, Count: 1}, launched: true}, launchUsage{usage: usage{Count: 1}})
	})
	ginkgo.It("should admit up to the limit, counting what's permitted, and say which key refused", func() {
		put(nodeClaims, nodeClaim("a", "x", 1, "16"))
		for i := range 6 {
			_, ok := reserve(fmt.Sprint("h", i), 4)
			Expect(ok).To(BeTrue(), "hold %d of 4 against 24 free", i)
		}
		hold, refused, ok := d.issue(key("h6"), []string{"x"}, cpu(4), time.Minute, nil, fitsHold)
		Expect(ok).To(BeFalse(), "held at the limit")
		Expect(hold).To(BeNil())
		Expect(refused).To(Equal("x"))
		Expect(fields(s, "x")).To(cpuAndCount(40, 7))
	})
	ginkgo.It("should permit nothing for an Issue of no keys, leaving the source's real contribution counted", func() {
		put(nodeClaims, nodeClaim("a", "x", 1, "0"))
		Expect(fields(s, "x")).To(cpuAndCount(0, 0), "an unlaunched NodeClaim contributes nothing")
		hold, _, ok := d.issue(key("a"), nil, cpu(4), 0, nil, fitsHold)
		Expect(ok).To(BeTrue())
		Expect(*hold).To(Equal(Permit{}), "held on no key")
		Expect(fields(s, "x")).To(cpuAndCount(0, 0))
		// A Reserve of no keys ends a hold the source had.
		_, ok = reserve("a", 4)
		Expect(ok).To(BeTrue())
		Expect(fields(s, "x")).To(cpuAndCount(4, 1))
		_, _, ok = d.issue(key("a"), nil, cpu(4), 0, nil, fitsHold)
		Expect(ok).To(BeTrue())
		Expect(fields(s, "x")).To(cpuAndCount(0, 0))
	})
	ginkgo.It("should permit all of a set of keys or none", func() {
		nodeClaims = newNodeClaims()
		df := DeriverOf[string, string](nodeClaims.Reader, poolsOf, launchUsageOf, usageField)
		s = NewStore[string, string, poolFields, poolNotes](WithClock(clk), WithDeriver(df))
		d = df.in(s)
		put(nodeClaims, pooledNodeClaim("a", "y", 1, "38"))
		_, refused, ok := d.issue(key("h"), []string{"x", "y"}, cpu(4), time.Minute, nil, fitsHold)
		Expect(ok).To(BeFalse())
		Expect(refused).To(Equal("y"))
		Expect(fields(s, "x")).To(cpuAndCount(0, 0), "held at x though y refused")
		Expect(fields(s, "y")).To(cpuAndCount(38, 1))

		_, _, ok = d.issue(key("h"), []string{"x", "y", "x"}, cpu(2), time.Minute, nil, fitsHold)
		Expect(ok).To(BeTrue())
		Expect(fields(s, "x")).To(cpuAndCount(2, 1))
		Expect(fields(s, "y")).To(cpuAndCount(40, 2))
		for k, want := range map[string]poolUsage{"x": {}, "y": {CPU: 38, Count: 1}} {
			e, _ := s.Get(k, WithoutPermits())
			Expect(e.Derived.poolUsage).To(Equal(want), "%s without the hold on a set of keys", k)
		}
		// The NodeClaim launches counted at y alone: the field moves off x and onto y's real contribution at once.
		put(nodeClaims, pooledNodeClaim("h", "y", 1, "1"))
		Expect(fields(s, "x")).To(cpuAndCount(0, 0))
		Expect(fields(s, "y")).To(cpuAndCount(39, 2))
	})
	ginkgo.It("should read the fields without what's permitted WithoutPermits, each permitted source by its real record", func() {
		unheld := func(key string) poolUsage {
			e, _ := s.Get(key, WithoutPermits())
			listed := map[string]poolUsage{}
			for k, e := range s.List(WithoutPermits()) {
				listed[k] = e.Derived.poolUsage
			}
			Expect(listed[key]).To(Equal(e.Derived.poolUsage), "List and Get disagree")
			return e.Derived.poolUsage
		}
		put(nodeClaims, nodeClaim("a", "x", 1, "3"))
		_, ok := reserve("h", 4)
		Expect(ok).To(BeTrue())
		Expect(fields(s, "x")).To(cpuAndCount(7, 2))
		Expect(unheld("x")).To(Equal(poolUsage{CPU: 3, Count: 1}), "an absent source's hold")
		// Created, not launched: the hold counts, and the real record, which the read counts, contributes nothing yet.
		put(nodeClaims, nodeClaim("h", "x", 1, "0"))
		Expect(fields(s, "x")).To(cpuAndCount(7, 2))
		Expect(unheld("x")).To(Equal(poolUsage{CPU: 3, Count: 1}), "a held source's real record")
		Expect(fields(s, "x")).To(cpuAndCount(7, 2), "the read changed the store")
		put(nodeClaims, nodeClaim("h", "x", 2, "2"))
		Expect(fields(s, "x")).To(cpuAndCount(5, 2))
		Expect(unheld("x")).To(Equal(poolUsage{CPU: 5, Count: 2}), "once launched, nothing's held")
	})
	ginkgo.It("should wake a Source narrowed to a permitted field when its permitted or its unpermitted value changes, and only then", func() {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		put(nodeClaims, nodeClaim("a", "x", 1, "3"))
		usageQueue, claimsQueue := newQueue(), newQueue()
		Expect(s.Source(SubsetOf(s.Reader, func(_ string, e Entry[string, poolFields, poolNotes]) wokenUsage {
			return wokenUsage(e.Derived.poolUsage)
		})).Start(ctx, usageQueue)).To(Succeed())
		Expect(s.Source(SubsetOf(s.Reader, func(_ string, e Entry[string, poolFields, poolNotes]) volumeSize {
			return volumeSize(e.Derived.Claims)
		})).Start(ctx, claimsQueue)).To(Succeed())
		Expect(drain(usageQueue)).To(Equal([]string{"x"}), "want every key held at Start")
		Expect(drain(claimsQueue)).To(Equal([]string{"x"}), "want every key held at Start")
		unheld := func() poolUsage {
			e, _ := s.Get("x", WithoutPermits())
			return e.Derived.poolUsage
		}

		_, ok := reserve("h", 4)
		Expect(ok).To(BeTrue())
		Expect(fields(s, "x")).To(cpuAndCount(7, 2))
		Expect(unheld()).To(Equal(poolUsage{CPU: 3, Count: 1}))
		Expect(drain(usageQueue)).To(Equal([]string{"x"}), "want a wake for the held value rising")
		// Created, not launched: it contributes nothing, so neither value moves.
		put(nodeClaims, nodeClaim("h", "x", 1, "0"))
		Expect(fields(s, "x")).To(cpuAndCount(7, 2))
		Expect(unheld()).To(Equal(poolUsage{CPU: 3, Count: 1}))
		Expect(drain(usageQueue)).To(BeEmpty(), "want nothing for a source that contributes nothing yet")
		put(nodeClaims, nodeClaim("h", "x", 2, "0"))
		Expect(drain(usageQueue)).To(BeEmpty(), "want nothing for a write that moves neither value")
		// Launched as held: the real record replaces the hold and counts what it held, so only the unheld value moves.
		put(nodeClaims, nodeClaim("h", "x", 3, "4"))
		Expect(fields(s, "x")).To(cpuAndCount(7, 2))
		Expect(unheld()).To(Equal(poolUsage{CPU: 7, Count: 2}))
		Expect(drain(usageQueue)).To(Equal([]string{"x"}), "want a wake for the covering record, which the unheld value counts")
		Expect(drain(claimsQueue)).To(BeEmpty(), "want nothing for a Source narrowed to a field none of this moved")
	})
	ginkgo.It("should move the field from the permit to the real record that replaces it in one commit", func() {
		var mu sync.Mutex
		var seen []poolUsage
		s.subscribe(func(c entryChange[string, string, poolFields, poolNotes]) {
			mu.Lock()
			defer mu.Unlock()
			// A change of the fields without holds alone, as each write before launch is, moves nothing counted.
			if !c.Existed || c.Old.Derived.poolUsage != c.New.Derived.poolUsage {
				seen = append(seen, c.New.Derived.poolUsage)
			}
		})
		_, ok := reserve("a", 4)
		Expect(ok).To(BeTrue())
		// Created, not launched: the real record contributes nothing, and the hold stays counted however it changes.
		put(nodeClaims, nodeClaim("a", "x", 1, "0"))
		Expect(fields(s, "x")).To(cpuAndCount(4, 1), "before launch")
		put(nodeClaims, nodeClaim("a", "x", 2, "0"))
		Expect(fields(s, "x")).To(cpuAndCount(4, 1), "after an update before launch")
		put(nodeClaims, nodeClaim("a", "x", 3, "2"))
		Expect(fields(s, "x")).To(cpuAndCount(2, 1), "after launch")
		mu.Lock()
		defer mu.Unlock()
		Expect(seen).To(Equal([]poolUsage{{CPU: 4, Count: 1}, {CPU: 2, Count: 1}}), "the field counted the NodeClaim twice or not at all")
	})
	ginkgo.It("should count the real record once it replaces a permit, and stop counting it when it goes", func() {
		_, ok := reserve("a", 4)
		Expect(ok).To(BeTrue())
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		put(nodeClaims, nodeClaim("a", "x", 2, "3"))
		Expect(fields(s, "x")).To(cpuAndCount(3, 1), "after the real record changed")
		remove(nodeClaims, types.NamespacedName{Name: "a"})
		Expect(fields(s, "x")).To(cpuAndCount(0, 0))
		clk.Step(time.Hour)
		Expect(expired.Load()).To(BeZero(), "a replaced hold expired")
	})
	ginkgo.It("should permit for the first object that appears for a source that doesn't exist yet, and end once it goes", func() {
		_, ok := reserve("a", 4)
		Expect(ok).To(BeTrue())
		put(nodeClaims, nodeClaim("a", "x", 1, "0"))
		Expect(fields(s, "x")).To(cpuAndCount(4, 1), "the hold ended once its object appeared")
		remove(nodeClaims, types.NamespacedName{Name: "a"})
		Expect(fields(s, "x")).To(cpuAndCount(0, 0), "the hold outlived its object")
		Expect(clk.HasWaiters()).To(BeFalse(), "kept a timer once the hold ended")

		_, ok = reserve("b", 4)
		Expect(ok).To(BeTrue())
		put(nodeClaims, nodeClaim("b", "x", 1, "0"))
		replaced := nodeClaim("b", "x", 2, "0")
		replaced.UID = "b-2"
		put(nodeClaims, replaced)
		Expect(fields(s, "x")).To(cpuAndCount(0, 0), "the hold outlived the object it bound to, replaced by another UID")
	})
	ginkgo.It("should end a permit for a source that exists once another UID replaces it, or it goes", func() {
		put(nodeClaims, nodeClaim("a", "x", 1, "0"))
		_, ok := reserve("a", 4)
		Expect(ok).To(BeTrue())
		put(nodeClaims, nodeClaim("a", "x", 2, "0"))
		Expect(fields(s, "x")).To(cpuAndCount(4, 1), "the hold ended with an update of its object")
		replaced := nodeClaim("a", "x", 3, "0")
		replaced.UID = "a-2"
		put(nodeClaims, replaced)
		Expect(fields(s, "x")).To(cpuAndCount(0, 0), "the hold outlived its object, replaced by another UID")

		put(nodeClaims, nodeClaim("b", "x", 1, "0"))
		_, ok = reserve("b", 4)
		Expect(ok).To(BeTrue())
		remove(nodeClaims, types.NamespacedName{Name: "b"})
		Expect(fields(s, "x")).To(cpuAndCount(0, 0), "the hold outlived its object")
		Expect(clk.HasWaiters()).To(BeFalse(), "kept a timer once the holds ended")
	})
	ginkgo.It("should end a permit on a target entry once its object goes, and the permit once it permits no key", func() {
		s.Feed("x", "pool-x")
		_, ok := reserve("a", 4)
		Expect(ok).To(BeTrue())
		s.Feed("x", "")
		Expect(fields(s, "x")).To(cpuAndCount(0, 0), "the hold outlived its target")
		Expect(clk.HasWaiters()).To(BeFalse(), "kept a timer once the hold ended")

		nodeClaims = newNodeClaims()
		df := DeriverOf[string, string](nodeClaims.Reader, poolsOf, launchUsageOf, usageField)
		s = NewStore[string, string, poolFields, poolNotes](WithClock(clk), WithDeriver(df))
		d = df.in(s)
		s.Feed("x", "pool-x")
		s.Feed("y", "pool-y")
		hold, _, ok := d.issue(key("h"), []string{"x", "y"}, cpu(4), time.Minute, nil, fitsHold)
		Expect(ok).To(BeTrue())
		s.Feed("x", "")
		Expect(fields(s, "x")).To(cpuAndCount(0, 0), "held on a target that went")
		Expect(fields(s, "y")).To(cpuAndCount(4, 1), "ended the hold on a target that stayed")
		hold.Surrender()
		Expect(fields(s, "y")).To(cpuAndCount(0, 0))
	})
	ginkgo.It("should surrender once, back to the real record", func() {
		put(nodeClaims, nodeClaim("a", "x", 1, "0"))
		hold, ok := reserve("a", 4)
		Expect(ok).To(BeTrue())
		Expect(fields(s, "x")).To(cpuAndCount(4, 1))
		hold.Surrender()
		Expect(fields(s, "x")).To(cpuAndCount(0, 0), "after Release")
		hold.Surrender()
		Expect(fields(s, "x")).To(cpuAndCount(0, 0), "after a second Release")
		(&Permit{}).Surrender()
		(*Permit)(nil).Surrender()
		Expect(clk.HasWaiters()).To(BeFalse(), "kept a timer once no hold can expire")
	})
	ginkgo.It("should expire at its TTL without a read, count the expiry, and notify the target's subscribers", func() {
		counted := make(chan int64, 10)
		// A change of the fields without holds alone, as the unlaunched NodeClaim's creation is, moves no CPU counted.
		s.subscribe(func(c entryChange[string, string, poolFields, poolNotes]) {
			if !c.Existed || c.Old.Derived.CPU != c.New.Derived.CPU {
				counted <- c.New.Derived.CPU
			}
		})
		// One for a NodeClaim that never appears, and one for a NodeClaim that's created and never launches.
		_, ok := reserve("never-created", 20)
		Expect(ok).To(BeTrue())
		Expect(counted).To(Receive(Equal(int64(20))))
		clk.Step(time.Second)
		_, ok = reserve("unlaunched", 20)
		Expect(ok).To(BeTrue())
		Expect(counted).To(Receive(Equal(int64(40))))
		put(nodeClaims, nodeClaim("unlaunched", "x", 1, "0"))
		_, ok = reserve("over", 1)
		Expect(ok).To(BeFalse(), "held at the limit")

		clk.Step(time.Minute - time.Second - time.Nanosecond)
		Expect(fields(s, "x").CPU).To(Equal(int64(40)), "expired before its TTL")
		clk.Step(time.Nanosecond)
		Expect(counted).To(Receive(Equal(int64(20))), "subscribers told of the expiry")
		Expect(fields(s, "x")).To(cpuAndCount(20, 1))
		// The timer re-arms at the next deadline on a goroutine once it fired, and a step before it waits fires nothing.
		Eventually(clk.HasWaiters).Should(BeTrue(), "re-armed the timer for the next hold")
		clk.Step(time.Second)
		Eventually(func() poolFields { return fields(s, "x") }).Should(cpuAndCount(0, 0), "the real record, which contributes nothing, after the hold over it expired")
		Expect(expired.Load()).To(Equal(int32(2)))
		Eventually(clk.HasWaiters).Should(BeFalse(), "kept a timer once no hold can expire")
	})
	ginkgo.It("should replace a source's own permit, all or none", func() {
		put(nodeClaims, nodeClaim("a", "x", 1, "16"))
		first, ok := reserve("h", 4)
		Expect(ok).To(BeTrue())
		Expect(fields(s, "x")).To(cpuAndCount(20, 2))
		second, ok := reserve("h", 10)
		Expect(ok).To(BeTrue())
		Expect(fields(s, "x")).To(cpuAndCount(26, 2), "the second hold counted with the first")
		_, ok = reserve("h", 30)
		Expect(ok).To(BeFalse(), "replaced a hold with one over the limit")
		Expect(fields(s, "x")).To(cpuAndCount(26, 2), "a refused replacement changed the hold")
		_, ok = reserve("h", 24)
		Expect(ok).To(BeTrue(), "refused a replacement within the limit with the hold it replaces taken out")
		first.Surrender()
		second.Surrender()
		Expect(fields(s, "x")).To(cpuAndCount(40, 2), "a replaced hold's Release ended the hold that replaced it")
		clk.Step(time.Minute)
		Expect(fields(s, "x")).To(cpuAndCount(16, 1))
		Expect(expired.Load()).To(Equal(int32(1)), "replaced holds expired")
	})
	ginkgo.It("should permit nothing for a source already counted, and end a permit it had", func() {
		put(nodeClaims, nodeClaim("a", "x", 1, "16"))
		var real launchUsage
		var exists bool
		hold, _, ok := d.issue(key("a"), []string{"x"}, func(r launchUsage, e bool) launchUsage {
			real, exists = r, e
			return r
		}, time.Minute, nil, func(string, Entry[string, poolFields, poolNotes]) bool { return false })
		Expect(ok).To(BeTrue(), "refused a source counted already")
		Expect(exists).To(BeTrue())
		Expect(real).To(Equal(launchUsage{usage: usage{CPU: 16, Count: 1}, launched: true}))
		Expect(hold).ToNot(BeNil())
		hold.Surrender()
		Expect(fields(s, "x")).To(cpuAndCount(16, 1))
		Expect(clk.HasWaiters()).To(BeFalse(), "armed a timer for a source counted already")

		put(nodeClaims, nodeClaim("b", "x", 1, "0"))
		_, ok = reserve("b", 4)
		Expect(ok).To(BeTrue())
		put(nodeClaims, nodeClaim("b", "x", 2, "2"))
		Expect(fields(s, "x")).To(cpuAndCount(18, 2))
		_, ok = reserve("b", 2)
		Expect(ok).To(BeTrue())
		Expect(fields(s, "x")).To(cpuAndCount(18, 2), "held over a counted source")
	})
	ginkgo.It("should admit against what the sources it replaces count, once each", func() {
		put(nodeClaims, nodeClaim("a", "x", 1, "30"))
		put(nodeClaims, nodeClaim("b", "y", 1, "10"))
		_, ok := reserve("h", 20)
		Expect(ok).To(BeFalse(), "held 20 against 30 of 40 counted")
		// b counts toward another key, and a named twice is credited once.
		_, ok = reserve("h", 40, key("a"), key("a"), key("b"))
		Expect(ok).To(BeTrue())
		_, ok = reserve("i", 1, key("a"), key("a"))
		Expect(ok).To(BeFalse(), "held over the limit")
		Expect(fields(s, "x")).To(cpuAndCount(70, 2), "the credit changed the fields")
	})
	ginkgo.It("should end every permit and grant nothing once the Deriver is removed", func() {
		put(nodeClaims, nodeClaim("a", "x", 1, "0"))
		_, ok := reserve("b", 4)
		Expect(ok).To(BeTrue())
		_, ok = reserve("a", 8)
		Expect(ok).To(BeTrue())
		d.Remove()
		Expect(fields(s, "x")).To(cpuAndCount(0, 0), "fields once the Deriver is removed")
		_, exists := s.Get("x")
		Expect(exists).To(BeFalse(), "x is held once nothing contributes")
		Expect(clk.HasWaiters()).To(BeFalse(), "kept a timer once the Deriver is removed")
		_, ok = reserve("c", 4)
		Expect(ok).To(BeFalse(), "held against a removed Deriver")
		put(nodeClaims, nodeClaim("b", "x", 1, "4"))
		Expect(fields(s, "x")).To(cpuAndCount(0, 0), "a removed Deriver counted a new source")
	})
	ginkgo.It("should never expire a permit once the Deriver stops", func() {
		_, ok := reserve("a", 4)
		Expect(ok).To(BeTrue())
		d.stop()
		Expect(clk.HasWaiters()).To(BeFalse(), "kept a timer once the Deriver stopped")
		_, ok = reserve("b", 4)
		Expect(ok).To(BeTrue())
		Expect(clk.HasWaiters()).To(BeFalse(), "armed a timer after the Deriver stopped")
		clk.Step(time.Hour)
		Expect(fields(s, "x")).To(cpuAndCount(8, 2))
		Expect(expired.Load()).To(BeZero())
	})
	ginkgo.It("should never expire a permit issued without a positive TTL, which only its real record or Surrender ends", func() {
		for _, ttl := range []time.Duration{0, -time.Minute} {
			_, _, ok := d.issue(key(fmt.Sprint("launched", ttl)), []string{"x"}, cpu(4), ttl, nil, fitsHold)
			Expect(ok).To(BeTrue())
		}
		released, _, ok := d.issue(key("released"), []string{"x"}, cpu(4), 0, nil, fitsHold)
		Expect(ok).To(BeTrue())
		Expect(clk.HasWaiters()).To(BeFalse(), "armed a timer for a hold that never expires")
		clk.Step(24 * time.Hour)
		Expect(fields(s, "x")).To(cpuAndCount(12, 3), "a hold that never expires expired")
		Expect(expired.Load()).To(BeZero())

		put(nodeClaims, nodeClaim("launched0s", "x", 1, "1"))
		put(nodeClaims, nodeClaim("launched-1m0s", "x", 1, "1"))
		Expect(fields(s, "x")).To(cpuAndCount(6, 3), "after the real records replaced their holds")
		released.Surrender()
		Expect(fields(s, "x")).To(cpuAndCount(2, 2), "after Release")
	})
	ginkgo.It("should only move the expiry of a permit issued again as it is, writing and notifying nothing", func() {
		first, ok := reserve("a", 4)
		Expect(ok).To(BeTrue())
		var notified atomic.Int32
		s.subscribe(func(entryChange[string, string, poolFields, poolNotes]) { notified.Add(1) })
		clk.Step(50 * time.Second)
		again, ok := reserve("a", 4)
		Expect(ok).To(BeTrue())
		Expect(notified.Load()).To(BeZero(), "notified of a hold reserved again as it is")
		Expect(fields(s, "x")).To(cpuAndCount(4, 1))
		Expect(clk.Waiters()).To(Equal(1), "armed a timer per Reserve")

		first.Surrender()
		Expect(fields(s, "x")).To(cpuAndCount(4, 1), "released by the hold it replaced")
		clk.Step(20 * time.Second)
		Expect(fields(s, "x")).To(cpuAndCount(4, 1), "expired at the first Reserve's TTL")
		Eventually(clk.HasWaiters).Should(BeTrue())
		clk.Step(40 * time.Second)
		Eventually(func() poolFields { return fields(s, "x") }).Should(cpuAndCount(0, 0), "outlived the second Reserve's TTL")
		Expect(expired.Load()).To(Equal(int32(1)))
		again.Surrender()
		Expect(notified.Load()).To(Equal(int32(1)), "notified of anything but the expiry")
	})
	ginkgo.It("should arm one timer at the earliest expiry", func() {
		first, _ := reserve("a", 1)
		clk.Step(time.Second)
		second, _ := reserve("b", 1)
		Expect(clk.Waiters()).To(Equal(1), "armed a timer per hold")
		first.Surrender()
		Expect(clk.HasWaiters()).To(BeTrue(), "stopped the timer while a hold can expire")
		second.Surrender()
		Expect(clk.HasWaiters()).To(BeFalse(), "kept a timer once no hold can expire")
	})
	ginkgo.It("should admit each of several sources in turn with the permits issued before it counted", func() {
		put(nodeClaims, nodeClaim("a", "x", 1, "16"))
		var seen []int64
		var holds []*Permit
		for _, source := range []types.NamespacedName{key("h0"), key("h1"), key("h2"), key("h3")} {
			hold, _, ok := d.issue(source, []string{"x"}, cpu(10), time.Minute, nil, func(k string, e Entry[string, poolFields, poolNotes]) bool {
				seen = append(seen, e.Derived.CPU)
				return fitsHold(k, e)
			})
			if !ok {
				break
			}
			holds = append(holds, hold)
		}
		Expect(holds).To(HaveLen(2))
		Expect(seen).To(Equal([]int64{26, 36, 46}), "admit didn't see the holds granted before it")
		Expect(fields(s, "x")).To(cpuAndCount(36, 3))
	})
	// Reservers race without serializing, each creating its NodeClaim and launching it after it holds, and what's
	// counted never exceeds the limit: a hold counts the NodeClaim until its real record replaces it, never both.
	ginkgo.It("should never exceed the limit under concurrency", func() {
		var mu sync.Mutex
		var violations []string
		s.subscribe(func(c entryChange[string, string, poolFields, poolNotes]) {
			if f := c.New.Derived; f.CPU > holdLimit {
				mu.Lock()
				defer mu.Unlock()
				violations = append(violations, fmt.Sprintf("%d counted, over %d", f.CPU, holdLimit))
			}
		})
		var wg sync.WaitGroup
		for w := range 32 {
			wg.Go(func() {
				for i := range 100 {
					name := fmt.Sprintf("%d-%d", w, i)
					hold, ok := reserve(name, 4)
					if !ok {
						continue
					}
					if i%5 == 0 {
						hold.Surrender()
						continue
					}
					put(nodeClaims, nodeClaim(name, "x", 1, "0"))
					put(nodeClaims, nodeClaim(name, "x", 2, "3"))
					remove(nodeClaims, types.NamespacedName{Name: name})
				}
			})
		}
		wg.Wait()
		mu.Lock()
		defer mu.Unlock()
		Expect(violations).To(BeEmpty())
		Expect(fields(s, "x")).To(cpuAndCount(0, 0), "fields after every NodeClaim went away")
		Expect(clk.HasWaiters()).To(BeFalse(), "a hold outlived its NodeClaim")
		e, _ := s.Get("x")
		Expect(e.unheld).To(BeNil(), "kept the fields without holds apart once nothing's held")
	})
	ginkgo.It("should keep the fields without permits as the real records alone count them, under concurrency", func() {
		admitAll := func(string, Entry[string, poolFields, poolNotes]) bool { return true }
		var wg sync.WaitGroup
		for w := range 16 {
			wg.Go(func() {
				for i := range 60 {
					name := fmt.Sprintf("%d-%d", w, i)
					hold, _, ok := d.issue(key(name), []string{"x"}, cpu(2), time.Minute, nil, admitAll)
					Expect(ok).To(BeTrue())
					switch i % 4 {
					case 0:
						hold.Surrender()
					case 1:
						put(nodeClaims, nodeClaim(name, "x", 1, "0"))
					case 2:
						put(nodeClaims, nodeClaim(name, "x", 1, "0"))
						put(nodeClaims, nodeClaim(name, "x", 2, "1"))
					case 3:
						put(nodeClaims, nodeClaim(name, "x", 1, "0"))
						remove(nodeClaims, types.NamespacedName{Name: name})
					}
				}
			})
		}
		wg.Wait()
		var real poolUsage
		for k, e := range nodeClaims.List() {
			real = launchUsageOf(k, e).Update(real, launchUsage{})
		}
		Expect(real).To(Equal(poolUsage{CPU: 16 * 15, Count: 16 * 15}), "the launched NodeClaims left")
		e, _ := s.Get("x", WithoutPermits())
		Expect(e.Derived.poolUsage).To(Equal(real), "the fields without holds against a recount of the real records")
		// Each unlaunched NodeClaim is still held for 2 CPU, its real record contributing nothing.
		Expect(fields(s, "x")).To(cpuAndCount(16*15+16*15*2, 16*30))
	})
})

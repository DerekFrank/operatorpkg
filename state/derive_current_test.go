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
	ginkgo "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/types"
)

func pooled(s *pools) map[string]poolFields {
	got := map[string]poolFields{}
	for k, e := range s.List() {
		got[k] = e.Derived
	}
	return got
}

// during returns a contribution of usageOf that runs the write once, the first time it computes a contribution after
// arm, between the apply's read of the source and its commit, as a write another goroutine stores meanwhile would.
func during[K comparable, E any](of func(K, E) usage) (contribution func(K, E) usage, arm func(write func())) {
	var pending func()
	contribution = func(k K, e E) usage {
		if write := pending; write != nil {
			pending = nil
			write()
		}
		return of(k, e)
	}
	return contribution, func(write func()) { pending = write }
}

var _ = ginkgo.Describe("DerivedField commit-if-current", func() {
	newInterleaved := func() (*nodeClaimStore, *pools, func(write func())) {
		nodeClaims := newNodeClaims()
		contribution, arm := during(usageOf)
		return nodeClaims, newPools(WithDerived(DerivedFieldOf[string, string](EntrySubset(nodeClaims.Reader), poolOf, contribution, usageField))), arm
	}
	ginkgo.It("should not commit a recompute from an entry the source has replaced", func() {
		nodeClaims, s, arm := newInterleaved()
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		arm(func() { put(nodeClaims, nodeClaim("a", "y", 3, "4")) })
		put(nodeClaims, nodeClaim("a", "x", 2, "3"))
		Expect(pooled(s)).To(Equal(map[string]poolFields{"y": {poolUsage: poolUsage{CPU: 4, Count: 1}}}),
			"committed the recompute from the replaced entry")
	})
	ginkgo.It("should not commit a recompute from before the source's removal", func() {
		nodeClaims, s, arm := newInterleaved()
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		arm(func() { remove(nodeClaims, types.NamespacedName{Name: "a"}) })
		put(nodeClaims, nodeClaim("a", "x", 2, "3"))
		Expect(pooled(s)).To(BeEmpty(), "committed the recompute from the removed entry")
	})
	ginkgo.It("should apply a key that drops and reappears in a derived store, and refuse a recompute from before it dropped", func() {
		nodeClaims, pools, _ := newStores()
		contribution, arm := during(func(_ string, e Entry[string, poolFields]) usage {
			return usage{CPU: e.Derived.CPU, Count: 1}
		})
		totals := newPools(WithDerived(DerivedFieldOf[string, string](EntrySubset(pools.Reader), func(string, Entry[string, poolFields]) string { return "all" },
			contribution, usageField)))
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		arm(func() {
			remove(nodeClaims, types.NamespacedName{Name: "a"})
			_, ok := pools.Get("x")
			Expect(ok).To(BeFalse(), "x once nothing contributes to it")
			put(nodeClaims, nodeClaim("b", "x", 3, "5"))
		})
		put(nodeClaims, nodeClaim("a", "x", 2, "3"))
		Expect(pooled(totals)).To(Equal(map[string]poolFields{"all": {poolUsage: poolUsage{CPU: 5, Count: 1}}}),
			"the totals once x reappears, want its new entry, not the recompute from before it dropped")
	})
})

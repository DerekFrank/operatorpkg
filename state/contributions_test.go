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

	"github.com/awslabs/operatorpkg/state/internal/statetest"
)

var _ = ginkgo.Describe("Contributions", func() {
	ginkgo.It("should keep the laws for a Sum of integers", func() {
		for _, base := range []int{0, 3, -2} {
			statetest.ExpectContribution(ginkgo.GinkgoT(), base, Sum[int]{N: 1}, Sum[int]{N: 1})
			statetest.ExpectContribution(ginkgo.GinkgoT(), base, Sum[int]{N: 1}, Sum[int]{})
			statetest.ExpectContribution(ginkgo.GinkgoT(), base, Sum[int]{N: 2}, Sum[int]{N: 5})
		}
		Expect(Sum[int]{N: 1}.Covers(Sum[int]{N: 3})).To(BeTrue(), "a sum that counts covers a hold")
		Expect(Sum[int]{N: -1}.Covers(Sum[int]{N: 1})).To(BeTrue(), "a sum that counts covers a hold")
		Expect(Sum[int]{}.Covers(Sum[int]{N: 1})).To(BeFalse(), "a zero sum covered a hold")
	})
	ginkgo.It("should keep the laws for a Sum of floats", func() {
		for _, base := range []float64{0, 1.5, -2} {
			statetest.ExpectContribution(ginkgo.GinkgoT(), base, Sum[float64]{N: 0.5}, Sum[float64]{N: 2})
			statetest.ExpectContribution(ginkgo.GinkgoT(), base, Sum[float64]{N: 1}, Sum[float64]{})
		}
		Expect(Sum[float64]{N: 0.5}.Covers(Sum[float64]{N: 2})).To(BeTrue(), "a sum that adds covers a hold")
		Expect(Sum[float64]{}.Covers(Sum[float64]{N: 2})).To(BeFalse(), "a zero sum covered a hold")
	})
	ginkgo.It("should keep the laws for a Value from a field no other source sets", func() {
		statetest.ExpectContribution(ginkgo.GinkgoT(), "", Value[string]{V: "a"}, Value[string]{V: "b"})
		statetest.ExpectContribution(ginkgo.GinkgoT(), []string(nil), Value[[]string]{V: []string{"a"}}, Value[[]string]{V: nil})
		Expect(Value[string]{V: "a"}.Covers(Value[string]{V: "b"})).To(BeTrue(), "a value that isn't zero covers a hold")
		Expect(Value[string]{}.Covers(Value[string]{V: "b"})).To(BeFalse(), "the zero value covered a hold")
		Expect(Value[[]string]{V: []string{}}.Covers(Value[[]string]{})).To(BeTrue(), "an empty slice isn't the zero slice")
		Expect(Value[[]string]{}.Covers(Value[[]string]{V: []string{"a"}})).To(BeFalse(), "the zero value covered a hold")
	})
	ginkgo.It("should write only the field its DerivedField names", func() {
		nodeClaims := newNodeClaims()
		s := newPools(WithDerived(DerivedFieldOf[string, string](EntrySubset(nodeClaims.Reader), poolOf, func(types.NamespacedName, nodeClaimEntry) Sum[int] { return Sum[int]{N: 1} },
			poolHandles.Claims)),
			WithDerived(DerivedFieldOf[string, string](EntrySubset(nodeClaims.Reader), poolOf, func(k types.NamespacedName, e nodeClaimEntry) Sum[int] { return Sum[int]{N: int(usageOf(k, e).CPU)} },
				poolHandles.Reserved)))
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		put(nodeClaims, nodeClaim("b", "x", 1, "4"))
		Expect(fields(s, "x")).To(Equal(poolFields{Claims: 2, Reserved: 6}))
		remove(nodeClaims, types.NamespacedName{Name: "a"})
		Expect(fields(s, "x")).To(Equal(poolFields{Claims: 1, Reserved: 4}))
	})
	// A Value keeps the laws one contribution at a time, yet folds two sources into one key wrong: the first to leave
	// zeroes what the other still contributes. A many-to-one fold is a Sum or a contribution of its own.
	ginkgo.It("should break with two contributors to one key", func() {
		nodeClaims := newNodeClaims()
		s := NewStore[string, string, linked](WithDerived(DerivedFieldOf[string, string](EntrySubset(nodeClaims.Reader), poolOf,
			func(k types.NamespacedName, _ nodeClaimEntry) Value[string] { return Value[string]{V: k.Name} }, linkedField)))
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		put(nodeClaims, nodeClaim("b", "x", 1, "2"))
		Expect(fields(s, "x").Node).To(Equal("b"), "the last to contribute overwrote the first")
		remove(nodeClaims, types.NamespacedName{Name: "b"})
		e, ok := s.Get("x")
		Expect(ok).To(BeTrue(), "a still contributes to x")
		Expect(e.Derived.Node).To(BeEmpty(), "b's removal zeroed the field a still contributes \"a\" to")
	})
	ginkgo.It("should keep the laws for the specs' contributions", func() {
		statetest.ExpectContribution(ginkgo.GinkgoT(), poolUsage{CPU: 3, Count: 1}, usage{CPU: 2, Count: 1}, usage{CPU: 8, Count: 1})
		statetest.ExpectContribution(ginkgo.GinkgoT(), int64(5), poolCPU(2), poolCPU(7))
	})
})

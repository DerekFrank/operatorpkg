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

// driftedBackoff is a DerivedField of each NodePool's own back-off, level 1 for one whose object is "drifted".
func driftedBackoff() *DerivedField[string, string, string, poolFields, backoff] {
	return DeriveFromSelf(func(_ string, e Entry[string, poolFields]) Object[string] { return Object[string]{Object: e.Object} },
		func(k string, _ Object[string]) string { return k },
		func(_ string, o Object[string]) backoff {
			if o.Object == "drifted" {
				return backoff{Level: 1}
			}
			return backoff{}
		}, func(f *poolFields) *backoff { return &f.Backoff })
}

var _ = ginkgo.Describe("Holds", func() {
	admitAll := func(string, Entry[string, poolFields]) bool { return true }
	ginkgo.It("should hold on the field the store's DerivedField writes, as provisional contributions of its sources", func() {
		s := newPools(WithDerived(driftedBackoff()))
		h := backoffField.Holds(s)
		s.Feed("x", "drifted")
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 1}), "the real contribution")
		_, _, ok := h.Reserve("x", []string{"x"}, func(real backoff, exists bool) backoff {
			Expect(exists).To(BeTrue())
			return backoff{Level: real.Level + 1}
		}, 0, nil, admitAll)
		Expect(ok).To(BeTrue())
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 2}), "the hold, in place of the real contribution")
		h.Release("x")
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 1}), "the real contribution, once released")
	})
	ginkgo.It("should hold a field no DerivedField writes as held-only, bound to the object Set sees", func() {
		s := newPools()
		h := backoffField.Holds(s)
		s.Feed("x", "pool x")
		_, ok := h.Set("x", []string{"x"}, backoff{Level: 3}, 0, admitAll)
		Expect(ok).To(BeTrue())
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 3}))
		s.Feed("x", "pool x, renamed")
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 3}), "a change of the object keeps what's Set")
	})
	ginkgo.It("should end every hold on Remove, and grant none after", func() {
		s := newPools(WithDerived(driftedBackoff()))
		h := backoffField.Holds(s)
		s.Feed("x", "drifted")
		s.Feed("y", "pool y")
		for _, k := range []string{"x", "y"} {
			_, ok := h.Set(k, []string{k}, backoff{Level: 5}, 0, admitAll)
			Expect(ok).To(BeTrue())
		}
		h.Remove()
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 1}), "x's real contribution")
		Expect(fields(s, "y").Backoff).To(Equal(backoff{}), "y, which contributes nothing")
		_, ok := h.Set("y", []string{"y"}, backoff{Level: 5}, 0, admitAll)
		Expect(ok).To(BeFalse(), "a Set once removed")
		Expect(fields(s, "y").Backoff).To(Equal(backoff{}))
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 1}), "the DerivedField still writes its real contributions")
		s.Feed("x", "pool x")
		Expect(fields(s, "x").Backoff).To(Equal(backoff{}))
	})
	ginkgo.It("should panic on a second Holds of a field in one store, and not of the field in another", func() {
		s := newPools()
		backoffField.Holds(s)
		Expect(func() { backoffField.Holds(s) }).To(PanicWith(ContainSubstring("a second Holds")))
		Expect(backoffField.Holds(newPools())).NotTo(BeNil())
	})
	ginkgo.It("should hold for the first DerivedField from the store's own keys that writes the field, beside the others", func() {
		s := newPools(WithDerived(driftedBackoff()), WithDerived(driftedBackoff()))
		h := backoffField.Holds(s)
		s.Feed("x", "drifted")
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 1}), "the real contributions")
		_, ok := h.Set("x", []string{"x"}, backoff{Level: 5}, 0, admitAll)
		Expect(ok).To(BeTrue())
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 5}), "the hold, in place of the first's real contribution")
		h.Release("x")
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 1}), "the real contribution, once released")
	})
	ginkgo.It("should hold a field only DerivedFields from sources of other keys write as held-only, beside them", func() {
		nodeClaims := newNodeClaims()
		s := newPools(WithDerived(DerivedFieldOf[string, string](EntrySubset(nodeClaims.Reader), poolOf,
			func(types.NamespacedName, nodeClaimEntry) backoff { return backoff{Level: 1} }, func(f *poolFields) *backoff { return &f.Backoff })))
		h := backoffField.Holds(s)
		s.Feed("x", "pool x")
		_, ok := h.Set("x", []string{"x"}, backoff{Level: 3}, 0, admitAll)
		Expect(ok).To(BeTrue())
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 3}))
	})
})

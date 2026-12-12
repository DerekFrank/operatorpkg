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
	"sync/atomic"
	"time"

	ginkgo "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"
)

// driftedBackoff is a Deriver of each NodePool's own back-off, level 1 for one whose object is "drifted".
func driftedBackoff() *Deriver[string, string, string, poolFields, backoff] {
	return SelfDeriverOf(func(_ string, e Entry[string, poolFields]) Object[string] { return Object[string]{Object: e.Object} },
		func(k string, _ Object[string]) string { return k },
		func(_ string, o Object[string]) backoff {
			if o.Object == "drifted" {
				return backoff{Level: 1}
			}
			return backoff{}
		}, poolHandles.Backoff)
}

// backoffPermit is the Backoff field as a PermitField, for the specs of an Issuer.
var backoffPermit = PermitFieldAt[string, string, string](3, "poolFields.Backoff", func(f *poolFields) *backoff { return &f.Backoff })

// count is a count that's its own contribution, which a real one covers once it counts.
type count int

func (c count) Update(field, prev count) count { return field + c - prev }
func (c count) Equal(o count) bool             { return c == o }
func (c count) Covers(count) bool              { return c != 0 }

// mixedFields are a NodePool's fields with a permit field and a note field.
type mixedFields struct {
	Count   count
	Backoff backoff
}

var mixedHandles = struct {
	Count   PermitField[types.NamespacedName, string, string, mixedFields, count]
	Backoff NoteField[string, string, string, mixedFields, backoff]
}{
	Count:   PermitFieldAt[types.NamespacedName, string, string](0, "mixedFields.Count", func(f *mixedFields) *count { return &f.Count }),
	Backoff: NoteFieldAt[string, string, string](1, "mixedFields.Backoff", func(f *mixedFields) *backoff { return &f.Backoff }),
}

var _ = ginkgo.Describe("Issuer and Notetaker", func() {
	admitAll := func(string, Entry[string, poolFields]) bool { return true }
	ginkgo.It("should issue permits on the field the store's Deriver writes, as provisional contributions of its sources", func() {
		iss := IssuerOf(backoffPermit)
		s := newPools(WithDeriver(driftedBackoff()), WithIssuer(iss))
		s.Feed("x", "drifted")
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 1}), "the real contribution")
		permit, _, ok := iss.Issue("x", []string{"x"}, func(real backoff, exists bool) backoff {
			Expect(exists).To(BeTrue())
			return backoff{Level: real.Level + 1}
		}, 0, nil, admitAll)
		Expect(ok).To(BeTrue())
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 2}), "the permit, in place of the real contribution")
		e, _ := s.Get("x", WithoutPermits())
		Expect(e.Derived.Backoff).To(Equal(backoff{Level: 1}), "the real contribution, WithoutPermits")
		permit.Surrender()
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 1}), "the real contribution, once surrendered")
	})
	ginkgo.It("should count each permit that expires in its OnExpire", func() {
		clk := clocktesting.NewFakeClock(time.Now())
		var expired atomic.Int32
		iss := IssuerOf(backoffPermit, OnExpire(func() { expired.Add(1) }))
		s := newPools(WithClock(clk), WithDeriver(driftedBackoff()), WithIssuer(iss))
		s.Feed("x", "pool x")
		_, _, ok := iss.Issue("x", []string{"x"}, func(backoff, bool) backoff { return backoff{Level: 2} }, time.Minute, nil, admitAll)
		Expect(ok).To(BeTrue())
		clk.Step(2 * time.Minute)
		Eventually(func() backoff { return fields(s, "x").Backoff }).Should(Equal(backoff{}), "the permit, expired")
		Expect(expired.Load()).To(Equal(int32(1)))
	})
	ginkgo.It("should write a note field no Deriver writes, bound to the object Jot sees, and keep it WithoutPermits", func() {
		n := NotetakerOf(backoffField)
		s := newPools(WithNotetaker(n))
		s.Feed("x", "pool x")
		_, ok := n.Jot("x", []string{"x"}, backoff{Level: 3}, 0, admitAll)
		Expect(ok).To(BeTrue())
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 3}))
		e, _ := s.Get("x")
		Expect(e.unheld).To(BeNil(), "a note keeps no copy of the fields without permits")
		e, _ = s.Get("x", WithoutPermits())
		Expect(e.Derived.Backoff).To(Equal(backoff{Level: 3}), "a note, read WithoutPermits")
		s.Feed("x", "pool x, renamed")
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 3}), "a change of the object keeps the note")
		n.Discard("x")
		Expect(fields(s, "x").Backoff).To(Equal(backoff{}), "the note, discarded")
	})
	ginkgo.It("should keep a note beside a permit WithoutPermits, stripping the permit alone", func() {
		nodeClaims := newNodeClaims()
		iss := IssuerOf(mixedHandles.Count)
		n := NotetakerOf(mixedHandles.Backoff)
		s := NewStore[string, string, mixedFields](WithDeriver(DeriverOf[string, string](nodeClaims.Reader, poolOf,
			func(types.NamespacedName, nodeClaimEntry) count { return 1 }, mixedHandles.Count)), WithIssuer(iss), WithNotetaker(n))
		admit := func(string, Entry[string, mixedFields]) bool { return true }
		put(nodeClaims, nodeClaim("a", "x", 1, "1"))
		_, ok := n.Jot("x", []string{"x"}, backoff{Level: 3}, 0, admit)
		Expect(ok).To(BeTrue())
		_, _, ok = iss.Issue(types.NamespacedName{Name: "b"}, []string{"x"}, func(count, bool) count { return count(1) }, 0, nil, admit)
		Expect(ok).To(BeTrue())
		e, _ := s.Get("x")
		Expect(e.Derived.Count).To(Equal(count(2)))
		e, _ = s.Get("x", WithoutPermits())
		Expect(e.Derived.Count).To(Equal(count(1)), "the permit, stripped")
		Expect(e.Derived.Backoff).To(Equal(backoff{Level: 3}), "the note, kept")
		n.Discard("x")
		e, _ = s.Get("x", WithoutPermits())
		Expect(e.Derived.Backoff).To(Equal(backoff{}), "the note, discarded in both")
		e, _ = s.Get("x")
		Expect(e.Derived.Backoff).To(Equal(backoff{}))
	})
	ginkgo.It("should write notes of sources of another key type through the Deriver from them, bound to their objects", func() {
		nodeClaims := newNodeClaims()
		field := NoteFieldAt[types.NamespacedName, string, string](3, "poolFields.Backoff", func(f *poolFields) *backoff { return &f.Backoff })
		n := NotetakerOf(field)
		s := newPools(WithDeriver(DeriverOf[string, string](nodeClaims.Reader, poolOf,
			func(types.NamespacedName, nodeClaimEntry) backoff { return backoff{} }, poolHandles.Backoff)), WithNotetaker(n))
		s.Feed("x", "pool x")
		put(nodeClaims, nodeClaim("a", "x", 1, "1"))
		a := types.NamespacedName{Name: "a"}
		_, ok := n.Jot(a, []string{"x"}, backoff{Level: 2}, 0, admitAll)
		Expect(ok).To(BeTrue())
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 2}), "the note, of the NodeClaim")
		put(nodeClaims, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "other", ResourceVersion: "2",
			Labels: map[string]string{poolLabel: "x"}}})
		Expect(fields(s, "x").Backoff).To(Equal(backoff{}), "ended by another UID under the name")
	})
	ginkgo.It("should panic on a permit field without a covering Deriver", func() {
		Expect(func() { newPools(WithIssuer(IssuerOf(backoffPermit))) }).To(PanicWith(ContainSubstring("so nothing covers them")))
	})
	ginkgo.It("should panic on a note field of the store's own key that a Deriver writes", func() {
		Expect(func() { newPools(WithDeriver(driftedBackoff()), WithNotetaker(NotetakerOf(backoffField))) }).
			To(PanicWith(ContainSubstring("written by its Notetaker alone")))
	})
	ginkgo.It("should panic on a note field of another key type no Deriver is from", func() {
		field := NoteFieldAt[types.NamespacedName, string, string](3, "poolFields.Backoff", func(f *poolFields) *backoff { return &f.Backoff })
		Expect(func() { newPools(WithNotetaker(NotetakerOf(field))) }).To(PanicWith(ContainSubstring("so no source binds them")))
	})
	ginkgo.It("should panic on a second writer of a field in one store, and on a writer attached twice", func() {
		Expect(func() {
			newPools(WithDeriver(driftedBackoff()), WithIssuer(IssuerOf(backoffPermit)), WithIssuer(IssuerOf(backoffPermit)))
		}).
			To(PanicWith(ContainSubstring("which another Issuer or Notetaker writes")))
		Expect(func() { newPools(WithNotetaker(NotetakerOf(backoffField)), WithNotetaker(NotetakerOf(backoffField))) }).
			To(PanicWith(ContainSubstring("which another Issuer or Notetaker writes")))
		n := NotetakerOf(backoffField)
		newPools(WithNotetaker(n))
		Expect(func() { newPools(WithNotetaker(n)) }).To(PanicWith(ContainSubstring("attached to a second store")))
	})
	ginkgo.It("should panic clearly on a writer never attached", func() {
		Expect(func() { NotetakerOf(backoffField).Jot("x", []string{"x"}, backoff{}, 0, admitAll) }).
			To(PanicWith(ContainSubstring("never attached to a store: pass it to the store's builder with WithNotetaker")))
		Expect(func() {
			IssuerOf(backoffPermit).Issue("x", []string{"x"}, func(backoff, bool) backoff { return backoff{} }, 0, nil, admitAll)
		}).To(PanicWith(ContainSubstring("never attached to a store: pass it to the store's builder with WithIssuer")))
	})
})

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
	"testing"

	ginkgo "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/types"
)

var (
	usageVersion    = poolHandles.Usage
	reservedVersion = poolHandles.Reserved
)

// nestedFields is a Derived type of its own, whose fields only the specs that name them register.
type nestedFields struct {
	Parity int
	Usage  poolUsage
}

// noteVersionOf returns the version of the note field f of key's entry in s.
func noteVersionOf[F any, C Contribution[F, C]](s *pools, key string, f NoteField[string, string, poolFields, poolNotes, F, C]) uint64 {
	sl, _ := s.s.slots.Load(key)
	if sl == nil || sl.entry.meta == nil {
		return 0
	}
	return sl.entry.meta.versions.of(f.slot)
}

// versionOf returns the version of f in key's entry of s.
func versionOf[F any](s *pools, key string, f baseField[string, string, poolFields, poolNotes, F]) uint64 {
	e, _ := s.Get(key)
	return f.VersionOf(e)
}

var _ = ginkgo.Describe("Field versions", func() {
	ginkgo.It("should move a field's version when a commit changes its value, and not for an Equal one", func() {
		nodeClaims, s, _ := newStores()
		Expect(versionOf(s, "x", usageVersion)).To(BeZero(), "a field no commit has changed")
		put(nodeClaims, nodeClaim("a", "x", 1, "1"))
		first := versionOf(s, "x", usageVersion)
		Expect(first).NotTo(BeZero(), "once a contribution changes the field")

		put(nodeClaims, nodeClaim("a", "x", 2, "1"))
		Expect(versionOf(s, "x", usageVersion)).To(Equal(first), "a new object whose contribution is Equal writes nothing")

		put(nodeClaims, nodeClaim("a", "x", 3, "2"))
		second := versionOf(s, "x", usageVersion)
		Expect(second).To(BeNumerically(">", first), "a changed value")

		e, _ := s.Get("x")
		Expect(usageVersion.VersionOf(e)).To(Equal(second))
		Expect(e.Derived.poolUsage).To(Equal(poolUsage{CPU: 2, Count: 1}))
	})
	ginkgo.It("should keep a field's version across writes of the entry's object and its note fields", func() {
		reserved := NotetakerOf(backoffField)
		nodeClaims, s, _ := newStores(WithNotetaker(reserved))
		put(nodeClaims, nodeClaim("a", "x", 1, "1"))
		usageAt := versionOf(s, "x", usageVersion)

		s.Feed("x", "pool x")
		Expect(versionOf(s, "x", usageVersion)).To(Equal(usageAt), "after a feed of the entry's object")

		_, ok := reserved.Jot("x", backoff{3})
		Expect(ok).To(BeTrue())
		reservedAt := noteVersionOf(s, "x", backoffField)
		Expect(reservedAt).To(BeNumerically(">", usageAt), "the note Jot wrote, from the store's one counter")
		Expect(versionOf(s, "x", usageVersion)).To(Equal(usageAt), "after a Jot of a note at the same slot")

		_, ok = reserved.Jot("x", backoff{3})
		Expect(ok).To(BeTrue())
		Expect(noteVersionOf(s, "x", backoffField)).To(Equal(reservedAt), "a Jot of an Equal value")

		put(nodeClaims, nodeClaim("a", "x", 2, "2"))
		Expect(noteVersionOf(s, "x", backoffField)).To(Equal(reservedAt), "after a Deriver's commit to the Derived field at the same slot")
		reserved.Jot("x", backoff{})
		Expect(noteVersionOf(s, "x", backoffField)).To(BeNumerically(">", reservedAt), "a Jot of zero that ends the note")
	})
	ginkgo.It("should never repeat a field's version once its entry goes and comes back", func() {
		nodeClaims, s, _ := newStores()
		put(nodeClaims, nodeClaim("a", "x", 1, "1"))
		before := versionOf(s, "x", usageVersion)
		remove(nodeClaims, types.NamespacedName{Name: "a"})
		_, ok := s.Get("x")
		Expect(ok).To(BeFalse())
		put(nodeClaims, nodeClaim("a", "x", 2, "1"))
		Expect(versionOf(s, "x", usageVersion)).To(BeNumerically(">", before))
	})
	ginkgo.It("should compare entries, as a Reader's whole entry does, by their object's and their fields' versions", func() {
		nodeClaims, s, _ := newStores()
		s.Feed("x", "pool x")
		before, _ := s.Get("x")
		again, _ := s.Get("x")
		Expect(before.Equal(again)).To(BeTrue(), "two reads of one entry")

		s.Feed("x", "pool x, renamed")
		renamed, _ := s.Get("x")
		Expect(renamed.Equal(before)).To(BeFalse(), "a new object")

		put(nodeClaims, nodeClaim("a", "x", 1, "1"))
		counted, _ := s.Get("x")
		Expect(counted.Equal(renamed)).To(BeFalse(), "a changed field")

		put(nodeClaims, nodeClaim("a", "x", 2, "1"))
		s.s.touch("x")
		touched, _ := s.Get("x")
		Expect(touched.Equal(counted)).To(BeTrue(), "after an Equal contribution and a touch, which change no version")
	})
	ginkgo.It("should read a field and its version through a handle at the field's slot", func() {
		nodeClaims, s, _ := newStores()
		put(nodeClaims, nodeClaim("a", "x", 1, "1"))
		same := func(a, b poolUsage) bool { return a == b }
		ptr := func(f *poolFields) *poolUsage { return &f.poolUsage }
		usage := fieldAt[string, string, poolNotes](usageVersion.slot, "poolUsage", ptr, same)
		Expect(usage.name).To(Equal("poolUsage"))
		e, _ := s.Get("x")
		Expect(*usage.at(&e.Derived)).To(Equal(poolUsage{CPU: 1, Count: 1}))
		Expect(usage.VersionOf(e)).To(Equal(usageVersion.VersionOf(e)))
		Expect(func() { fieldAt[string, string, poolNotes](usageVersion.slot+1, "poolUsage", ptr, same) }).To(Panic(), "a field at another slot")
		Expect(func() {
			fieldAt[string, string, poolNotes](usageVersion.slot, "Reserved", func(f *poolFields) *int { return &f.Reserved }, func(a, b int) bool { return a == b })
		}).To(Panic(), "a slot of another field")
	})
	ginkgo.It("should panic on a field that isn't a top-level field of its Derived", func() {
		same := func(a, b int) bool { return a == b }
		Expect(func() {
			fieldAt[string, string, poolNotes](4, "poolFields.Count", func(f *poolFields) *int { return &f.Count }, same)
		}).
			To(PanicWith(ContainSubstring("isn't one of its top-level fields")), "a promoted field")
		Expect(func() {
			fieldAt[string, string, poolNotes](4, "poolFields", func(f *poolFields) *poolFields { return f }, func(a, b poolFields) bool { return a == b })
		}).To(PanicWith(ContainSubstring("isn't one of its top-level fields")), "the whole Derived of a struct")
		Expect(func() {
			fieldAt[string, string, struct{}](0, "nested.CPU", func(f *nestedFields) *int64 { return &f.Usage.CPU }, func(a, b int64) bool { return a == b })
		}).To(PanicWith(ContainSubstring("isn't one of its top-level fields")), "a field nested in a struct field")
		Expect(func() { fieldAt[string, string, struct{}](0, "int", func(f *int) *int { return f }, same) }).NotTo(Panic(), "the whole Derived of a type that isn't a struct")
	})
	ginkgo.It("should compare a field with the equal fieldAt gives it", func() {
		parity := fieldAt[string, string, struct{}](0, "nested.Parity", func(f *nestedFields) *int { return &f.Parity }, func(a, b int) bool { return a%2 == b%2 })
		f := newRegisteredField(parity)
		Expect(f.slot).To(Equal(parity.slot))
		Expect(f.changed(&nestedFields{Parity: 1}, &nestedFields{Parity: 3})).To(BeFalse(), "equal by the fieldAt's equal")
		Expect(f.changed(&nestedFields{Parity: 1}, &nestedFields{Parity: 2})).To(BeTrue())
	})
	ginkgo.It("should panic on a Deriver of the zero handle", func() {
		Expect(func() {
			DeriverOf[string, string](NewStore[string, int, struct{}, struct{}]().Reader, func(k string, _ Entry[int, struct{}, struct{}]) string { return k },
				func(string, Entry[int, struct{}, struct{}]) Sum[int] { return Sum[int]{N: 1} }, baseField[string, string, poolFields, poolNotes, int]{})
		}).To(PanicWith(ContainSubstring("the zero handle")))
	})
})

func TestVersionOfAllocatesNothing(t *testing.T) {
	nodeClaims, s, _ := newStores()
	put(nodeClaims, nodeClaim("a", "x", 1, "1"))
	e, _ := s.Get("x")
	var v uint64
	if n := testing.AllocsPerRun(100, func() { v = usageVersion.VersionOf(e) }); n != 0 {
		t.Fatalf("a read of a field's version allocates %v times", n)
	}
	if v == 0 {
		t.Fatal("the field's version is 0 after a commit changed it")
	}
}

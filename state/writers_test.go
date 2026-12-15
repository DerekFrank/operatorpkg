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
	"sync"
	"sync/atomic"
	"time"

	ginkgo "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"
)

// driftedBackoff is a Deriver of each NodePool's own back-off, level 1 for one whose object is "drifted".
func driftedBackoff() *Deriver[string, string, string, poolFields, poolNotes, backoff] {
	return SelfDeriverOf(func(_ string, e Entry[string, poolFields, poolNotes]) Object[string] {
		return Object[string]{Object: e.Object}
	},
		func(k string, _ Object[string]) string { return k },
		func(_ string, o Object[string]) backoff {
			if o.Object == "drifted" {
				return backoff{Level: 1}
			}
			return backoff{}
		}, poolHandles.Backoff)
}

// backoffPermit is the Backoff field as a PermitField, for the specs of an Issuer.
var backoffPermit = PermitFieldAt[string, string, string, poolNotes](3, "poolFields.Backoff", func(f *poolFields) *backoff { return &f.Backoff })

// count is a count that's its own contribution.
type count int

func (c count) Update(field, prev count) count { return field + c - prev }
func (c count) Equal(o count) bool             { return c == o }

// mixedFields are a NodePool's fields with a permit field, and mixedNotes its notes.
type (
	mixedFields struct{ Count count }
	mixedNotes  struct{ Backoff backoff }
)

// cpuCount contributes a NodeClaim's CPU as a count.
func cpuCount(_ types.NamespacedName, e nodeClaimEntry) count {
	return count(e.Object.Status.Capacity.Cpu().Value())
}

// admitMixed admits every Issue on a store of mixedFields.
func admitMixed(string, Entry[string, mixedFields, mixedNotes]) bool { return true }

// mixedCount returns x's Count.
func mixedCount(s *Store[string, string, mixedFields, mixedNotes]) count {
	e, _ := s.Get("x")
	return e.Derived.Count
}

var mixedHandles = struct {
	Count   PermitField[types.NamespacedName, string, string, mixedFields, mixedNotes, count]
	Backoff NoteField[string, string, mixedFields, mixedNotes, backoff, backoff]
}{
	Count:   PermitFieldAt[types.NamespacedName, string, string, mixedNotes](0, "mixedFields.Count", func(f *mixedFields) *count { return &f.Count }),
	Backoff: NoteFieldAt[string, string, mixedFields, backoff](0, "mixedNotes.Backoff", func(n *mixedNotes) *backoff { return &n.Backoff }, func(a, b backoff) bool { return a == b }),
}

// firsts are times each set the first time a write gives one: a note merged by its contribution, firstOf.
type firsts struct{ Seen, Decided time.Time }

// firstOf is a write of firsts, which sets each time the note doesn't have yet. Its zero resets the note.
type firstOf firsts

func (x firstOf) Update(field firsts, _ firstOf) firsts {
	if x == (firstOf{}) {
		return firsts{}
	}
	if field.Seen.IsZero() {
		field.Seen = x.Seen
	}
	if field.Decided.IsZero() {
		field.Decided = x.Decided
	}
	return field
}
func (x firstOf) Equal(o firstOf) bool { return x == o }

// noteTally counts the writes it's given, and holds the previous write each saw.
type noteTally struct {
	N    int
	Prev int
}

// noteTallyOf is a write of a noteTally of by, which a zero ends.
type noteTallyOf struct{ By int }

func (x noteTallyOf) Update(field noteTally, prev noteTallyOf) noteTally {
	if x.By == 0 {
		return noteTally{}
	}
	return noteTally{N: field.N + x.By, Prev: prev.By}
}
func (x noteTallyOf) Equal(o noteTallyOf) bool { return x == o }

// mergedNotes are a NodePool's notes that merge each write.
type mergedNotes struct {
	Firsts firsts
	Tally  noteTally
}

var mergedHandles = struct {
	Firsts NoteField[string, string, struct{}, mergedNotes, firsts, firstOf]
	Tally  NoteField[string, string, struct{}, mergedNotes, noteTally, noteTallyOf]
}{
	Firsts: NoteFieldAt[string, string, struct{}, firstOf](0, "mergedNotes.Firsts", func(n *mergedNotes) *firsts { return &n.Firsts }, func(a, b firsts) bool { return a == b }),
	Tally:  NoteFieldAt[string, string, struct{}, noteTallyOf](1, "mergedNotes.Tally", func(n *mergedNotes) *noteTally { return &n.Tally }, func(a, b noteTally) bool { return a == b }),
}

// level is the subset of a NodePool's entry its back-off note's writes are computed from: the note itself.
type level struct{ Level int }

func (l level) Equal(o level) bool { return l == o }

func levelOf(e Entry[string, poolFields, poolNotes]) level {
	return level{Level: e.Notes.Backoff.Level}
}

var _ = ginkgo.Describe("Issuer", func() {
	admitAll := func(string, Entry[string, poolFields, poolNotes]) bool { return true }
	ginkgo.It("should issue permits on the field the store's Deriver writes, as provisional contributions of its sources", func() {
		iss := IssuerOf(backoffPermit)
		s := newPools(WithDeriver(driftedBackoff()), WithIssuer(iss))
		s.Feed("x", "pool x")
		Expect(fields(s, "x").Backoff).To(Equal(backoff{}), "the real contribution, which is nothing yet")
		permit, _, ok := iss.Issue("x", []string{"x"}, func(real backoff, exists bool) backoff {
			Expect(exists).To(BeTrue())
			return backoff{Level: real.Level + 2}
		}, nil, admitAll)
		Expect(ok).To(BeTrue())
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 2}), "the permit, in place of the real contribution")
		e, _ := s.Get("x", WithoutPermits())
		Expect(e.Derived.Backoff).To(Equal(backoff{}), "the real contribution, WithoutPermits")
		permit.Surrender()
		Expect(fields(s, "x").Backoff).To(Equal(backoff{}), "the real contribution, once surrendered")
		_, _, ok = iss.Issue("x", []string{"x"}, func(backoff, bool) backoff { return backoff{Level: 2} }, nil, admitAll)
		Expect(ok).To(BeTrue())
		s.Feed("x", "drifted")
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 1}), "the real contribution, once it isn't zero, in place of the permit, whatever it counts")
		e, _ = s.Get("x", WithoutPermits())
		Expect(e.Derived.Backoff).To(Equal(backoff{Level: 1}), "nothing permitted once the real contribution replaced it")
	})
	ginkgo.It("should end a permit at its Until on the store's clock, counting it in its OnExpire, and never without one", func() {
		clk := clocktesting.NewFakeClock(time.Now())
		var expired atomic.Int32
		iss := IssuerOf(backoffPermit, OnExpire(func() { expired.Add(1) }))
		s := newPools(WithClock(clk), WithDeriver(driftedBackoff()), WithIssuer(iss))
		s.Feed("x", "pool x")
		s.Feed("y", "pool y")
		_, _, ok := iss.Issue("x", []string{"x"}, func(backoff, bool) backoff { return backoff{Level: 2} }, nil, admitAll, Until(clk.Now().Add(time.Minute)))
		Expect(ok).To(BeTrue())
		_, _, ok = iss.Issue("y", []string{"y"}, func(backoff, bool) backoff { return backoff{Level: 2} }, nil, admitAll)
		Expect(ok).To(BeTrue())
		clk.Step(time.Minute - time.Nanosecond)
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 2}), "the permit, before its Until")
		clk.Step(time.Nanosecond)
		Eventually(func() backoff { return fields(s, "x").Backoff }).Should(Equal(backoff{}), "the permit, expired at its Until")
		Expect(expired.Load()).To(Equal(int32(1)))
		clk.Step(24 * time.Hour)
		Expect(fields(s, "y").Backoff).To(Equal(backoff{Level: 2}), "a permit without Until, held")
	})
	ginkgo.It("should issue each of a set of sources until the one Until", func() {
		clk := clocktesting.NewFakeClock(time.Now())
		iss := IssuerOf(backoffPermit)
		s := newPools(WithClock(clk), WithDeriver(driftedBackoff()), WithIssuer(iss))
		s.Feed("x", "pool x")
		permits := iss.IssueEach(func(yield func(string) bool) { yield("x") }, []string{"x"},
			func(backoff, bool) backoff { return backoff{Level: 3} }, nil, admitAll, Until(clk.Now().Add(time.Minute)))
		Expect(permits).To(HaveLen(1))
		Expect(fields(s, "x").Backoff).To(Equal(backoff{Level: 3}))
		clk.Step(time.Minute)
		Eventually(func() backoff { return fields(s, "x").Backoff }).Should(Equal(backoff{}))
	})
	ginkgo.It("should panic on an Issue Since a read, which only a Jot takes", func() {
		iss := IssuerOf(backoffPermit)
		s := newPools(WithDeriver(driftedBackoff()), WithIssuer(iss))
		s.Feed("x", "pool x")
		e, _ := s.Get("x")
		Expect(func() {
			iss.Issue("x", []string{"x"}, func(backoff, bool) backoff { return backoff{Level: 1} }, nil, admitAll, Since(e))
		}).To(PanicWith(ContainSubstring("Since of an Issue")))
	})
	ginkgo.It("should replace a permit with its source's real contribution once it isn't zero, whatever it counts", func() {
		nodeClaims := newNodeClaims()
		iss := IssuerOf(mixedHandles.Count)
		s := NewStore[string, string, mixedFields, mixedNotes](WithDeriver(DeriverOf[string, string](nodeClaims.Reader, poolOf,
			cpuCount, mixedHandles.Count)), WithIssuer(iss))
		s.Feed("x", "pool x")
		put(nodeClaims, nodeClaim("a", "x", 1, "0"))
		_, _, ok := iss.Issue(types.NamespacedName{Name: "a"}, []string{"x"}, func(count, bool) count { return 5 }, nil, admitMixed)
		Expect(ok).To(BeTrue())
		Expect(mixedCount(s)).To(Equal(count(5)), "the permit, over a zero real contribution")
		put(nodeClaims, nodeClaim("a", "x", 2, "1"))
		Eventually(func() count { return mixedCount(s) }).Should(Equal(count(1)), "the real contribution, in place of the permit")
		put(nodeClaims, nodeClaim("a", "x", 3, "0"))
		Eventually(func() count { return mixedCount(s) }).Should(Equal(count(0)), "the permit, ended")
	})
	ginkgo.It("should issue nothing for a source whose real contribution isn't zero", func() {
		nodeClaims := newNodeClaims()
		iss := IssuerOf(mixedHandles.Count)
		s := NewStore[string, string, mixedFields, mixedNotes](WithDeriver(DeriverOf[string, string](nodeClaims.Reader, poolOf,
			cpuCount, mixedHandles.Count)), WithIssuer(iss))
		s.Feed("x", "pool x")
		put(nodeClaims, nodeClaim("a", "x", 1, "3"))
		Eventually(func() count { return mixedCount(s) }).Should(Equal(count(3)))
		_, _, ok := iss.Issue(types.NamespacedName{Name: "a"}, []string{"x"}, func(count, bool) count { return 5 }, nil, admitMixed)
		Expect(ok).To(BeTrue())
		Expect(mixedCount(s)).To(Equal(count(3)), "the real contribution, counted already")
	})
	ginkgo.It("should keep a note beside a permit WithoutPermits, stripping the permit alone", func() {
		nodeClaims := newNodeClaims()
		iss := IssuerOf(mixedHandles.Count)
		n := NotetakerOf(mixedHandles.Backoff)
		s := NewStore[string, string, mixedFields, mixedNotes](WithDeriver(DeriverOf[string, string](nodeClaims.Reader, poolOf,
			func(types.NamespacedName, nodeClaimEntry) count { return 1 }, mixedHandles.Count)), WithIssuer(iss), WithNotetaker(n))
		admit := func(string, Entry[string, mixedFields, mixedNotes]) bool { return true }
		s.Feed("x", "pool x")
		put(nodeClaims, nodeClaim("a", "x", 1, "1"))
		_, ok := n.Jot("x", backoff{Level: 3})
		Expect(ok).To(BeTrue())
		_, _, ok = iss.Issue(types.NamespacedName{Name: "b"}, []string{"x"}, func(count, bool) count { return count(1) }, nil, admit)
		Expect(ok).To(BeTrue())
		e, _ := s.Get("x")
		Expect(e.Derived.Count).To(Equal(count(2)))
		e, _ = s.Get("x", WithoutPermits())
		Expect(e.Derived.Count).To(Equal(count(1)), "the permit, stripped")
		Expect(e.Notes.Backoff).To(Equal(backoff{Level: 3}), "the note, kept")
		n.Jot("x", backoff{})
		e, _ = s.Get("x", WithoutPermits())
		Expect(e.Notes.Backoff).To(Equal(backoff{}), "the note, ended in both")
		e, _ = s.Get("x")
		Expect(e.Notes.Backoff).To(Equal(backoff{}))
	})
})

var _ = ginkgo.Describe("Notetaker", func() {
	ginkgo.It("should write a note in Notes, no Deriver underneath, return the field as written, and keep it WithoutPermits", func() {
		n := NotetakerOf(backoffField)
		s := newPools(WithNotetaker(n))
		s.Feed("x", "pool x")
		written, ok := n.Jot("x", backoff{Level: 3})
		Expect(ok).To(BeTrue())
		Expect(written).To(Equal(backoff{Level: 3}))
		Expect(notes(s, "x").Backoff).To(Equal(backoff{Level: 3}))
		Expect(fields(s, "x").Backoff).To(Equal(backoff{}), "the Derived field of the same name and slot, untouched")
		e, _ := s.Get("x")
		Expect(e.unheld).To(BeNil(), "a note keeps no copy of the fields without permits")
		e, _ = s.Get("x", WithoutPermits())
		Expect(e.Notes.Backoff).To(Equal(backoff{Level: 3}), "a note, read WithoutPermits")
		s.Feed("x", "pool x, renamed")
		Expect(notes(s, "x").Backoff).To(Equal(backoff{Level: 3}), "a change of the object keeps the note")
		n.Jot("x", backoff{})
		Expect(notes(s, "x").Backoff).To(Equal(backoff{}), "the note, ended by the zero contribution")
	})
	ginkgo.It("should refuse a Jot for a key whose object the store doesn't hold, writing nothing", func() {
		nodeClaims := newNodeClaims()
		n := NotetakerOf(backoffField)
		s := newPools(WithDeriver(DeriverOf[string, string](nodeClaims.Reader, poolOf, usageOf, usageField)), WithNotetaker(n))
		written, ok := n.Jot("x", backoff{Level: 1})
		Expect(ok).To(BeFalse(), "a key with no entry")
		Expect(written).To(BeZero())
		put(nodeClaims, nodeClaim("a", "x", 1, "1"))
		_, exists := s.Get("x")
		Expect(exists).To(BeTrue(), "an entry of contributions alone")
		_, ok = n.Jot("x", backoff{Level: 1})
		Expect(ok).To(BeFalse(), "an entry with no object")
		Expect(notes(s, "x").Backoff).To(BeZero())
	})
	ginkgo.It("should end a note with its entry's object, so an object that comes back reads none", func() {
		nodeClaims := newNodeClaims()
		n := NotetakerOf(backoffField)
		s := newPools(WithDeriver(DeriverOf[string, string](nodeClaims.Reader, poolOf, usageOf, usageField)), WithNotetaker(n))
		put(nodeClaims, nodeClaim("a", "x", 1, "1"))
		s.Feed("x", "pool x")
		_, ok := n.Jot("x", backoff{Level: 1})
		Expect(ok).To(BeTrue())
		s.Feed("x", "")
		Expect(notes(s, "x").Backoff).To(BeZero(), "the note on the entry its contributions keep, ended with its object")
		s.Feed("x", "pool x")
		Expect(notes(s, "x").Backoff).To(BeZero(), "no note on the object that comes back")

		_, ok = n.Jot("x", backoff{Level: 2})
		Expect(ok).To(BeTrue())
		remove(nodeClaims, types.NamespacedName{Name: "a"})
		s.Feed("x", "")
		_, exists := s.Get("x")
		Expect(exists).To(BeFalse(), "a note keeps no entry")
		s.Feed("x", "pool x")
		Expect(notes(s, "x").Backoff).To(BeZero())
	})
	ginkgo.It("should end a note once another UID replaces its object", func() {
		type nodeNotes struct{ Backoff backoff }
		f := NoteFieldAt[types.NamespacedName, *corev1.Node, struct{}, backoff](0, "nodeNotes.Backoff",
			func(n *nodeNotes) *backoff { return &n.Backoff }, func(a, b backoff) bool { return a == b })
		n := NotetakerOf(f)
		noted := objectStore[types.NamespacedName, *corev1.Node, struct{}, nodeNotes](WithNotetaker(n))
		put(noted, nodeClaim("a", "x", 1, "1"))
		_, ok := n.Jot(key("a"), backoff{Level: 1})
		Expect(ok).To(BeTrue())
		put(noted, nodeClaim("a", "x", 2, "1"))
		Expect(notes(noted, key("a")).Backoff).To(Equal(backoff{Level: 1}), "a new version of the object keeps it")
		replaced := nodeClaim("a", "x", 3, "1")
		replaced.UID = "a-2"
		put(noted, replaced)
		Expect(notes(noted, key("a")).Backoff).To(BeZero(), "another UID under the key ended it")
	})
	ginkgo.It("should fold each write into the field with its contribution, given the previous write", func() {
		firstTaker, tallies := NotetakerOf(mergedHandles.Firsts), NotetakerOf(mergedHandles.Tally)
		s := NewStore[string, string, struct{}, mergedNotes](WithNotetaker(firstTaker), WithNotetaker(tallies))
		s.Feed("x", "pool x")
		t1, t2 := time.Unix(100, 0), time.Unix(200, 0)
		written, ok := firstTaker.Jot("x", firstOf{Seen: t1})
		Expect(ok).To(BeTrue())
		Expect(written).To(Equal(firsts{Seen: t1}))
		written, _ = firstTaker.Jot("x", firstOf{Seen: t2, Decided: t2})
		Expect(written).To(Equal(firsts{Seen: t1, Decided: t2}), "the first Seen, kept, and the first Decided, set")
		written, _ = firstTaker.Jot("x", firstOf{Decided: t1})
		Expect(written.Decided).To(Equal(t2), "the first Decided, kept")
		Expect(notes(s, "x").Firsts).To(Equal(firsts{Seen: t1, Decided: t2}))
		firstTaker.Jot("x", firstOf{})
		Expect(notes(s, "x").Firsts).To(BeZero(), "the zero contribution resets it")

		tallies.Jot("x", noteTallyOf{By: 2})
		written2, _ := tallies.Jot("x", noteTallyOf{By: 3})
		Expect(written2).To(Equal(noteTally{N: 5, Prev: 2}), "Update given the field and the write before")
		tallies.Jot("x", noteTallyOf{})
		written2, _ = tallies.Jot("x", noteTallyOf{By: 1})
		Expect(written2).To(Equal(noteTally{N: 1, Prev: 0}), "the zero write ended the note, so the next sees no previous write")
	})
	ginkgo.It("should notify a Jot that changes the field, and nothing for one that doesn't, though it moves the deadline", func() {
		clk := clocktesting.NewFakeClock(time.Now())
		n := NotetakerOf(backoffField)
		s := newPools(WithClock(clk), WithNotetaker(n))
		s.Feed("x", "pool x")
		var notified atomic.Int32
		s.subscribe(func(entryChange[string, string, poolFields, poolNotes]) { notified.Add(1) })
		n.Jot("x", backoff{Level: 1}, Until(clk.Now().Add(time.Minute)))
		Expect(notified.Load()).To(Equal(int32(1)))
		clk.Step(30 * time.Second)
		n.Jot("x", backoff{Level: 1}, Until(clk.Now().Add(time.Minute)))
		Expect(notified.Load()).To(Equal(int32(1)), "a Jot of an equal value notified")
		clk.Step(time.Minute - time.Nanosecond)
		Expect(notes(s, "x").Backoff).To(Equal(backoff{Level: 1}), "ended at the deadline the equal Jot replaced")
		clk.Step(time.Nanosecond)
		Expect(notes(s, "x").Backoff).To(BeZero(), "outlived the deadline the equal Jot moved it to")
		Expect(notified.Load()).To(Equal(int32(2)), "the expiry notified")
	})
	ginkgo.It("should expire a note at its Until on the store's clock, notifying, and never without one", func() {
		clk := clocktesting.NewFakeClock(time.Now())
		n := NotetakerOf(backoffField)
		s := newPools(WithClock(clk), WithNotetaker(n))
		s.Feed("x", "pool x")
		s.Feed("y", "pool y")
		changes := make(chan int, 10)
		s.subscribe(func(c entryChange[string, string, poolFields, poolNotes]) { changes <- c.New.Notes.Backoff.Level })
		n.Jot("x", backoff{Level: 2}, Until(clk.Now().Add(time.Minute)))
		Expect(changes).To(Receive(Equal(2)))
		n.Jot("y", backoff{Level: 3})
		Expect(changes).To(Receive(Equal(3)))
		clk.Step(time.Minute)
		Expect(changes).To(Receive(Equal(0)), "subscribers told of the expiry")
		Expect(notes(s, "x").Backoff).To(BeZero())
		clk.Step(24 * time.Hour)
		Expect(notes(s, "y").Backoff).To(Equal(backoff{Level: 3}), "a note without Until, held")
		n.Jot("y", backoff{Level: 3}, Until(clk.Now().Add(time.Minute)))
		n.Jot("y", backoff{Level: 3})
		clk.Step(time.Hour)
		Expect(notes(s, "y").Backoff).To(Equal(backoff{Level: 3}), "a Jot without Until ends the deadline before it")
	})
	ginkgo.It("should hide a note past its Until on a read, before its expiry runs, and treat it as ended on a Jot", func() {
		clk := clocktesting.NewFakeClock(time.Now())
		tallies := NotetakerOf(mergedHandles.Tally)
		s := NewStore[string, string, struct{}, mergedNotes](WithClock(clk), WithNotetaker(tallies))
		s.Feed("x", "pool x")
		tallies.Jot("x", noteTallyOf{By: 2}, Until(clk.Now().Add(time.Minute)))
		// The store's expiry stops once it closes, so only a read hides the note past its deadline.
		s.Close()
		clk.Step(time.Minute)
		Expect(notes(s, "x").Tally).To(BeZero(), "a Get, past the note's Until")
		for _, e := range s.List() {
			Expect(e.Notes.Tally).To(BeZero(), "a List, past the note's Until")
		}
		sl, _ := s.s.slots.Load("x")
		Expect(sl.entry.Notes.Tally).To(Equal(noteTally{N: 2, Prev: 0}), "the store still holds it, unexpired")
		written, ok := tallies.Jot("x", noteTallyOf{By: 5})
		Expect(ok).To(BeTrue())
		Expect(written).To(Equal(noteTally{N: 5, Prev: 0}), "a Jot past the deadline folds into the ended note")
	})
	ginkgo.It("should hide a permit past its Until on a read, before its expiry runs, as it hides a note", func() {
		clk := clocktesting.NewFakeClock(time.Now())
		nodeClaims := newNodeClaims()
		iss := IssuerOf(mixedHandles.Count)
		n := NotetakerOf(mixedHandles.Backoff)
		s := NewStore[string, string, mixedFields, mixedNotes](WithClock(clk), WithDeriver(DeriverOf[string, string](nodeClaims.Reader, poolOf,
			cpuCount, mixedHandles.Count)), WithIssuer(iss), WithNotetaker(n))
		s.Feed("x", "pool x")
		put(nodeClaims, nodeClaim("counted", "x", 1, "1"))
		Eventually(func() count { return mixedCount(s) }).Should(Equal(count(1)))
		value := func(c count) func(count, bool) count { return func(count, bool) count { return c } }
		_, _, ok := iss.Issue(types.NamespacedName{Name: "soon"}, []string{"x"}, value(10), nil, admitMixed, Until(clk.Now().Add(time.Minute)))
		Expect(ok).To(BeTrue())
		_, _, ok = iss.Issue(types.NamespacedName{Name: "later"}, []string{"x"}, value(100), nil, admitMixed, Until(clk.Now().Add(time.Hour)))
		Expect(ok).To(BeTrue())
		_, _, ok = iss.Issue(types.NamespacedName{Name: "never"}, []string{"x"}, value(1000), nil, admitMixed)
		Expect(ok).To(BeTrue())
		n.Jot("x", backoff{Level: 1}, Until(clk.Now().Add(time.Minute)))
		Expect(mixedCount(s)).To(Equal(count(1111)))
		// Only a read hides the permits and the note past their deadlines while the store's expiry is stopped.
		s.s.stopExpiry()
		clk.Step(time.Minute)
		e, _ := s.Get("x")
		Expect(e.Derived.Count).To(Equal(count(1101)), "a Get, past the first permit's Until")
		Expect(e.Notes.Backoff).To(BeZero(), "a Get, past the note's Until, alike")
		for _, e := range s.List() {
			Expect(e.Derived.Count).To(Equal(count(1101)), "a List, past the first permit's Until")
		}
		without, _ := s.Get("x", WithoutPermits())
		Expect(without.Derived.Count).To(Equal(count(1)), "WithoutPermits, as it was")
		clk.Step(time.Hour)
		Expect(mixedCount(s)).To(Equal(count(1001)), "past both Untils, the permit without one held")
		sl, _ := s.s.slots.Load("x")
		Expect(sl.entry.Derived.Count).To(Equal(count(1111)), "the store still holds them, unexpired")
	})
	ginkgo.It("should hide no permit once it ends, nor once it's replaced", func() {
		clk := clocktesting.NewFakeClock(time.Now())
		nodeClaims := newNodeClaims()
		iss := IssuerOf(mixedHandles.Count)
		s := NewStore[string, string, mixedFields, mixedNotes](WithClock(clk), WithDeriver(DeriverOf[string, string](nodeClaims.Reader, poolOf,
			cpuCount, mixedHandles.Count)), WithIssuer(iss))
		s.Feed("x", "pool x")
		value := func(c count) func(count, bool) count { return func(count, bool) count { return c } }
		surrendered, _, _ := iss.Issue(types.NamespacedName{Name: "a"}, []string{"x"}, value(10), nil, admitMixed, Until(clk.Now().Add(time.Minute)))
		_, _, _ = iss.Issue(types.NamespacedName{Name: "b"}, []string{"x"}, value(100), nil, admitMixed, Until(clk.Now().Add(time.Minute)))
		Expect(mixedCount(s)).To(Equal(count(110)))
		surrendered.Surrender()
		put(nodeClaims, nodeClaim("b", "x", 1, "3"))
		Eventually(func() count { return mixedCount(s) }).Should(Equal(count(3)), "b's real contribution, in place of its permit")
		sl, _ := s.s.slots.Load("x")
		Expect(sl.entry.meta).To(BeNil(), "no deadline left to hide")
		s.s.stopExpiry()
		clk.Step(time.Hour)
		Expect(mixedCount(s)).To(Equal(count(3)), "nothing hidden past the ended permits' Untils")
	})
	ginkgo.It("should refuse a Jot Since a read once the subset it's InvalidatedBy moved", func() {
		n := NotetakerOf(backoffField, InvalidatedBy(levelOf))
		s := newPools(WithNotetaker(n))
		s.Feed("x", "pool x")
		read, _ := s.Get("x")
		_, ok := n.Jot("x", backoff{Level: 1}, Since(read))
		Expect(ok).To(BeTrue())
		written, ok := n.Jot("x", backoff{Level: 2}, Since(read))
		Expect(ok).To(BeFalse(), "a second Jot from the same read, after the subset moved")
		Expect(written).To(BeZero())
		Expect(notes(s, "x").Backoff).To(Equal(backoff{Level: 1}), "a refused Jot writes nothing")
		s.Feed("x", "pool x, renamed")
		read, _ = s.Get("x")
		s.Feed("x", "pool x, renamed again")
		_, ok = n.Jot("x", backoff{Level: 2}, Since(read))
		Expect(ok).To(BeTrue(), "a change outside the subset since the read")
		Expect(notes(s, "x").Backoff).To(Equal(backoff{Level: 2}))
	})
	ginkgo.It("should apply exactly one of concurrent Jots Since one read", func() {
		n := NotetakerOf(backoffField, InvalidatedBy(levelOf))
		s := newPools(WithNotetaker(n))
		s.Feed("x", "pool x")
		for round := range 50 {
			read, _ := s.Get("x")
			var applied atomic.Int32
			var wg sync.WaitGroup
			for w := range 8 {
				wg.Go(func() {
					if _, ok := n.Jot("x", backoff{Level: round*8 + w + 1}, Since(read)); ok {
						applied.Add(1)
					}
				})
			}
			wg.Wait()
			Expect(applied.Load()).To(Equal(int32(1)), "round %d", round)
		}
	})
	ginkgo.It("should panic on a Jot without Since of a Notetaker InvalidatedBy a subset, and on one Since a read of one without", func() {
		invalidated, plain := NotetakerOf(backoffField, InvalidatedBy(levelOf)), NotetakerOf(mixedHandles.Backoff)
		s := newPools(WithNotetaker(invalidated))
		NewStore[string, string, mixedFields, mixedNotes](WithNotetaker(plain))
		s.Feed("x", "pool x")
		Expect(func() { invalidated.Jot("x", backoff{Level: 1}) }).To(PanicWith(ContainSubstring("without Since")))
		Expect(func() {
			plain.Jot("x", backoff{Level: 1}, Since(Entry[string, mixedFields, mixedNotes]{}))
		}).To(PanicWith(ContainSubstring("has no InvalidatedBy")))
		Expect(func() {
			NotetakerOf(backoffField, InvalidatedBy(levelOf), InvalidatedBy(levelOf))
		}).To(PanicWith(ContainSubstring("InvalidatedBy twice")))
		Expect(func() {
			NotetakerOf(mixedHandles.Backoff, InvalidatedBy(levelOf))
		}).To(PanicWith(ContainSubstring("isn't an InvalidatedBy of its entries")))
	})
	ginkgo.It("should version a note apart from the Derived field at its slot", func() {
		n := NotetakerOf(backoffField)
		nodeClaims, s, _ := newStores(WithNotetaker(n))
		s.Feed("x", "pool x")
		put(nodeClaims, nodeClaim("a", "x", 1, "1"))
		usageAt := versionOf(s, "x", usageVersion)
		n.Jot("x", backoff{Level: 1})
		Expect(versionOf(s, "x", usageVersion)).To(Equal(usageAt), "the Derived field at slot 0, after a Jot of the note at slot 0")
		Expect(noteVersionOf(s, "x", backoffField)).To(BeNumerically(">", usageAt))
	})
	ginkgo.It("should panic on a second Notetaker of a field in one store, and on one attached twice", func() {
		Expect(func() { newPools(WithNotetaker(NotetakerOf(backoffField)), WithNotetaker(NotetakerOf(backoffField))) }).
			To(PanicWith(ContainSubstring("which another Notetaker writes")))
		Expect(func() {
			newPools(WithDeriver(driftedBackoff()), WithIssuer(IssuerOf(backoffPermit)), WithIssuer(IssuerOf(backoffPermit)))
		}).To(PanicWith(ContainSubstring("which another Issuer writes")))
		n := NotetakerOf(backoffField)
		newPools(WithNotetaker(n))
		Expect(func() { newPools(WithNotetaker(n)) }).To(PanicWith(ContainSubstring("attached to a second store")))
	})
	ginkgo.It("should panic clearly on a writer never attached", func() {
		Expect(func() { NotetakerOf(backoffField).Jot("x", backoff{}) }).
			To(PanicWith(ContainSubstring("never attached to a store: pass it to the store's builder with WithNotetaker")))
		Expect(func() {
			IssuerOf(backoffPermit).Issue("x", []string{"x"}, func(backoff, bool) backoff { return backoff{} }, nil,
				func(string, Entry[string, poolFields, poolNotes]) bool { return true })
		}).To(PanicWith(ContainSubstring("never attached to a store: pass it to the store's builder with WithIssuer")))
	})
})

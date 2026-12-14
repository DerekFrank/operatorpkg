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
	"iter"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	ginkgo "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clock "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/awslabs/operatorpkg/state/internal/statetest"
)

type poolFields struct {
	poolUsage
	Reserved int
	// Claims counts a NodePool's NodeClaims, a top-level field of its own.
	Claims int
	// Backoff is a NodePool's drift back-off computed from its objects, for the specs of a Deriver and an Issuer of it.
	Backoff backoff
}

// poolNotes are a NodePool's notes.
type poolNotes struct {
	// Backoff is a NodePool's drift back-off as a note, which only its Notetaker writes.
	Backoff backoff
}

// backoff is a NodePool's drift back-off: its own contribution.
type backoff struct{ Level int }

func (b backoff) Update(backoff, backoff) backoff { return b }
func (b backoff) Equal(o backoff) bool            { return b == o }

// poolHandles are poolFields' handles, by slot in declaration order, as state-gen generates them: each field compared
// with its equal, so a write that leaves it equal moves no version.
var poolHandles = struct {
	Usage    Field[string, string, poolFields, poolNotes, poolUsage]
	Reserved Field[string, string, poolFields, poolNotes, int]
	Claims   Field[string, string, poolFields, poolNotes, int]
	Backoff  Field[string, string, poolFields, poolNotes, backoff]
	Noted    NoteField[string, string, poolFields, poolNotes, backoff, backoff]
}{
	Usage:    FieldAt[string, string, poolNotes](0, "poolFields.poolUsage", func(f *poolFields) *poolUsage { return &f.poolUsage }, func(a, b poolUsage) bool { return a == b }),
	Reserved: FieldAt[string, string, poolNotes](1, "poolFields.Reserved", func(f *poolFields) *int { return &f.Reserved }, func(a, b int) bool { return a == b }),
	Claims:   FieldAt[string, string, poolNotes](2, "poolFields.Claims", func(f *poolFields) *int { return &f.Claims }, func(a, b int) bool { return a == b }),
	Backoff:  FieldAt[string, string, poolNotes](3, "poolFields.Backoff", func(f *poolFields) *backoff { return &f.Backoff }, func(a, b backoff) bool { return a == b }),
	Noted:    NoteFieldAt[string, string, poolFields, backoff](0, "poolNotes.Backoff", func(n *poolNotes) *backoff { return &n.Backoff }, func(a, b backoff) bool { return a == b }),
}

// backoffField is the NoteField of each NodePool's back-off.
var backoffField = poolHandles.Noted

// poolUsage is the field of a NodePool's fields its NodeClaims' usage contributes to.
type poolUsage struct {
	CPU   int64
	Count int
}

// usage is a NodeClaim's usage of its NodePool.
type usage struct {
	CPU   int64
	Count int
}

func (u usage) Update(f poolUsage, prev usage) poolUsage {
	f.CPU += u.CPU - prev.CPU
	f.Count += u.Count - prev.Count
	return f
}

func (u usage) Equal(o usage) bool { return u == o }

// usageField is the field of a NodePool's fields its NodeClaims' usage contributes to.
// usageField is the handle of each NodePool's usage.
var usageField = poolHandles.Usage

// usageOn is usageField of a store of Node objects keyed by K: a Field names its store's key and object, so each kind
// of store whose Derived fields are a poolFields has its own handle on them.
func usageOn[K comparable]() Field[K, *corev1.Node, poolFields, poolNotes, poolUsage] {
	return FieldAt[K, *corev1.Node, poolNotes](0, "poolFields.poolUsage", func(f *poolFields) *poolUsage { return &f.poolUsage }, func(a, b poolUsage) bool { return a == b })
}

type (
	nodeClaimEntry = Entry[*corev1.Node, struct{}, struct{}]
	nodeClaimStore = Store[types.NamespacedName, *corev1.Node, struct{}, struct{}]
	pools          = Store[string, string, poolFields, poolNotes]
)

func nodeClaim(name, pool string, rv uint64, cpu string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:            name,
			UID:             types.UID(name),
			ResourceVersion: strconv.FormatUint(rv, 10),
			Labels:          map[string]string{poolLabel: pool},
		},
		Status: corev1.NodeStatus{Capacity: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu)}},
	}
}

func poolOf(_ types.NamespacedName, e nodeClaimEntry) string {
	return e.Object.Labels[poolLabel]
}

func usageOf(_ types.NamespacedName, e nodeClaimEntry) usage {
	return usage{CPU: e.Object.Status.Capacity.Cpu().Value(), Count: 1}
}

func newNodeClaims() *nodeClaimStore {
	return objectStore[types.NamespacedName, *corev1.Node, struct{}, struct{}]()
}

func newPools(opts ...StoreOption) *pools {
	return NewStore[string, string, poolFields, poolNotes](opts...)
}

// newStores returns an object store of NodeClaims, and a synthetic store of their usage of each NodePool derived from
// it, built with opts too.
func newStores(opts ...StoreOption) (*nodeClaimStore, *pools, *builtField[types.NamespacedName, string, string, poolFields, poolNotes, usage]) {
	nodeClaims := newNodeClaims()
	d := DeriverOf[string, string](nodeClaims.Reader, poolOf, usageOf, usageField)
	s := newPools(append(opts, WithDeriver(d))...)
	return nodeClaims, s, d.in(s)
}

// sourcesOf returns the keys of the sources that contribute to key, from the Deriver's records.
func sourcesOf[K1, K2 comparable, O2, D2, N2, C any](d *builtField[K1, K2, O2, D2, N2, C], key K2) []K1 {
	d.to.lock()
	defer d.to.unlock()
	var sources []K1
	for k, s := range d.slots {
		if r, ok := s.counted(); ok && r.has(key) {
			sources = append(sources, k)
		}
	}
	return sources
}

func fields[K comparable, O, D, N any](s *Store[K, O, D, N], key K) D {
	e, _ := s.Get(key)
	return e.Derived
}

func notes[K comparable, O, D, N any](s *Store[K, O, D, N], key K) N {
	e, _ := s.Get(key)
	return e.Notes
}

// cpuAndCount matches poolFields with cpu and count, whatever they hold.
func cpuAndCount(cpu int64, count int) OmegaMatcher {
	return And(HaveField("CPU", cpu), HaveField("Count", count))
}

// newZeroStores returns NodeClaims that contribute zero fields to their NodePools.
func newZeroStores() (*nodeClaimStore, *pools) {
	nodeClaims := newNodeClaims()
	s := newPools(WithDeriver(DeriverOf[string, string](nodeClaims.Reader, poolOf, func(types.NamespacedName, nodeClaimEntry) usage { return usage{} }, usageField)))
	return nodeClaims, s
}

type clusterFields struct{ CPU int64 }

type poolCPU int64

func (c poolCPU) Update(f int64, prev poolCPU) int64 {
	return f + int64(c-prev)
}

func (c poolCPU) Equal(o poolCPU) bool { return c == o }

var cpuField = FieldAt[string, string, struct{}](0, "clusterFields.CPU", func(f *clusterFields) *int64 { return &f.CPU }, func(a, b int64) bool { return a == b })

// counted counts its Update calls, those on the zero counted that remove a source apart, to check how a Deriver
// dispatches.
type counted struct {
	Name string
	CPU  int64
}

type dispatches struct{ Updates, Removes, CPU int64 }

// dispatchFields holds the dispatches a Deriver counts, the one field its counted contributions write.
type dispatchFields struct{ dispatches }

var dispatchesField = FieldAt[string, string, struct{}](0, "dispatchFields.dispatches", func(f *dispatchFields) *dispatches { return &f.dispatches },
	func(a, b dispatches) bool { return a == b })

func (c counted) Update(f dispatches, prev counted) dispatches {
	if c.Name == "" {
		f.Removes++
	} else {
		f.Updates++
	}
	f.CPU += c.CPU - prev.CPU
	return f
}

func (c counted) Equal(o counted) bool { return c == o }

var _ = ginkgo.Describe("Join", func() {
	ginkgo.It("should put a Node's name on its NodeClaim's entry", func() {
		nodes := objectStore[string, *corev1.Node, struct{}, struct{}]()
		nodeClaims := objectStore[string, *corev1.Node, linked, struct{}](WithDeriver(DeriverOf[string, *corev1.Node](nodes.Reader, func(_ string, e Entry[*corev1.Node, struct{}, struct{}]) string {
			if len(e.Object.OwnerReferences) == 0 {
				return ""
			}
			return e.Object.OwnerReferences[0].Name
		}, func(name string, _ Entry[*corev1.Node, struct{}, struct{}]) Value[string] {
			return Value[string]{V: name}
		}, FieldAt[string, *corev1.Node, struct{}](0, "linked.Node", func(f *linked) *string { return &f.Node }, func(a, b string) bool { return a == b }))))
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a", UID: "node-a", ResourceVersion: "3"}}
		put(nodes, node)
		Expect(fields(nodeClaims, "a").Node).To(BeEmpty(), "a Node without an owner reference linked")
		node = node.DeepCopy()
		node.ResourceVersion, node.OwnerReferences = "4", []metav1.OwnerReference{{Kind: "NodeClaim", Name: "a"}}
		put(nodes, node)
		Expect(fields(nodeClaims, "a").Node).To(Equal("node-a"), "the NodeClaim's linked Node")
		remove(nodes, types.NamespacedName{Name: "node-a"})
		Expect(fields(nodeClaims, "a").Node).To(BeEmpty(), "the NodeClaim's linked Node once the Node is gone")
	})
})

// linked is a NodeClaim's linked Node.
type linked struct{ Node string }

// linkedField is the field a Node contributes its name to.
var linkedField = FieldAt[string, string, struct{}](0, "linked.Node", func(f *linked) *string { return &f.Node }, func(a, b string) bool { return a == b })

var _ = ginkgo.Describe("Store", func() {
	ginkgo.It("should drop a key once nothing contributes", func() {
		nodeClaims, s := newZeroStores()
		put(nodeClaims, nodeClaim("a", "x", 1, "0"))
		put(nodeClaims, nodeClaim("b", "x", 2, "0"))
		remove(nodeClaims, types.NamespacedName{Name: "a"})
		_, ok := s.Get("x")
		Expect(ok).To(BeTrue(), "dropped the key while a NodeClaim still contributes to it, even though its fields are zero")
		remove(nodeClaims, types.NamespacedName{Name: "b"})
		_, ok = s.Get("x")
		Expect(ok).To(BeFalse(), "fields once nothing is left, want none")
	})
	ginkgo.It("should not change entries once read", func() {
		nodeClaims, s, _ := newStores()
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		read, _ := s.Get("x")
		put(nodeClaims, nodeClaim("b", "x", 2, "4"))
		Expect(read.Derived).To(Equal(poolFields{poolUsage: poolUsage{CPU: 2, Count: 1}}), "fields read before later changes")
	})
	ginkgo.It("should notify on change", func() {
		nodeClaims, s, _ := newStores()
		type note struct {
			key      string
			old, new int64
		}
		var notes []note
		s.subscribe(func(c entryChange[string, string, poolFields, poolNotes]) {
			notes = append(notes, note{c.Key, c.Old.Derived.CPU, c.New.Derived.CPU})
		})
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		put(nodeClaims, nodeClaim("a", "x", 2, "2"))
		put(nodeClaims, nodeClaim("a", "y", 3, "2"))
		Expect(notes).To(Equal([]note{{"x", 0, 2}, {"x", 2, 0}, {"y", 0, 2}}), "want x, then x and y for the move, and nothing for changes that keep the fields")
	})
	ginkgo.It("should notify an entry added or removed with zero fields", func() {
		nodeClaims, s := newZeroStores()
		var changes []entryChange[string, string, poolFields, poolNotes]
		unsubscribe := s.subscribe(func(c entryChange[string, string, poolFields, poolNotes]) {
			// The slots the change replaced and stored are the store's own, so only what a subscriber reads is compared.
			changes = append(changes, entryChange[string, string, poolFields, poolNotes]{Key: c.Key, Old: c.Old, New: c.New, Existed: c.Existed, Exists: c.Exists})
		})
		put(nodeClaims, nodeClaim("a", "x", 1, "0"))
		remove(nodeClaims, types.NamespacedName{Name: "a"})
		want := []entryChange[string, string, poolFields, poolNotes]{
			{Key: "x", Exists: true},
			{Key: "x", Existed: true},
		}
		Expect(changes).To(Equal(want))
		unsubscribe()
		put(nodeClaims, nodeClaim("b", "x", 2, "1"))
		Expect(changes).To(HaveLen(len(want)), "notified after unsubscribing")
	})
	ginkgo.It("should apply what its source holds and follow it on Start", func() {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		from := statetest.NewUnsyncedObjects()
		from.Put(nodeClaim("a", "x", 1, "2"))
		from.Put(nodeClaim("b", "x", 2, "4"))
		nodeClaims := objectStoreOf[types.NamespacedName, *corev1.Node, struct{}, struct{}](from)
		s := newPools(WithDeriver(DeriverOf[string, string](nodeClaims.Reader, poolOf, usageOf, usageField)))
		var mu sync.Mutex
		var changed []string
		s.subscribe(func(c entryChange[string, string, poolFields, poolNotes]) {
			mu.Lock()
			defer mu.Unlock()
			changed = append(changed, c.Key)
		})
		Expect(s.Synced()).To(BeFalse(), "the derived store is synced before its source synced")
		go func() { _ = nodeClaims.Start(ctx) }()
		from.SetSynced()
		Eventually(s.Synced).WithTimeout(10*time.Second).WithPolling(10*time.Millisecond).Should(BeTrue(), "the store didn't sync")
		Expect(fields(s, "x")).To(cpuAndCount(6, 2), "x after Start")
		from.Remove(namedNodeClaim("a"))
		Expect(fields(s, "x")).To(cpuAndCount(4, 1), "x after the source dropped a")
		mu.Lock()
		defer mu.Unlock()
		Expect(changed).To(Equal([]string{"x", "x", "x"}), "want x for each NodeClaim the source held and x for the removal")
	})
	ginkgo.It("should build one Deriver into any number of stores, each its own, and panic on one built twice into a store, or of other types", func() {
		nodeClaims := newNodeClaims()
		d := DeriverOf[string, string](nodeClaims.Reader, poolOf, usageOf, usageField)
		first, second := newPools(WithDeriver(d)), newPools(WithDeriver(d))
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		Expect(fields(first, "x")).To(cpuAndCount(2, 1))
		Expect(fields(second, "x")).To(cpuAndCount(2, 1))
		_, _, ok := d.in(first).issue(types.NamespacedName{Name: "h"}, []string{"x"}, func(usage, bool) usage { return usage{CPU: 1, Count: 1} },
			time.Minute, nil, func(string, Entry[string, poolFields, poolNotes]) bool { return true })
		Expect(ok).To(BeTrue())
		Expect(fields(first, "x")).To(cpuAndCount(3, 2), "the store holding")
		Expect(fields(second, "x")).To(cpuAndCount(2, 1), "a store the hold isn't in")
		Expect(func() { d.in(newPools()) }).To(PanicWith(ContainSubstring("didn't build it into")))
		Expect(func() { newPools(WithDeriver(d), WithDeriver(d)) }).To(PanicWith(ContainSubstring("twice")))
		Expect(func() { NewStore[string, int, poolFields, poolNotes](WithDeriver(d)) }).To(PanicWith(ContainSubstring("doesn't configure a store")))
	})
	ginkgo.It("should hold an entry while it's fed or contributed to", func() {
		nodeClaims := newNodeClaims()
		s := NewStore[string, string, poolFields, poolNotes](WithDeriver(DeriverOf[string, string](nodeClaims.Reader, poolOf, usageOf, usageField)))
		s.Feed("x", "fed")
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		e, ok := s.Get("x")
		Expect(ok).To(BeTrue())
		Expect(e.Object).To(Equal("fed"))
		s.Feed("x", "")
		e, ok = s.Get("x")
		Expect(ok).To(BeTrue(), "x once unfed while a contributes to it")
		Expect(e.Object).To(BeZero(), "an entry that exists by its contributions, want the zero object")
		remove(nodeClaims, types.NamespacedName{Name: "a"})
		_, ok = s.Get("x")
		Expect(ok).To(BeFalse(), "x once neither fed nor contributed to")
		put(nodeClaims, nodeClaim("a", "x", 2, "2"))
		_, ok = s.Get("x")
		Expect(ok).To(BeTrue(), "x once contributed to again")
	})
	ginkgo.It("should panic on Feed of an object store", func() {
		Expect(func() { newNodeClaims().Feed(types.NamespacedName{Name: "a"}, nodeClaim("a", "x", 1, "1")) }).
			To(PanicWith(ContainSubstring("Feed of an object store")))
	})
	ginkgo.It("should panic on Start of a store from NewStore", func() {
		Expect(func() { _ = NewStore[string, string, struct{}, struct{}]().Start(ctx) }).
			To(PanicWith(ContainSubstring("Start of a store from NewStore")))
	})
	ginkgo.It("should panic on NewStore of a client.Object", func() {
		Expect(func() { NewStore[string, *corev1.Node, struct{}, struct{}]() }).
			To(PanicWith(ContainSubstring("a client.Object")))
		Expect(func() { NewStore[string, client.Object, struct{}, struct{}]() }).
			To(PanicWith(ContainSubstring("a client.Object")))
	})
})

var _ = ginkgo.Describe("Deriver", func() {
	ginkgo.It("should move contributions between keys", func() {
		nodeClaims, s, _ := newStores()
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		put(nodeClaims, nodeClaim("b", "x", 2, "4"))
		Expect(fields(s, "x")).To(cpuAndCount(6, 2), "x, want 6 cpu over 2 NodeClaims")
		put(nodeClaims, nodeClaim("a", "y", 3, "2"))
		Expect(fields(s, "x")).To(cpuAndCount(4, 1), "x after a moved")
		Expect(fields(s, "y")).To(cpuAndCount(2, 1), "y after a moved")
		put(nodeClaims, nodeClaim("a", "", 4, "2"))
		_, ok := s.Get("y")
		Expect(ok).To(BeFalse(), "y still has fields once its only NodeClaim stopped contributing")
	})
	ginkgo.It("should follow a synthetic store", func() {
		nodeClaims, s, _ := newStores()
		total := NewStore[string, string, clusterFields, struct{}](WithDeriver(DeriverOf[string, string](s.Reader, func(string, Entry[string, poolFields, poolNotes]) string { return "all" },
			func(_ string, e Entry[string, poolFields, poolNotes]) poolCPU { return poolCPU(e.Derived.CPU) }, cpuField)))
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		put(nodeClaims, nodeClaim("b", "y", 2, "4"))
		put(nodeClaims, nodeClaim("a", "x", 3, "8"))
		Expect(fields(total, "all").CPU).To(Equal(int64(12)), "total cpu")
		remove(nodeClaims, types.NamespacedName{Name: "a"})
		remove(nodeClaims, types.NamespacedName{Name: "b"})
		_, ok := total.Get("all")
		Expect(ok).To(BeFalse(), "total still has fields once nothing contributes")
	})
	ginkgo.It("should apply what its source held before it", func() {
		nodeClaims := newNodeClaims()
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		s := newPools(WithDeriver(DeriverOf[string, string](nodeClaims.Reader, poolOf, usageOf, usageField)))
		Expect(fields(s, "x")).To(cpuAndCount(2, 1), "x, want the NodeClaim the source held before the Deriver")
	})
	ginkgo.It("should converge under concurrent changes", func() {
		nodeClaims, s, _ := newStores()
		var wg sync.WaitGroup
		for w := range 4 {
			wg.Go(func() {
				for i := range 1000 {
					put(nodeClaims, nodeClaim(fmt.Sprintf("nc-%d", i%50), fmt.Sprintf("pool-%d", (i+w)%3), uint64(i*4+w+1), "1")) //nolint:gosec
				}
			})
		}
		wg.Wait()
		total, cpu := 0, int64(0)
		for i := range 3 {
			f := fields(s, fmt.Sprintf("pool-%d", i))
			total += f.Count
			cpu += f.CPU
		}
		Expect(total).To(Equal(50), "NodeClaims the NodePools count, want each of the 50 counted once")
		Expect(cpu).To(Equal(int64(50)), "cpu the NodePools count, want each of the 50 counted once")
	})
	ginkgo.It("should apply a touched key whose earlier change it hasn't been told of yet, as a sweep relies on", func() {
		nodeClaims := newNodeClaims()
		s := newPools(WithDeriver(DeriverOf[string, string](nodeClaims.Reader, poolOf, usageOf, usageField)))
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		// A change of a's object, committed on another goroutine that hasn't notified it yet.
		c := nodeClaims.s
		c.mu.Lock()
		c.objectLocked(types.NamespacedName{Name: "a"}, nodeClaim("a", "x", 2, "6"), true)
		c.pending = nil
		c.mu.Unlock()
		Expect(fields(s, "x").CPU).To(Equal(int64(2)), "before the change is applied")
		c.touch(types.NamespacedName{Name: "a"})
		Expect(fields(s, "x")).To(cpuAndCount(6, 1), "x after a touch, which compares a's entry with the one its record was computed from")
	})
	ginkgo.It("should dispatch Update, removing with the zero contribution", func() {
		nodeClaims := newNodeClaims()
		s := NewStore[string, string, dispatchFields, struct{}](WithDeriver(DeriverOf[string, string](nodeClaims.Reader, poolOf, func(_ types.NamespacedName, e nodeClaimEntry) counted {
			return counted{Name: e.Object.Name, CPU: e.Object.Status.Capacity.Cpu().Value()}
		}, dispatchesField)))
		var notes int
		s.subscribe(func(entryChange[string, string, dispatchFields, struct{}]) { notes++ })
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		Expect(fields(s, "x").dispatches).To(Equal(dispatches{Updates: 1, CPU: 2}), "x for a new object, want one Update")
		put(nodeClaims, nodeClaim("a", "x", 2, "4"))
		Expect(fields(s, "x").dispatches).To(Equal(dispatches{Updates: 2, CPU: 4}), "x once its contribution changed, want a second Update")
		before := notes
		put(nodeClaims, nodeClaim("a", "x", 3, "4"))
		Expect(fields(s, "x").dispatches).To(Equal(dispatches{Updates: 2, CPU: 4}), "x for an equal contribution, want no call")
		Expect(notes).To(Equal(before), "notes for an equal contribution, want none")
		put(nodeClaims, nodeClaim("a", "y", 4, "4"))
		Expect(fields(s, "y").dispatches).To(Equal(dispatches{Updates: 1, CPU: 4}), "y after a moved, want an Update")
		put(nodeClaims, nodeClaim("b", "x", 5, "1"))
		Expect(fields(s, "x").dispatches).To(Equal(dispatches{Updates: 1, CPU: 1}), "x once a left and b arrived: a's removal dropped the entry, b's Update rebuilt it")
		put(nodeClaims, nodeClaim("a", "", 6, "4"))
		_, ok := s.Get("y")
		Expect(ok).To(BeFalse(), "y once a's key became zero, want its removal to drop it")
		remove(nodeClaims, types.NamespacedName{Name: "b"})
		remove(nodeClaims, types.NamespacedName{Name: "b"})
		_, ok = s.Get("x")
		Expect(ok).To(BeFalse(), "x once b was forgotten twice")
	})
	ginkgo.It("should leave nothing behind in its target once removed", func() {
		nodeClaims := newNodeClaims()
		derived := []StoreOption{WithDeriver(DeriverOf[string, string](nodeClaims.Reader, poolOf, usageOf, usageField))}
		var removed []*Deriver[types.NamespacedName, string, string, poolFields, poolNotes, usage]
		for range 10 {
			d := DeriverOf[string, string](nodeClaims.Reader, poolOf, usageOf, usageField)
			derived, removed = append(derived, WithDeriver(d)), append(removed, d)
		}
		s := newPools(derived...)
		for _, df := range removed {
			d := df.in(s)
			_, _, ok := d.issue(types.NamespacedName{Name: "h"}, []string{"x"}, func(usage, bool) usage { return usage{CPU: 1, Count: 1} },
				time.Minute, nil, func(string, Entry[string, poolFields, poolNotes]) bool { return true })
			Expect(ok).To(BeTrue())
			d.Remove()
		}
		Expect(fields(s, "x")).To(cpuAndCount(0, 0), "x once the holds' Derivers were removed")
		s.s.mu.Lock()
		defer s.s.mu.Unlock()
		Expect(s.s.sources).To(HaveLen(1), "sources once ten Derivers were built and removed, want only the one that stays")
	})
	// A source key deleted while the sweep of a store's Deriver, as it's built, computes its contribution: the store
	// doesn't resurrect the deleted key from the sweep's stale read.
	ginkgo.It("should drop a key deleted during its sweep", func() {
		nodeClaims := newNodeClaims()
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		put(nodeClaims, nodeClaim("b", "x", 2, "4"))
		deleted := false
		s := newPools(WithDeriver(DeriverOf[string, string](nodeClaims.Reader, poolOf, func(k types.NamespacedName, e nodeClaimEntry) usage {
			if k.Name == "a" && !deleted {
				deleted = true
				remove(nodeClaims, types.NamespacedName{Name: "a"})
			}
			return usageOf(k, e)
		}, usageField)))
		Expect(s.Synced()).To(BeTrue(), "the derived store isn't synced once its sweep finished over a synced source")
		Expect(fields(s, "x")).To(cpuAndCount(4, 1), "x, want only b's 4 cpu: a was deleted while the sweep computed it")
	})
})

var _ = ginkgo.Describe("Close", func() {
	ginkgo.It("should stop following the source, the Derivers into the store and its timers, and leave its entries", func() {
		clk := clock.NewFakeClock(time.Now())
		nodeClaims := objectStore[types.NamespacedName, *corev1.Node, struct{}, struct{}](WithClock(clk))
		df := DeriverOf[string, string](nodeClaims.Reader, poolOf, usageOf, usageField)
		s := NewStore[string, string, poolFields, poolNotes](WithClock(clk), WithDeriver(df))
		built := df.in(s)
		hold := func() {
			ginkgo.GinkgoHelper()
			_, _, ok := built.issue(types.NamespacedName{Name: "h"}, []string{"x"}, func(usage, bool) usage { return usage{CPU: 1, Count: 1} },
				time.Minute, nil, func(string, Entry[string, poolFields, poolNotes]) bool { return true })
			Expect(ok).To(BeTrue())
		}
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		hold()
		Expect(clk.Waiters()).To(Equal(1), "want the hold's expiry timer")

		nodeClaims.Close()
		s.Close()
		Expect(clk.HasWaiters()).To(BeFalse(), "kept a timer on the clock once closed")
		put(nodeClaims, nodeClaim("b", "x", 2, "4"))
		_, ok := nodeClaims.Get(types.NamespacedName{Name: "b"})
		Expect(ok).To(BeFalse(), "followed its source once closed")
		Expect(fields(s, "x")).To(cpuAndCount(3, 2), "want what the Deriver and the hold counted when it closed")
		hold()
		Expect(clk.HasWaiters()).To(BeFalse(), "armed a timer once closed")
		nodeClaims.Close()
		s.Close()
	})
	ginkgo.It("should drop every subscriber, so a Deriver from it into another store stops updating", func() {
		cpus := NewStore[string, int64, struct{}, struct{}]()
		s := newPools(WithDeriver(DeriverOf[string, string](cpus.Reader, func(string, Entry[int64, struct{}, struct{}]) string { return "x" },
			func(_ string, e Entry[int64, struct{}, struct{}]) Sum[int] { return Sum[int]{N: int(e.Object)} },
			poolHandles.Claims)))
		var notes int
		note := func(entryChange[string, int64, struct{}, struct{}]) { notes++ }
		cpus.subscribe(note)
		cpus.Feed("a", 2)
		Expect(fields(s, "x").Claims).To(Equal(2))
		Expect(notes).To(Equal(1))

		cpus.Close()
		cpus.subscribe(note)
		cpus.s.mu.Lock()
		Expect(cpus.s.subscribers).To(BeEmpty(), "subscribers of the closed store, once subscribed to")
		cpus.s.mu.Unlock()
		cpus.Feed("a", 5)
		Expect(fields(s, "x").Claims).To(Equal(2), "x once its source closed, want what it held")
		Expect(notes).To(Equal(1), "notes once the store closed, want none")
	})
})

var _ = ginkgo.Describe("ObjectStore relist", func() {
	ginkgo.It("should heal the events it missed for a key", func() {
		nodeClaims, s, usage := newStores()
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		put(nodeClaims, nodeClaim("b", "x", 2, "4"))
		put(nodeClaims, nodeClaim("z", "y", 3, "1"))
		relist(nodeClaims, []*corev1.Node{nodeClaim("b", "x", 2, "4"), nodeClaim("c", "x", 3, "8")}, sourcesOf(usage, "x"))
		Expect(fields(s, "x")).To(cpuAndCount(12, 2), "x, want b's 4 and c's 8 cpu once a is left out of the listing")
		relist(nodeClaims, []*corev1.Node(nil), sourcesOf(usage, "x"))
		_, ok := s.Get("x")
		Expect(ok).To(BeFalse(), "x still has fields once the listing is empty")
		Expect(fields(s, "y").Count).To(Equal(1), "y, want z, which is out of the relist's scope")
	})
})

var _ = ginkgo.Describe("Reader", func() {
	ginkgo.It("should return the store's own object from every read", func() {
		pool := IndexOn(func(_ types.NamespacedName, e nodeClaimEntry) []string {
			return []string{e.Object.Labels[poolLabel]}
		})
		nodeClaims := objectStore[types.NamespacedName, *corev1.Node, struct{}, struct{}](WithIndex(pool))
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		put(nodeClaims, nodeClaim("b", "y", 2, "2"))
		key := types.NamespacedName{Name: "a"}
		held, ok := nodeClaims.Get(key)
		Expect(ok).To(BeTrue())
		again, _ := nodeClaims.Get(key)
		Expect(again.Object).To(BeIdenticalTo(held.Object), "Get, want the store's own object")
		unheld, _ := nodeClaims.Get(key, WithoutPermits())
		Expect(unheld.Object).To(BeIdenticalTo(held.Object), "Get WithoutPermits, want the store's own object")
		for k, e := range nodeClaims.List() {
			shared, _ := nodeClaims.Get(k)
			Expect(e.Object).To(BeIdenticalTo(shared.Object), "List copied %s", k)
		}
		for k, e := range nodeClaims.List(WithoutPermits()) {
			shared, _ := nodeClaims.Get(k)
			Expect(e.Object).To(BeIdenticalTo(shared.Object), "List WithoutPermits copied %s", k)
		}
		var names []string
		for _, e := range pool.List(nodeClaims.Reader, "x") {
			Expect(e.Object).To(BeIdenticalTo(held.Object), "an Index's List copied")
			names = append(names, e.Object.Name)
		}
		for _, e := range pool.List(nodeClaims.Reader, "x", WithoutPermits()) {
			Expect(e.Object).To(BeIdenticalTo(held.Object), "an Index's List WithoutPermits copied")
		}
		Expect(names).To(Equal([]string{"a"}))
	})
	ginkgo.It("should return a synthetic object without DeepCopy as it is", func() {
		names := NewStore[string, string, struct{}, struct{}]()
		names.Feed("x", "x")
		e, ok := names.Get("x")
		Expect(ok).To(BeTrue())
		Expect(e.Object).To(Equal("x"))
	})
})

// lazy caches its String in an atomic, as scheduling.Requirement does.
type lazy struct {
	v      string
	cached *atomic.Pointer[string]
}

func (l lazy) String() string {
	if s := l.cached.Load(); s != nil {
		return *s
	}
	s := "lazy:" + l.v
	l.cached.Store(&s)
	return s
}

var _ = ginkgo.Describe("NewStore WithEqual", func() {
	ginkgo.It("should compare a fed object with the one held by its func, not reflection", func() {
		s := NewStore[string, lazy, struct{}, struct{}](WithEqual(func(a, b lazy) bool { return a.v == b.v }))
		ginkgo.DeferCleanup(s.Close)
		var changes atomic.Int32
		ginkgo.DeferCleanup(s.subscribe(func(entryChange[string, lazy, struct{}, struct{}]) { changes.Add(1) }))
		held := lazy{v: "a", cached: &atomic.Pointer[string]{}}
		s.Feed("x", held)
		Expect(changes.Load()).To(BeEquivalentTo(1))
		s.Feed("x", lazy{v: "a", cached: &atomic.Pointer[string]{}})
		Expect(changes.Load()).To(BeEquivalentTo(1), "an equal object with another cache, which reflection calls unequal")
		e, _ := s.Get("x")
		Expect(e.Object.cached).To(BeIdenticalTo(held.cached), "the held object, kept")
		s.Feed("x", lazy{v: "b", cached: &atomic.Pointer[string]{}})
		Expect(changes.Load()).To(BeEquivalentTo(2))
	})
	ginkgo.It("should feed a shared value while another goroutine prints it, without reading its cache", func() {
		s := NewStore[string, lazy, struct{}, struct{}](WithEqual(func(a, b lazy) bool { return a.v == b.v }))
		ginkgo.DeferCleanup(s.Close)
		// Two equal values with their own caches, fed in turn, so a DeepEqual can't short-circuit on one pointer: it
		// would read the cache of the value held while another goroutine's String writes it.
		shared := []lazy{{v: "a", cached: &atomic.Pointer[string]{}}, {v: "a", cached: &atomic.Pointer[string]{}}}
		var wg sync.WaitGroup
		for g := range 8 {
			wg.Go(func() {
				for i := range 100 {
					v := shared[(g+i)%2]
					v.cached.Store(nil)
					_ = v.String()
					s.Feed("x", v)
				}
			})
		}
		wg.Wait()
	})
	ginkgo.It("should panic on a WithEqual of another type", func() {
		Expect(func() {
			NewStore[string, lazy, struct{}, struct{}](WithEqual(func(a, b string) bool { return a == b }))
		}).To(Panic())
	})
})

// issue is Issue of a permit that ends ttl from now on the store's clock, never for a ttl that isn't positive, as an
// Issuer's caller computes its Until.
func (d *builtField[K1, K2, O2, D2, N2, C]) issue(source K1, keys []K2, value func(real C, exists bool) C, ttl time.Duration,
	replacing []K1, admit func(key K2, e Entry[O2, D2, N2]) bool) (*Permit, K2, bool) {
	return d.Issue(source, keys, value, d.untilAfter(ttl), replacing, admit)
}

// issueEach is IssueEach of permits that end ttl from now, as issue is.
func (d *builtField[K1, K2, O2, D2, N2, C]) issueEach(sources iter.Seq[K1], keys []K2, value func(real C, exists bool) C, ttl time.Duration,
	replacing []K1, admit func(key K2, e Entry[O2, D2, N2]) bool) []*Permit {
	return d.IssueEach(sources, keys, value, d.untilAfter(ttl), replacing, admit)
}

func (d *builtField[K1, K2, O2, D2, N2, C]) untilAfter(ttl time.Duration) time.Time {
	if ttl <= 0 {
		return time.Time{}
	}
	return d.to.now().Add(ttl)
}

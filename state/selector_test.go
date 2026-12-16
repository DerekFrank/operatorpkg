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
	"fmt"
	"maps"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"

	ginkgo "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
)

// selecting is a source that selects targets: Selectors, ORed label selectors, or Name, a name of a
// Containing selector, and the CPU it contributes to each.
type selecting struct {
	Selectors []string
	Name      string
	CPU       int64
	Launched  bool
}

type (
	selectingStore = Store[string, selecting, struct{}, struct{}]
	targetStore    = Store[string, *corev1.Node, poolFields, poolNotes]
	targetEntry    = Entry[*corev1.Node, poolFields, poolNotes]
)

// targetUsage and targetClaims are the targets' handles on the usage and claims of their poolFields.
var (
	targetUsage  = usageOn[string]()
	targetClaims = fieldAt[string, *corev1.Node, poolNotes](2, "poolFields.Claims", func(f *poolFields) *int { return &f.Claims }, func(a, b int) bool { return a == b })
)

// target is a Node named name, at rv, of labels "k=v,k=v".
func target(name string, rv int, labelText string) *corev1.Node {
	l := map[string]string{}
	if labelText != "" {
		for kv := range strings.SplitSeq(labelText, ",") {
			k, v, _ := strings.Cut(kv, "=")
			l[k] = v
		}
	}
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(name), ResourceVersion: fmt.Sprint(rv), Labels: l}}
}

func targetLabels(_ string, e targetEntry) map[string]string { return e.Object.Labels }

func parsed(texts []string) []labels.Selector {
	selectors := make([]labels.Selector, 0, len(texts))
	for _, t := range texts {
		s, err := labels.Parse(t)
		if err != nil {
			panic(err)
		}
		selectors = append(selectors, s)
	}
	return selectors
}

// labelSelected returns a source's label selector over idx's store.
func labelSelected(idx *LabelIndex[string, *corev1.Node, poolFields, poolNotes]) func(string, Entry[selecting, struct{}, struct{}]) GenericSelector[string] {
	return func(_ string, e Entry[selecting, struct{}, struct{}]) GenericSelector[string] {
		return MatchingLabels(idx, everyNode{}, parsed(e.Object.Selectors)...)
	}
}

func selectingUsage(_ string, e Entry[selecting, struct{}, struct{}]) launchUsage {
	return launchUsage{usage: usage{CPU: e.Object.CPU, Count: 1}, launched: e.Object.Launched}
}

// newSelected returns sources, and targets whose labels idx indexes, with the Derivers derived builds of them into
// targets.
func newSelected(derived ...func(*selectingStore, *LabelIndex[string, *corev1.Node, poolFields, poolNotes]) *Deriver[string, string, *corev1.Node, poolFields, poolNotes, launchUsage]) (*selectingStore, *targetStore, *LabelIndex[string, *corev1.Node, poolFields, poolNotes]) {
	sources, idx := NewStore[string, selecting, struct{}, struct{}](), LabelIndexOn[string, *corev1.Node, poolFields, poolNotes]()
	opts := []StoreOption{WithIndex(idx)}
	for _, d := range derived {
		opts = append(opts, WithDeriver(d(sources, idx)))
	}
	return sources, objectStore[string, *corev1.Node, poolFields, poolNotes](opts...), idx
}

// labelUsage is the Deriver of each source's usage onto the targets its label selectors select.
// launchedUsage is a source's usage once it has launched, and nothing before: what a permit field's source
// contributes, which replaces its hold once it counts.
func launchedUsage(k string, e Entry[selecting, struct{}, struct{}]) launchUsage {
	if !e.Object.Launched {
		return launchUsage{}
	}
	return selectingUsage(k, e)
}

func labelUsage(sources *selectingStore, idx *LabelIndex[string, *corev1.Node, poolFields, poolNotes]) *Deriver[string, string, *corev1.Node, poolFields, poolNotes, launchUsage] {
	return DeriverOf[string, *corev1.Node](sources.Reader, labelSelected(idx), selectingUsage, targetUsage)
}

// selectingValue is a source's object as a subset value, compared field by field.
type selectingValue struct{ selecting }

func (s selectingValue) Equal(o selectingValue) bool {
	return slices.Equal(s.Selectors, o.Selectors) && s.Name == o.Name && s.CPU == o.CPU
}

// builtFrom is a labelFilter that keeps every entry, and holds the value its selector was built from.
type builtFrom struct{ built *selecting }

func (builtFrom) Equal(builtFrom) bool             { return true }
func (builtFrom) Matches(string, targetEntry) bool { return true }
func (builtFrom) Reads() []any                     { return nil }

// everyNode is the labelFilter that keeps every target.
type everyNode struct{}

func (everyNode) Equal(everyNode) bool             { return true }
func (everyNode) Matches(string, targetEntry) bool { return true }
func (everyNode) Reads() []any                     { return nil }

// unblocked is a labelFilter that keeps the targets not annotated blocked, which it reads through blocked, an index of
// the annotation's value, as a DaemonSet's filter reads a Node's taints.
type unblocked struct {
	blocked *Index[string, *corev1.Node, poolFields, poolNotes, string]
}

func (f unblocked) Equal(o unblocked) bool { return f.blocked == o.blocked }
func (unblocked) Matches(_ string, e targetEntry) bool {
	return e.Object.Annotations["blocked"] != "true"
}
func (f unblocked) Reads() []any { return []any{f.blocked} }

// readsOther is a labelFilter whose Reads names something other than an *Index.
type readsOther struct{}

func (readsOther) Equal(readsOther) bool            { return true }
func (readsOther) Matches(string, targetEntry) bool { return true }
func (readsOther) Reads() []any                     { return []any{"not an index"} }

// usageAt returns the usage target holds, or the zero usage for none.
func usageAt(s *targetStore, name string) poolUsage { return fields(s, name).poolUsage }

var _ = ginkgo.Describe("GenericSelector", func() {
	ginkgo.It("should contribute to a target created after the selector, in the target's own write", func() {
		sources, targets, _ := newSelected(labelUsage)
		sources.Feed("ds", selecting{Selectors: []string{"zone=a"}, CPU: 2})
		put(targets, target("n1", 1, "zone=a"))
		Expect(usageAt(targets, "n1")).To(Equal(poolUsage{CPU: 2, Count: 1}))

		var seen []poolUsage
		stop := targets.subscribe(func(c entryChange[string, *corev1.Node, poolFields, poolNotes]) {
			if c.Key == "n2" && c.Exists {
				seen = append(seen, c.New.Derived.poolUsage)
			}
		})
		put(targets, target("n2", 1, "zone=a"))
		stop()
		Expect(usageAt(targets, "n2")).To(Equal(poolUsage{CPU: 2, Count: 1}), "a new target the selector matches")
		Expect(seen).To(Equal([]poolUsage{{CPU: 2, Count: 1}}), "one change, with the contribution, in the commit of the target's own write")
		put(targets, target("n3", 1, "zone=b"))
		Expect(usageAt(targets, "n3")).To(Equal(poolUsage{}), "a new target the selector doesn't match")
	})
	ginkgo.It("should flip a target's membership both ways as it relabels", func() {
		sources, targets, _ := newSelected(labelUsage)
		sources.Feed("in", selecting{Selectors: []string{"zone in (a,b)"}, CPU: 1})
		sources.Feed("notin", selecting{Selectors: []string{"zone notin (a)"}, CPU: 10})
		sources.Feed("absent", selecting{Selectors: []string{"!gpu"}, CPU: 100})
		sources.Feed("or", selecting{Selectors: []string{"gpu", "zone=c"}, CPU: 1000})
		put(targets, target("n", 1, "zone=a"))
		Expect(usageAt(targets, "n").CPU).To(Equal(int64(101)), "in and absent")
		put(targets, target("n", 2, "zone=c"))
		Expect(usageAt(targets, "n").CPU).To(Equal(int64(1110)), "left in, joined notin and or")
		put(targets, target("n", 3, "zone=b,gpu=true"))
		Expect(usageAt(targets, "n").CPU).To(Equal(int64(1011)), "joined in, left absent, kept notin and or")
		put(targets, target("n", 4, "zone=a"))
		Expect(usageAt(targets, "n").CPU).To(Equal(int64(101)), "back where it started")
		remove(targets, types.NamespacedName{Name: "n"})
		put(targets, target("n", 5, ""))
		Expect(usageAt(targets, "n").CPU).To(Equal(int64(110)), "a target with no labels: notin and absent")
	})
	ginkgo.It("should re-resolve a source whose selector changes, and leave an equal one as it was", func() {
		sources, targets, _ := newSelected(labelUsage)
		put(targets, target("a", 1, "zone=a"))
		put(targets, target("b", 1, "zone=b"))
		sources.Feed("ds", selecting{Selectors: []string{"zone=a"}, CPU: 1})
		Expect([]int64{usageAt(targets, "a").CPU, usageAt(targets, "b").CPU}).To(Equal([]int64{1, 0}))
		sources.Feed("ds", selecting{Selectors: []string{"zone=b"}, CPU: 1})
		Expect([]int64{usageAt(targets, "a").CPU, usageAt(targets, "b").CPU}).To(Equal([]int64{0, 1}))
		sources.Feed("ds", selecting{Selectors: []string{"zone=b"}, CPU: 3})
		Expect([]int64{usageAt(targets, "a").CPU, usageAt(targets, "b").CPU}).To(Equal([]int64{0, 3}), "an equal selector, a new value")
		sources.Feed("ds", selecting{})
		Expect([]int64{usageAt(targets, "a").CPU, usageAt(targets, "b").CPU}).To(Equal([]int64{0, 0}), "a source gone")
	})
	ginkgo.It("should keep no superseded object to compare a subset with after a write of Derived fields alone, once the object is written", func() {
		// A Deriver from the targets onto themselves, of a subset their label alone moves, beside one from the
		// sources that writes their Derived fields alone.
		sources, idx := NewStore[string, selecting, struct{}, struct{}](), LabelIndexOn[string, *corev1.Node, poolFields, poolNotes]()
		targets := objectStore[string, *corev1.Node, poolFields, poolNotes](WithIndex(idx),
			WithDeriver(DeriverOf[string, *corev1.Node](sources.Reader, labelSelected(idx), selectingUsage, targetUsage)),
			WithDeriver(SelfDeriverOf(func(_ string, e targetEntry) Object[string] { return Object[string]{Object: e.Object.Labels["zone"]} },
				func(k string, _ Object[string]) string { return k },
				func(string, Object[string]) Sum[int] { return Sum[int]{N: 1} }, targetClaims)))
		var freed atomic.Int32
		first := target("a", 1, "zone=a")
		runtime.SetFinalizer(first, func(*corev1.Node) { freed.Add(1) })
		put(targets, first)
		sources.Feed("ds", selecting{Selectors: []string{"zone=a"}, CPU: 1})
		Expect(usageAt(targets, "a").CPU).To(Equal(int64(1)), "a write of the target's Derived fields alone")
		put(targets, target("a", 2, "zone=a"))
		Eventually(func() int32 {
			runtime.GC()
			return freed.Load()
		}).Should(Equal(int32(1)), "kept the object a write of an equal subset replaced, after a write of Derived fields alone")
		Expect(fields(targets, "a").Claims).To(Equal(1))
	})
	ginkgo.It("should keep no selector a source's later Equal one replaced, nor what it was built from", func() {
		sources, idx := NewStore[string, selecting, struct{}, struct{}](), LabelIndexOn[string, *corev1.Node, poolFields, poolNotes]()
		var freed atomic.Int32
		targets := objectStore[string, *corev1.Node, poolFields, poolNotes](WithIndex(idx), WithDeriver(DeriverOf[string, *corev1.Node](sources.Reader,
			func(_ string, e Entry[selecting, struct{}, struct{}]) GenericSelector[string] {
				// Each selector is built from a value of its own, as one of a source's object is: the first one's is followed.
				built := &selecting{Name: e.Object.Name}
				if built.Name == "first" {
					runtime.SetFinalizer(built, func(*selecting) { freed.Add(1) })
				}
				return MatchingLabels(idx, builtFrom{built: built}, parsed(e.Object.Selectors)...)
			}, selectingUsage, targetUsage)))
		put(targets, target("a", 1, "zone=a"))
		sources.Feed("ds", selecting{Selectors: []string{"zone=a"}, Name: "first", CPU: 1})
		sources.Feed("ds", selecting{Selectors: []string{"zone=a"}, CPU: 2})
		Expect(usageAt(targets, "a").CPU).To(Equal(int64(2)))
		Eventually(func() int32 {
			runtime.GC()
			return freed.Load()
		}).Should(Equal(int32(1)), "kept the selector an Equal one replaced")
	})
	ginkgo.It("should not equal a label selector that selects nothing to one that selects everything", func() {
		idx := LabelIndexOn[string, *corev1.Node, poolFields, poolNotes]()
		matching := func(s labels.Selector) GenericSelector[string] {
			return MatchingLabels(idx, everyNode{}, s)
		}
		nothing, everything := matching(labels.Nothing()), matching(labels.Everything())
		Expect(nothing.equal(everything)).To(BeFalse())
		Expect(everything.equal(nothing)).To(BeFalse())
		Expect(nothing.equal(matching(labels.Nothing()))).To(BeTrue())
		Expect(everything.equal(matching(labels.Everything()))).To(BeTrue())
	})
	ginkgo.It("should re-check a target whose value moves in an index its filter Reads, though its labels don't", func() {
		sources, idx := NewStore[string, selecting, struct{}, struct{}](), LabelIndexOn[string, *corev1.Node, poolFields, poolNotes]()
		blocked := IndexOn(func(_ string, e targetEntry) []string { return []string{e.Object.Annotations["blocked"]} })
		targets := objectStore[string, *corev1.Node, poolFields, poolNotes](WithIndex(idx), WithIndex(blocked),
			WithDeriver(DeriverOf[string, *corev1.Node](sources.Reader,
				func(_ string, e Entry[selecting, struct{}, struct{}]) GenericSelector[string] {
					return MatchingLabels(idx, unblocked{blocked: blocked}, parsed(e.Object.Selectors)...)
				}, selectingUsage, targetUsage)))
		put(targets, target("a", 1, "zone=a"))
		sources.Feed("ds", selecting{Selectors: []string{"zone=a"}, CPU: 1})
		Expect(usageAt(targets, "a").CPU).To(Equal(int64(1)))
		annotated := target("a", 2, "zone=a")
		annotated.Annotations = map[string]string{"blocked": "true"}
		put(targets, annotated)
		Expect(usageAt(targets, "a").CPU).To(BeZero(), "a target the filter stopped keeping, its labels unchanged")
		put(targets, target("a", 3, "zone=a"))
		Expect(usageAt(targets, "a").CPU).To(Equal(int64(1)), "a target the filter keeps again")
	})
	ginkgo.It("should panic on a filter that Reads something other than an *Index", func() {
		idx := LabelIndexOn[string, *corev1.Node, poolFields, poolNotes]()
		Expect(func() { MatchingLabels(idx, readsOther{}, labels.Everything()).terms() }).To(PanicWith(ContainSubstring("isn't an *Index")))
	})
	ginkgo.It("should resolve a reverse lookup through the target's index, and follow its entries' values", func() {
		sources := NewStore[string, selecting, struct{}, struct{}]()
		mounts := IndexOn(func(_ string, e targetEntry) []string {
			if m := e.Object.Labels["mounts"]; m != "" {
				return strings.Split(m, ".")
			}
			return nil
		})
		targets := objectStore[string, *corev1.Node, poolFields, poolNotes](WithIndex(mounts), WithDeriver(DeriverOf[string, *corev1.Node](sources.Reader, func(k string, _ Entry[selecting, struct{}, struct{}]) GenericSelector[string] {
			return Containing(mounts, k)
		}, selectingUsage, targetUsage)))
		put(targets, target("pod1", 1, "mounts=v1.v2"))
		sources.Feed("v1", selecting{CPU: 1})
		sources.Feed("v2", selecting{CPU: 10})
		Expect(usageAt(targets, "pod1").CPU).To(Equal(int64(11)))
		put(targets, target("pod2", 1, "mounts=v2"))
		Expect(usageAt(targets, "pod2").CPU).To(Equal(int64(10)), "a new target that names v2")
		put(targets, target("pod1", 2, "mounts=v1"))
		Expect(usageAt(targets, "pod1").CPU).To(Equal(int64(1)), "a target that stopped naming v2")
		sources.Feed("v1", selecting{CPU: 5})
		Expect(usageAt(targets, "pod1").CPU).To(Equal(int64(5)), "a source's new value, to the keys it resolves to")
	})
	ginkgo.It("should share a reverse lookup's keys with its index as they grow past a slice's and shrink back, matching a recount", func() {
		r := rand.New(rand.NewPCG(3, 9)) //nolint:gosec // a seeded source makes failures reproducible
		sources := NewStore[string, selecting, struct{}, struct{}]()
		mounts := IndexOn(func(_ string, e targetEntry) []string {
			if m := e.Object.Labels["mounts"]; m != "" {
				return strings.Split(m, ".")
			}
			return nil
		})
		d := DeriverOf[string, *corev1.Node](sources.Reader, func(k string, _ Entry[selecting, struct{}, struct{}]) GenericSelector[string] {
			return Containing(mounts, k)
		}, selectingUsage, targetUsage)
		targets := objectStore[string, *corev1.Node, poolFields, poolNotes](WithIndex(mounts), WithDeriver(d))
		values := []string{"v1", "v2", "v3"}
		srcs, tgts := map[string]int64{}, map[string][]string{}
		for i := range 4000 {
			// The share of targets naming each value climbs and falls, so each one's keys cross keySetMax and keySetMin.
			share := 2 + 6*((i/800)%2)
			switch name := fmt.Sprint("t", r.IntN(150)); r.IntN(20) {
			case 0:
				v := values[r.IntN(len(values))]
				cpu := int64(r.IntN(4))
				if cpu == 0 {
					delete(srcs, v)
				} else {
					srcs[v] = cpu
				}
				sources.Feed(v, selecting{CPU: cpu})
			case 1:
				delete(tgts, name)
				remove(targets, types.NamespacedName{Name: name})
			default:
				var named []string
				for _, v := range values {
					if r.IntN(10) < share {
						named = append(named, v)
					}
				}
				tgts[name] = named
				put(targets, target(name, i+1, "mounts="+strings.Join(named, ".")))
			}
			if i%20 != 0 {
				continue
			}
			for name, named := range tgts {
				var want int64
				for _, v := range named {
					want += srcs[v]
				}
				Expect(usageAt(targets, name).CPU).To(Equal(want), "after step %d, target %s naming %v", i, name, named)
			}
			for v := range srcs {
				Expect(sameSet(d.in(targets).slots[v].real.keys, mounts.in(targets.s).lookup(v))).To(BeTrue(), "%s's record shares its index's keys, after step %d", v, i)
				Expect(d.in(targets).selected.pos).NotTo(HaveKey(v), "%s's record keeps no positions", v)
			}
		}
	})
	ginkgo.It("should build the Terms of only the indexes a selector registers on", func() {
		sources := NewStore[string, selecting, struct{}, struct{}]()
		mounts := IndexOn(func(_ string, e targetEntry) []string {
			if m := e.Object.Labels["mounts"]; m != "" {
				return strings.Split(m, ".")
			}
			return nil
		})
		zones := IndexOn(func(_ string, e targetEntry) []string {
			if z := e.Object.Labels["zone"]; z != "" {
				return []string{z}
			}
			return nil
		})
		targets := objectStore[string, *corev1.Node, poolFields, poolNotes](WithIndex(mounts), WithIndex(zones), WithDeriver(DeriverOf[string, *corev1.Node](sources.Reader, func(k string, _ Entry[selecting, struct{}, struct{}]) GenericSelector[string] {
			return Containing(mounts, k)
		}, selectingUsage, targetUsage)))
		watched := func() map[any]int {
			targets.s.mu.Lock()
			defer targets.s.mu.Unlock()
			return maps.Clone(targets.s.watched)
		}
		Expect(watched()).To(BeEmpty(), "no selector registers on any index")
		sources.Feed("v1", selecting{CPU: 1})
		sources.Feed("v2", selecting{CPU: 1})
		Expect(watched()).To(Equal(map[any]int{mounts: 2}), "each of v1's and v2's Terms, of mounts alone")
		Expect(watched()).NotTo(HaveKey(zones))
		put(targets, target("t", 1, "mounts=v1.v2,zone=a"))
		Expect(usageAt(targets, "t").CPU).To(Equal(int64(2)), "a write under a watched index touches its sources")
		sources.Feed("v1", selecting{})
		sources.Feed("v2", selecting{})
		Expect(watched()).To(BeEmpty(), "the selectors that registered went")
	})
	ginkgo.It("should match a recount over a random history of source and target writes", func() {
		r := rand.New(rand.NewPCG(7, 11)) //nolint:gosec // a seeded source makes failures reproducible
		selectorTexts := []string{"zone=a", "zone in (a,b)", "zone notin (a)", "zone", "!zone", "gpu", "!gpu,zone=b", ""}
		labelTexts := []string{"", "zone=a", "zone=b", "zone=c", "gpu=1", "zone=a,gpu=1", "zone=b,gpu=1"}
		for _, from := range []string{"the entry", "a subset"} {
			derived := labelUsage
			if from != "the entry" {
				derived = func(sources *selectingStore, idx *LabelIndex[string, *corev1.Node, poolFields, poolNotes]) *Deriver[string, string, *corev1.Node, poolFields, poolNotes, launchUsage] {
					return DeriverOf[string, *corev1.Node](SubsetOf(sources.Reader, func(_ string, e Entry[selecting, struct{}, struct{}]) selectingValue { return selectingValue{e.Object} }),
						func(_ string, t selectingValue) GenericSelector[string] {
							return MatchingLabels(idx, everyNode{}, parsed(t.Selectors)...)
						},
						func(_ string, t selectingValue) launchUsage {
							return launchUsage{usage: usage{CPU: t.CPU, Count: 1}}
						}, targetUsage)
				}
			}
			sources, targets, _ := newSelected(derived)
			srcs, tgts := map[string]selecting{}, map[string]map[string]string{}
			for i := range 1500 {
				switch name := fmt.Sprintf("x%d", r.IntN(8)); r.IntN(5) {
				case 0:
					delete(srcs, name)
					sources.Feed(name, selecting{})
				case 1, 2:
					var texts []string
					for range 1 + r.IntN(2) {
						texts = append(texts, selectorTexts[r.IntN(len(selectorTexts))])
					}
					s := selecting{Selectors: texts, CPU: 1 + int64(r.IntN(5))}
					srcs[name] = s
					sources.Feed(name, s)
				case 3:
					delete(tgts, name)
					remove(targets, types.NamespacedName{Name: name})
				default:
					n := target(name, i+1, labelTexts[r.IntN(len(labelTexts))])
					tgts[name] = n.Labels
					put(targets, n)
				}
				for name, l := range tgts {
					var want poolUsage
					for _, s := range srcs {
						for _, sel := range parsed(s.Selectors) {
							if sel.Matches(labels.Set(l)) {
								want.CPU += s.CPU
								want.Count++
								break
							}
						}
					}
					Expect(usageAt(targets, name)).To(Equal(want), "%s, after step %d, target %s of %v", from, i, name, l)
				}
			}
		}
	})
	ginkgo.It("should keep only the label keys a selector references, and drop them once none does", func() {
		var d *Deriver[string, string, *corev1.Node, poolFields, poolNotes, launchUsage]
		sources, targets, idx := newSelected(func(sources *selectingStore, idx *LabelIndex[string, *corev1.Node, poolFields, poolNotes]) *Deriver[string, string, *corev1.Node, poolFields, poolNotes, launchUsage] {
			d = labelUsage(sources, idx)
			return d
		})
		put(targets, target("n", 1, "zone=a,arch=amd64"))
		sources.Feed("ds", selecting{Selectors: []string{"zone=a"}, CPU: 1})
		targets.s.lock()
		Expect(idx.in(lookup[string]{targets.s}).watched).To(Equal(map[string]int{"zone": 1}))
		Expect(idx.in(lookup[string]{targets.s}).byPair).To(HaveKey(labelPair{Key: "zone", Value: "a"}))
		Expect(idx.in(lookup[string]{targets.s}).byPair).NotTo(HaveKey(labelPair{Key: "arch", Value: "amd64"}))
		targets.s.unlock()
		d.in(targets).Remove()
		targets.s.lock()
		Expect(idx.in(lookup[string]{targets.s}).watched).To(BeEmpty())
		Expect(idx.in(lookup[string]{targets.s}).byPair).To(BeEmpty())
		Expect(idx.in(lookup[string]{targets.s}).byKey).To(BeEmpty())
		targets.s.unlock()
		Expect(usageAt(targets, "n")).To(Equal(poolUsage{}), "a removed Deriver leaves nothing")
	})
})

// unheldCPUs returns the CPU each of keys counts WithoutPermits.
func unheldCPUs[K comparable, O any](targets *Store[K, O, poolFields, poolNotes], keys ...K) []int64 {
	var cpus []int64
	for _, k := range keys {
		e, _ := targets.Get(k, WithoutPermits())
		cpus = append(cpus, e.Derived.CPU)
	}
	return cpus
}

var _ = ginkgo.Describe("GenericSelector holds", func() {
	admitAll := func(string, targetEntry) bool { return true }
	ginkgo.It("should move a live hold with its source's selector edit, recomputing the old and the new targets", func() {
		var d *Deriver[string, string, *corev1.Node, poolFields, poolNotes, launchUsage]
		sources, targets, _ := newSelected(func(sources *selectingStore, idx *LabelIndex[string, *corev1.Node, poolFields, poolNotes]) *Deriver[string, string, *corev1.Node, poolFields, poolNotes, launchUsage] {
			d = DeriverOf[string, *corev1.Node](sources.Reader, labelSelected(idx), launchedUsage, targetUsage)
			return d
		})
		put(targets, target("a", 1, "zone=a"))
		put(targets, target("b", 1, "zone=b"))
		sources.Feed("nc", selecting{Selectors: []string{"zone=a"}, CPU: 1})
		_, _, ok := d.in(targets).issue("nc", []string{"a"}, func(launchUsage, bool) launchUsage { return launchUsage{usage: usage{CPU: 8, Count: 1}} }, 0, nil, admitAll)
		Expect(ok).To(BeTrue())
		Expect([]int64{usageAt(targets, "a").CPU, usageAt(targets, "b").CPU}).To(Equal([]int64{8, 0}), "the hold counts in place of the real 1")
		Expect(unheldCPUs(targets, "a", "b")).To(Equal([]int64{0, 0}), "without the hold, nothing: the source hasn't launched")
		sources.Feed("nc", selecting{Selectors: []string{"zone=b"}, CPU: 1})
		Expect([]int64{usageAt(targets, "a").CPU, usageAt(targets, "b").CPU}).To(Equal([]int64{0, 8}), "the hold moved with the selector")

		put(targets, target("a", 2, "zone=b"))
		Expect([]int64{usageAt(targets, "a").CPU, usageAt(targets, "b").CPU}).To(Equal([]int64{8, 8}), "and with a relabel that joins it")
		Expect(unheldCPUs(targets, "a", "b")).To(Equal([]int64{0, 0}), "without the hold, still nothing")
		sources.Feed("nc", selecting{Selectors: []string{"zone=b"}, CPU: 2, Launched: true})
		Expect([]int64{usageAt(targets, "a").CPU, usageAt(targets, "b").CPU}).To(Equal([]int64{2, 2}), "launched, the real contribution in place of the hold where the selector resolves")
		Expect(unheldCPUs(targets, "a", "b")).To(Equal([]int64{2, 2}), "launched, the same without holds")
	})
	ginkgo.It("should not admit a moved hold again", func() {
		var d *Deriver[string, string, *corev1.Node, poolFields, poolNotes, launchUsage]
		sources, targets, _ := newSelected(func(sources *selectingStore, idx *LabelIndex[string, *corev1.Node, poolFields, poolNotes]) *Deriver[string, string, *corev1.Node, poolFields, poolNotes, launchUsage] {
			d = DeriverOf[string, *corev1.Node](sources.Reader, labelSelected(idx), launchedUsage, targetUsage)
			return d
		})
		put(targets, target("a", 1, "zone=a"))
		put(targets, target("b", 1, "zone=b"))
		sources.Feed("nc", selecting{Selectors: []string{"zone=a"}, CPU: 1})
		admitted := map[string]int{}
		_, _, ok := d.in(targets).issue("nc", []string{"a"}, func(launchUsage, bool) launchUsage { return launchUsage{usage: usage{CPU: 8, Count: 1}} }, 0, nil,
			func(k string, _ targetEntry) bool { admitted[k]++; return k == "a" })
		Expect(ok).To(BeTrue())
		sources.Feed("nc", selecting{Selectors: []string{"zone=b"}, CPU: 1})
		Expect(usageAt(targets, "b").CPU).To(Equal(int64(8)), "held at b, which admit would refuse")
		Expect(admitted).To(Equal(map[string]int{"a": 1}), "admit ran at Reserve alone")
	})
	ginkgo.It("should re-resolve a planned hold once its source appears", func() {
		var d *Deriver[string, string, *corev1.Node, poolFields, poolNotes, launchUsage]
		sources, targets, _ := newSelected(func(sources *selectingStore, idx *LabelIndex[string, *corev1.Node, poolFields, poolNotes]) *Deriver[string, string, *corev1.Node, poolFields, poolNotes, launchUsage] {
			d = DeriverOf[string, *corev1.Node](sources.Reader, labelSelected(idx), launchedUsage, targetUsage)
			return d
		})
		put(targets, target("a", 1, "zone=a"))
		put(targets, target("b", 1, "zone=b"))
		_, _, ok := d.in(targets).issue("planned", []string{"a"}, func(launchUsage, bool) launchUsage { return launchUsage{usage: usage{CPU: 8, Count: 1}} }, 0, nil, admitAll)
		Expect(ok).To(BeTrue())
		put(targets, target("b", 2, "zone=a"))
		Expect([]int64{usageAt(targets, "a").CPU, usageAt(targets, "b").CPU}).To(Equal([]int64{8, 0}), "a planned hold keeps Reserve's keys")
		sources.Feed("planned", selecting{Selectors: []string{"zone=a"}, CPU: 1})
		Expect([]int64{usageAt(targets, "a").CPU, usageAt(targets, "b").CPU}).To(Equal([]int64{8, 8}), "its selector took over once it appeared")
	})
})

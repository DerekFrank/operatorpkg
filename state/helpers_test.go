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
	"strings"
	"time"

	ginkgo "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	"github.com/awslabs/operatorpkg/state/statetest"
)

// nodePods is what a Node's entry counts of the pods bound to it.
type nodePods struct {
	Pods    int
	Pending int
}

var nodePodsFields = struct {
	Pods    Field[nodePods, int]
	Pending Field[nodePods, int]
}{
	Pods:    FieldAt(0, "nodePods.Pods", func(f *nodePods) *int { return &f.Pods }, func(a, b int) bool { return a == b }),
	Pending: FieldAt(1, "nodePods.Pending", func(f *nodePods) *int { return &f.Pending }, func(a, b int) bool { return a == b }),
}

// boundPod returns a pod in the default namespace bound to node, pending unless running.
func boundPod(name, node string, running bool) *corev1.Pod {
	phase := corev1.PodPending
	if running {
		phase = corev1.PodRunning
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name, UID: types.UID(name), ResourceVersion: "1"},
		Spec:       corev1.PodSpec{NodeName: node},
		Status:     corev1.PodStatus{Phase: phase},
	}
}

func podNode(_ types.NamespacedName, o Object[*corev1.Pod]) string { return o.Object.Spec.NodeName }

func podNames(pods []*corev1.Pod) []string {
	var names []string
	for _, p := range pods {
		names = append(names, p.Name)
	}
	return names
}

var _ = ginkgo.Describe("Entry helpers", func() {
	// podsByNode lists pods in the order they were written, by name, so the helpers' order is checked.
	podsByNode := OrderedIndexOn(func(_ types.NamespacedName, e Entry[*corev1.Pod, struct{}]) []string {
		return []string{e.Object.Spec.NodeName}
	}, func(a, b types.NamespacedName) int { return strings.Compare(a.Name, b.Name) })
	running := func(e Entry[*corev1.Pod, struct{}]) bool { return e.Object.Status.Phase == corev1.PodRunning }
	var pods *Store[types.NamespacedName, *corev1.Pod, struct{}]
	ginkgo.BeforeEach(func() {
		pods = objectStore[types.NamespacedName, *corev1.Pod, struct{}](WithIndex(podsByNode))
		put(pods, boundPod("c", "n1", true))
		put(pods, boundPod("a", "n1", false))
		put(pods, boundPod("b", "n1", true))
		put(pods, boundPod("d", "n2", true))
	})

	ginkgo.It("should collect a Reader's List", func() {
		Expect(podNames(Objects(pods.List()))).To(ConsistOf("a", "b", "c", "d"))
		Expect(podNames(ObjectsWhere(pods.List(), running))).To(ConsistOf("b", "c", "d"))
		Expect(Where(pods.List(), running)).To(HaveLen(3))
		Expect(Keys(pods.List())).To(ConsistOf(
			types.NamespacedName{Namespace: "default", Name: "a"}, types.NamespacedName{Namespace: "default", Name: "b"},
			types.NamespacedName{Namespace: "default", Name: "c"}, types.NamespacedName{Namespace: "default", Name: "d"}))
	})
	ginkgo.It("should collect an Index's List in its order", func() {
		Expect(podNames(Objects(podsByNode.List(pods.Reader, "n1")))).To(Equal([]string{"a", "b", "c"}))
		Expect(podNames(ObjectsWhere(podsByNode.List(pods.Reader, "n1"), running))).To(Equal([]string{"b", "c"}))
		Expect(podNames(ObjectsOf(podsByNode, pods.Reader, "n1"))).To(Equal([]string{"a", "b", "c"}))
		kept := Where(podsByNode.List(pods.Reader, "n1"), running)
		Expect(kept).To(HaveLen(2))
		Expect(kept[0].Object.Name).To(Equal("b"))
		Expect(kept[1].Object.Name).To(Equal("c"))
		Expect(Keys(podsByNode.List(pods.Reader, "n1"))).To(Equal([]types.NamespacedName{
			{Namespace: "default", Name: "a"}, {Namespace: "default", Name: "b"}, {Namespace: "default", Name: "c"}}))
	})
	ginkgo.It("should return nothing for an empty List", func() {
		Expect(Objects(podsByNode.List(pods.Reader, "none"))).To(BeEmpty())
		Expect(ObjectsOf(podsByNode, pods.Reader, "none")).To(BeEmpty())
		Expect(ObjectsWhere(podsByNode.List(pods.Reader, "n2"), func(Entry[*corev1.Pod, struct{}]) bool { return false })).To(BeEmpty())
		Expect(Where(podsByNode.List(pods.Reader, "none"), running)).To(BeEmpty())
		Expect(Keys(podsByNode.List(pods.Reader, "none"))).To(BeEmpty())
	})
	ginkgo.It("should keep the List's copy semantics", func() {
		key := types.NamespacedName{Namespace: "default", Name: "d"}
		held, _ := pods.Get(key, client.UnsafeDisableDeepCopy)
		Expect(Objects(podsByNode.List(pods.Reader, "n2"))[0]).ToNot(BeIdenticalTo(held.Object), "Objects of a List, want a copy")
		Expect(Objects(podsByNode.List(pods.Reader, "n2", client.UnsafeDisableDeepCopy))[0]).To(BeIdenticalTo(held.Object),
			"Objects of a List with UnsafeDisableDeepCopy, want the store's own object")
		Expect(ObjectsOf(podsByNode, pods.Reader, "n2")[0]).To(BeIdenticalTo(held.Object), "ObjectsOf, want the store's own object")
		Expect(Where(pods.List(client.UnsafeDisableDeepCopy), func(e Entry[*corev1.Pod, struct{}]) bool { return e.Object.Name == "d" })[0].Object).
			To(BeIdenticalTo(held.Object), "Where of a List with UnsafeDisableDeepCopy, want the store's own object")
	})
})

var _ = ginkgo.Describe("DerivedOf", func() {
	ginkgo.It("should read the fields derived about a key, before its object arrives and after", func() {
		pods := objectStore[types.NamespacedName, *corev1.Pod, struct{}]()
		nodes := objectStore[string, *corev1.Node, nodePods](
			WithDerived(DerivedFieldOf[string, *corev1.Node](ObjectSubset(pods.Reader), podNode,
				CountOne[types.NamespacedName, Object[*corev1.Pod]], nodePodsFields.Pods)),
			WithDerived(DerivedFieldOf[string, *corev1.Node](ObjectSubset(pods.Reader), podNode,
				func(_ types.NamespacedName, o Object[*corev1.Pod]) Sum[int] {
					return CountIf(o.Object.Status.Phase == corev1.PodPending)
				}, nodePodsFields.Pending)))
		Expect(DerivedOf(nodes.Reader, "n1")).To(BeZero(), "want the zero fields of a key nothing counts toward")
		put(pods, boundPod("a", "n1", false))
		put(pods, boundPod("b", "n1", true))
		Eventually(func() nodePods { return DerivedOf(nodes.Reader, "n1") }).Should(Equal(nodePods{Pods: 2, Pending: 1}),
			"want what counts toward a Node the store hasn't seen yet")
		_, ok := nodes.Get("n1")
		Expect(ok).To(BeFalse(), "want the Node's entry missing until its object arrives")
		put(nodes, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n1", UID: "n1", ResourceVersion: "1"}})
		started := boundPod("a", "n1", true)
		started.ResourceVersion = "2"
		put(pods, started)
		Eventually(func() nodePods { return DerivedOf(nodes.Reader, "n1") }).Should(Equal(nodePods{Pods: 2}))
		remove(pods, types.NamespacedName{Namespace: "default", Name: "b"})
		Eventually(func() nodePods { return DerivedOf(nodes.Reader, "n1") }).Should(Equal(nodePods{Pods: 1}))
	})
})

var _ = ginkgo.Describe("CountIf and CountOne", func() {
	ginkgo.It("should count one for a set flag and for any source", func() {
		Expect(CountIf(true)).To(Equal(Sum[int]{N: 1}))
		Expect(CountIf(false)).To(Equal(Sum[int]{}))
		Expect(CountOne(types.NamespacedName{}, struct{}{})).To(Equal(Sum[int]{N: 1}))
		Expect(CountOne("", 0)).To(Equal(Sum[int]{N: 1}))
	})
})

// requestNamed is the request for the object of name in the default namespace.
func requestNamed(name string) reconcile.Request {
	return reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: name}}
}

// addsAfter is a source whose Start enqueues its requests with AddAfter and AddRateLimited, as no store's Source does.
type addsAfter struct {
	source.SyncingSource
	after, rateLimited reconcile.Request
}

func (a addsAfter) Start(_ context.Context, queue workqueue.TypedRateLimitingInterface[reconcile.Request]) error {
	queue.AddAfter(a.after, time.Millisecond)
	queue.AddRateLimited(a.rateLimited)
	return nil
}

var _ = ginkgo.Describe("Mapped", func() {
	// mountedBy maps a PVC's request to the pods that mount it, here a pod named after the claim, or none for "unused".
	mountedBy := func(r reconcile.Request) []reconcile.Request {
		if r.Name == "unused" {
			return nil
		}
		return []reconcile.Request{requestNamed(r.Name + "-pod-0"), requestNamed(r.Name + "-pod-1")}
	}
	ginkgo.It("should enqueue the requests each of its source's requests maps to", func() {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		pvcs := NewStore[types.NamespacedName, string, struct{}]()
		pvcs.Feed(types.NamespacedName{Namespace: "default", Name: "data"}, "ebs")
		pvcs.Feed(types.NamespacedName{Namespace: "default", Name: "unused"}, "ebs")
		queue := newQueue()
		src := Mapped(pvcs.Source(nil), mountedBy)
		Expect(src.WaitForSync(ctx)).To(Succeed())
		Expect(src.Start(ctx, queue)).To(Succeed())
		Expect(drain(queue)).To(ConsistOf("data-pod-0", "data-pod-1"), "want the pods of each PVC held at Start, and none for one no pod mounts")
		pvcs.Feed(types.NamespacedName{Namespace: "default", Name: "logs"}, "efs")
		Expect(drain(queue)).To(Equal([]string{"logs-pod-0", "logs-pod-1"}), "want the pods of a PVC that appears")
		pvcs.Feed(types.NamespacedName{Namespace: "default", Name: "unused"}, "efs")
		Expect(drain(queue)).To(BeEmpty(), "want nothing for a request that maps to none")
	})
	ginkgo.It("should map AddAfter and AddRateLimited too", func() {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		queue := newQueue()
		Expect(Mapped(addsAfter{after: requestNamed("a"), rateLimited: requestNamed("b")}, mountedBy).Start(ctx, queue)).To(Succeed())
		Eventually(queue.Len).Should(Equal(4))
		Expect(drain(queue)).To(ConsistOf("a-pod-0", "a-pod-1", "b-pod-0", "b-pod-1"))
	})
	ginkgo.It("should wait for its source to sync", func() {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		from := statetest.NewUnsyncedObjects()
		pvcs := NewObjectStore[types.NamespacedName, *corev1.PersistentVolumeClaim, struct{}](from.Source(&corev1.PersistentVolumeClaim{}), NewGate())
		src := Mapped(pvcs.Source(nil), mountedBy)
		waitCtx, waitCancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer waitCancel()
		Expect(src.WaitForSync(waitCtx)).ToNot(Succeed(), "WaitForSync returned before its source synced")
		go func() { _ = pvcs.Start(ctx) }()
		from.SetSynced()
		Expect(src.WaitForSync(ctx)).To(Succeed())
	})
})

var _ = ginkgo.Describe("Merge", func() {
	ginkgo.It("should enqueue every source's requests on one queue", func() {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		pods := NewStore[types.NamespacedName, string, struct{}]()
		pvcs := NewStore[types.NamespacedName, string, struct{}]()
		pods.Feed(types.NamespacedName{Namespace: "default", Name: "web"}, "n1")
		queue := newQueue()
		src := Merge(pods.Source(nil), Mapped(pvcs.Source(nil), func(r reconcile.Request) []reconcile.Request {
			return []reconcile.Request{requestNamed("web")}
		}))
		Expect(src.WaitForSync(ctx)).To(Succeed())
		Expect(src.Start(ctx, queue)).To(Succeed())
		Expect(drain(queue)).To(Equal([]string{"web"}), "want each key held at Start")
		pvcs.Feed(types.NamespacedName{Namespace: "default", Name: "data"}, "ebs")
		Expect(drain(queue)).To(Equal([]string{"web"}), "want the pod a PVC that appears maps to")
		pods.Feed(types.NamespacedName{Namespace: "default", Name: "db"}, "n2")
		Expect(drain(queue)).To(Equal([]string{"db"}), "want a pod that appears")
		Expect(func() { Wake(nil, src) }).To(PanicWith(ContainSubstring("isn't a store's Source or a Wake")), "want Wake to refuse a Merge")
	})
	ginkgo.It("should be synced only once each source is", func() {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		from := statetest.NewUnsyncedObjects()
		pvcs := NewObjectStore[types.NamespacedName, *corev1.PersistentVolumeClaim, struct{}](from.Source(&corev1.PersistentVolumeClaim{}), NewGate())
		src := Merge(NewStore[types.NamespacedName, string, struct{}]().Source(nil), pvcs.Source(nil))
		waitCtx, waitCancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer waitCancel()
		Expect(src.WaitForSync(waitCtx)).ToNot(Succeed(), "WaitForSync returned before every source synced")
		go func() { _ = pvcs.Start(ctx) }()
		from.SetSynced()
		Expect(src.WaitForSync(ctx)).To(Succeed())
	})
	ginkgo.It("should fail to start if a source does", func() {
		Expect(Merge(NewStore[int, int, struct{}]().Source(nil)).Start(ctx, newQueue())).ToNot(Succeed())
	})
})

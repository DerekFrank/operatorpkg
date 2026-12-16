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

package statetest_test

import (
	"context"
	"testing"
	"time"

	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/awslabs/operatorpkg/state"
	"github.com/awslabs/operatorpkg/state/statetest"
)

// nodePods counts the pods bound to a Node.
type nodePods struct{ Pods int }

var podsField = state.DerivedFieldAt[string, *corev1.Node, struct{}](0, "nodePods.Pods", func(f *nodePods) *int { return &f.Pods }, func(a, b int) bool { return a == b })

func boundPod(name, node string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name, UID: types.UID(name), ResourceVersion: "1"},
		Spec:       corev1.PodSpec{NodeName: node},
	}
}

func TestKeysAndDerivedOf(t *testing.T) {
	g := NewWithT(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	objects := statetest.NewObjects()
	gate := state.NewGate()
	podsByNode := state.IndexOn(func(_ types.NamespacedName, e state.Entry[*corev1.Pod, struct{}, struct{}]) []string {
		return []string{e.Object.Spec.NodeName}
	})
	pods := state.NewObjectStore[types.NamespacedName, *corev1.Pod, struct{}, struct{}](objects.Source(&corev1.Pod{}), gate, state.WithIndex(podsByNode))
	nodes := state.NewObjectStore[string, *corev1.Node, nodePods, struct{}](objects.Source(&corev1.Node{}), gate,
		state.WithDeriver(state.DeriverOf[string, *corev1.Node](state.ObjectSubset(pods.Reader),
			func(_ types.NamespacedName, o state.Object[*corev1.Pod]) string { return o.Object.Spec.NodeName },
			state.One[types.NamespacedName, state.Object[*corev1.Pod]], podsField)))
	defer pods.Close()
	defer nodes.Close()
	go func() { _ = pods.Start(ctx) }()
	go func() { _ = nodes.Start(ctx) }()

	g.Expect(statetest.DerivedOf(nodes.Reader, "n1")).To(BeZero(), "want the zero fields of a key nothing counts toward")
	objects.Put(boundPod("a", "n1"), boundPod("b", "n1"), boundPod("c", "n2"))
	g.Eventually(func() []types.NamespacedName { return statetest.Keys(podsByNode.List(pods.Reader, "n1")) }).
		WithTimeout(5 * time.Second).Should(ConsistOf(
		types.NamespacedName{Namespace: "default", Name: "a"}, types.NamespacedName{Namespace: "default", Name: "b"}))
	g.Expect(statetest.Keys(podsByNode.List(pods.Reader, "none"))).To(BeEmpty())
	g.Eventually(func() nodePods { return statetest.DerivedOf(nodes.Reader, "n1") }).WithTimeout(5*time.Second).
		Should(Equal(nodePods{Pods: 2}), "want what counts toward a Node the store hasn't seen yet")
	_, ok := nodes.Get("n1")
	g.Expect(ok).To(BeFalse(), "want the Node's entry missing until its object arrives")
}

func TestPending(t *testing.T) {
	g := NewWithT(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	objects := statetest.NewUnsyncedObjects()
	gate := state.NewGate()
	pods := state.NewObjectStore[types.NamespacedName, *corev1.Pod, struct{}, struct{}](objects.Source(&corev1.Pod{}), gate, state.WithName("Pod"))
	defer pods.Close()
	go func() { _ = pods.Start(ctx) }()

	name, detail := statetest.Pending(gate)
	g.Expect([]string{name, detail}).To(Equal([]string{"Pod", "Pod"}), "want the unsynced store")
	objects.SetSynced()
	g.Eventually(func() string { name, _ := statetest.Pending(gate); return name }).WithTimeout(5*time.Second).Should(BeEmpty(), "want nothing once the store syncs")
	g.Expect(gate.Hydrated()).To(BeTrue())
}

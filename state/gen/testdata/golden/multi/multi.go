// Package multi holds two stores' kinds, so their markers name their stores, which prefix what's generated.
package multi

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/awslabs/operatorpkg/state/gen/testdata/stub/state"
)

// NodeDerived are the fields derived about a Node.
//
// +state:derived:store=Node,key=string,object=*corev1.Node
type NodeDerived struct {
	Pods     int
	Deleting bool
}

// PodDerived are the fields derived about a Pod.
//
// +state:derived:store=Pod,key=types.NamespacedName,object=*corev1.Pod
type PodDerived struct {
	Bound    string
	Requests corev1.ResourceList
}

// nodeInputs reads the Node store.
//
// +state:subset=Object.Spec.ProviderID,Derived.Pods,store=Node
type nodeInputs struct {
	providerID string
	pods       state.Versioned[int]
}

// podInputs reads the Pod store.
//
// +state:subset=store=Pod,Object.Spec.NodeName,Derived.Requests,Derived.Bound
type podInputs struct {
	nodeName string
	requests corev1.ResourceList
	bound    string
}

// podKey is a Pod's key in its store.
func podKey(p *corev1.Pod) types.NamespacedName {
	return types.NamespacedName{Namespace: p.Namespace, Name: p.Name}
}

// boundOf reads a Pod's Bound field through its Fields, which the generated file declares.
func boundOf(e PodEntry) string { return state.Get(PodFields.Bound, e) }

var (
	_ = podKey
	_ = boundOf
)

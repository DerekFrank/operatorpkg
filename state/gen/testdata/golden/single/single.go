// Package single holds one store's kind, so its markers need no store=.
package single

import (
	corev1 "k8s.io/api/core/v1"

	"github.com/awslabs/operatorpkg/state/gen/testdata/stub/state"
)

// NodeDerived are the fields derived about a Node.
//
// +state:derived:key=string,object=*corev1.Node
type NodeDerived struct {
	Linked   Linked
	Pods     int
	Deleting bool
	_        int
	Capacity corev1.ResourceList
	Usage    *Usage
	Requests map[string]int
}

// Linked is what links a Node to another.
type Linked struct {
	Node  *corev1.Node
	Usage Usage
}

// Usage is a Node's usage.
type Usage struct {
	Pods        int
	Terminating int
}

// nodeInputs covers each kind of path: the object itself, its fields, a promoted field, a path through pointers, a
// Derived field, a Versioned one, and a Derived path through a pointer.
//
// +state:subset=Object,Object.Spec.ProviderID,Object.Labels,Object.Spec.ConfigSource.ConfigMap.Name,Derived.Deleting,Derived.Capacity,Derived.Usage.Pods,Derived.Pods,Derived.Linked.Node
type nodeInputs struct {
	node       *corev1.Node
	providerID string
	labels     map[string]string
	configMap  string
	deleting   bool
	capacity   state.Versioned[corev1.ResourceList]
	usedPods   int
	pods       state.Versioned[int]
	linked     *corev1.Node
}

// DeletingInputs is a subset that's also marked equal, which generates one Equal.
//
// +state:equal
// +state:subset=Derived.Deleting,Object.Spec.Unschedulable
type DeletingInputs struct {
	Deleting      bool
	Unschedulable bool
}

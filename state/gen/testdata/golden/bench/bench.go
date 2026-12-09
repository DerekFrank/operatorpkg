// Package bench holds subsets shaped as Karpenter's quotaInputs, launchInputs and disruptionInputs, over a NodeClaim
// shaped as Karpenter's, for the benchmark of their generated Equals against equality.Semantic.DeepEqual.
package bench

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/awslabs/operatorpkg/state/gen/testdata/stub/state"
)

// NodeClaim is shaped as Karpenter's v1.NodeClaim, in the fields the subsets read.
type NodeClaim struct {
	metav1.TypeMeta
	metav1.ObjectMeta
	Spec   NodeClaimSpec
	Status NodeClaimStatus
}

// NodeClaimSpec is shaped as Karpenter's.
type NodeClaimSpec struct {
	Requirements []Requirement
	NodeClassRef *NodeClassReference
}

// NodeClaimStatus is shaped as Karpenter's.
type NodeClaimStatus struct {
	ProviderID string
	Capacity   corev1.ResourceList
}

// NodeClassReference is shaped as Karpenter's.
type NodeClassReference struct {
	Group, Kind, Name string
}

// Requirement is shaped as Karpenter's NodeSelectorRequirementWithMinValues.
//
// +state:equal
type Requirement struct {
	Key       string
	Operator  corev1.NodeSelectorOperator
	Values    []string
	MinValues *int
}

// LaunchOption is shaped as Karpenter's: an instance type's capacity, and its offerings.
//
// +state:equal
type LaunchOption struct {
	Capacity  corev1.ResourceList
	Offerings []string
}

// Usage is shaped as Karpenter's node.Usage, in the counts disruption reads.
type Usage struct {
	Pods, Terminating, DoNotDisrupt int
}

// Linked is shaped as Karpenter's LinkedNode.
type Linked struct {
	Node         *corev1.Node
	Usage        *Usage
	Requirements *[]Requirement
}

// NodeClaimDerived is shaped as Karpenter's.
//
// +state:derived:store=NodeClaim,key=string,object=*NodeClaim
type NodeClaimDerived struct {
	Linked         Linked
	Cost           float64
	InstanceTypes  map[string]LaunchOption
	LaunchCapacity corev1.ResourceList
	Deleting       bool
	Nominations    int
}

// quotaInputs is shaped as Karpenter's, its fields exported, since equality.Semantic.DeepEqual panics on a Quantity
// under an unexported field: the NodeClaim, its Node and that Node's requirements, by identity, and its
// LaunchCapacity, a ResourceList.
//
// +state:subset=Object,Derived.Linked.Node,Derived.Linked.Requirements,Derived.LaunchCapacity
type quotaInputs struct {
	NodeClaim    *NodeClaim
	Node         *corev1.Node
	Requirements *[]Requirement
	Largest      corev1.ResourceList
}

// launchInputs is shaped as Karpenter's: what decides the NodeClaim's launch options, its labels, and its
// InstanceTypes.
//
// +state:subset=Object.Status.ProviderID,Derived.Deleting,Object.Spec.NodeClassRef,Object.Spec.Requirements,Object.Labels,Derived.InstanceTypes
type launchInputs struct {
	ProviderID    string
	Deleting      bool
	NodeClass     *NodeClassReference
	Requirements  []Requirement
	Labels        map[string]string
	InstanceTypes map[string]LaunchOption
}

// disruptionInputs is shaped as Karpenter's: scalars of the NodeClaim, and of its Node and the pods bound to it.
//
// +state:subset=Object.Status.ProviderID,Derived.Linked.Node,Derived.Deleting,Derived.Nominations,Derived.Linked.Usage.Pods,Derived.Linked.Usage.Terminating,Derived.Linked.Usage.DoNotDisrupt
type disruptionInputs struct {
	ProviderID       string
	Node             *corev1.Node
	Deleting         bool
	Nominations      state.Versioned[int]
	Pods             int
	Terminating      int
	DoNotDisruptPods int
}

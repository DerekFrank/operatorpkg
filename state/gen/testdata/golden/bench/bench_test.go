package bench

import (
	"fmt"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/awslabs/operatorpkg/state"
)

// capacity returns an instance type's capacity, a new map on each call, as a recomputed one is.
func capacity(i int) corev1.ResourceList {
	return corev1.ResourceList{
		corev1.ResourceCPU:              *resource.NewQuantity(int64(2+i%8), resource.DecimalSI),
		corev1.ResourceMemory:           *resource.NewQuantity(int64(4+i%8)<<30, resource.BinarySI),
		corev1.ResourcePods:             *resource.NewQuantity(110, resource.DecimalSI),
		corev1.ResourceEphemeralStorage: resource.MustParse("20Gi"),
		"nvidia.com/gpu":                *resource.NewQuantity(int64(i%2), resource.DecimalSI),
	}
}

func labels() map[string]string {
	return map[string]string{
		"karpenter.sh/nodepool":            "default",
		"karpenter.sh/capacity-type":       "on-demand",
		"kubernetes.io/arch":               "amd64",
		"kubernetes.io/os":                 "linux",
		"node.kubernetes.io/instance-type": "m5.large",
		"topology.kubernetes.io/zone":      "us-west-2a",
		"topology.kubernetes.io/region":    "us-west-2",
		"team":                             "platform",
	}
}

func requirements() []Requirement {
	two := 2
	return []Requirement{
		{Key: "karpenter.sh/capacity-type", Operator: corev1.NodeSelectorOpIn, Values: []string{"on-demand", "spot"}},
		{Key: "kubernetes.io/arch", Operator: corev1.NodeSelectorOpIn, Values: []string{"amd64"}},
		{Key: "node.kubernetes.io/instance-type", Operator: corev1.NodeSelectorOpIn, Values: []string{"m5.large", "m5.xlarge", "c5.large", "c5.xlarge", "r5.large"}, MinValues: &two},
		{Key: "topology.kubernetes.io/zone", Operator: corev1.NodeSelectorOpIn, Values: []string{"us-west-2a", "us-west-2b", "us-west-2c"}},
	}
}

// derived is an entry of the store each NodeClaim's Derived fields are derived from, by its key.
type derived = state.Entry[NodeClaimDerived, struct{}, struct{}]

// entries returns two entries of one NodeClaim whose subsets are equal: a write between them, such as a pod binding to
// its Node, moved nothing the subsets read. The objects are new versions, with maps and slices equal but not shared;
// the Node, its requirements, and the instance types' launch options are shared, as the stores share them. They're
// read from a store whose Derivers write the fields the subsets read, under two keys, so that neither shares the
// other's objects.
func entries() (Entry, Entry) {
	node := &corev1.Node{}
	nodeReqs := &[]Requirement{}
	ref := &NodeClassReference{Group: "karpenter.k8s.aws", Kind: "EC2NodeClass", Name: "default"}
	options := map[string]LaunchOption{}
	for i := range 50 {
		options[fmt.Sprintf("m5.%d", i)] = LaunchOption{Capacity: capacity(i), Offerings: []string{"us-west-2a/on-demand", "us-west-2a/spot", "us-west-2b/on-demand", "us-west-2b/spot", "us-west-2c/on-demand", "us-west-2c/spot"}}
	}
	sources := state.NewStore[string, NodeClaimDerived, struct{}, struct{}]()
	self := func(k string, _ derived) string { return k }
	store := state.NewStore[string, *NodeClaim, NodeClaimDerived, struct{}](
		state.WithDeriver(state.DeriverOf[string, *NodeClaim](sources.Reader, self,
			func(_ string, e derived) state.Value[Linked] { return state.Value[Linked]{V: e.Object.Linked} }, Fields.Linked)),
		state.WithDeriver(state.DeriverOf[string, *NodeClaim](sources.Reader, self,
			func(_ string, e derived) state.Value[map[string]LaunchOption] {
				return state.Value[map[string]LaunchOption]{V: e.Object.InstanceTypes}
			}, Fields.InstanceTypes)),
		state.WithDeriver(state.DeriverOf[string, *NodeClaim](sources.Reader, self,
			func(_ string, e derived) state.Value[corev1.ResourceList] {
				return state.Value[corev1.ResourceList]{V: e.Object.LaunchCapacity}
			}, Fields.LaunchCapacity)),
		state.WithDeriver(state.DeriverOf[string, *NodeClaim](sources.Reader, self,
			func(_ string, e derived) state.Sum[int] { return state.Sum[int]{N: e.Object.Nominations} }, Fields.Nominations)))
	entry := func(key string) Entry {
		nc := &NodeClaim{Spec: NodeClaimSpec{Requirements: requirements(), NodeClassRef: ref}, Status: NodeClaimStatus{ProviderID: "aws:///us-west-2a/i-0123456789abcdef0", Capacity: capacity(3)}}
		nc.Name, nc.Labels = "default-abcde", labels()
		instanceTypes := make(map[string]LaunchOption, len(options))
		for k, v := range options {
			instanceTypes[k] = v
		}
		store.Feed(key, nc)
		sources.Feed(key, NodeClaimDerived{Linked: Linked{Node: node, Usage: &Usage{Pods: 12, Terminating: 1}, Requirements: nodeReqs},
			InstanceTypes: instanceTypes, LaunchCapacity: capacity(3), Nominations: 1})
		e, ok := store.Get(key)
		if !ok || e.Object != nc || e.Derived.Linked.Node != node || len(e.Derived.InstanceTypes) != len(options) ||
			len(e.Derived.LaunchCapacity) == 0 || e.Derived.Nominations != 1 {
			panic(fmt.Sprintf("the entry of %s doesn't hold what was fed: %t, %+v", key, ok, e.Derived))
		}
		return e
	}
	return entry("a"), entry("b")
}

type pair struct {
	name string
	a, b any
	eq   func() bool
}

func quotaOf(e Entry) quotaInputs {
	return quotaInputs{NodeClaim: e.Object, Node: e.Derived.Linked.Node, Requirements: e.Derived.Linked.Requirements,
		Largest: e.Derived.LaunchCapacity}
}

func launchOf(e Entry) launchInputs {
	return launchInputs{ProviderID: e.Object.Status.ProviderID, Deleting: e.Derived.Deleting, NodeClass: e.Object.Spec.NodeClassRef,
		Requirements: e.Object.Spec.Requirements, Labels: e.Object.Labels, InstanceTypes: e.Derived.InstanceTypes}
}

func disruptionOf(e Entry) disruptionInputs {
	u := e.Derived.Linked.Usage
	return disruptionInputs{ProviderID: e.Object.Status.ProviderID, Node: e.Derived.Linked.Node, Deleting: e.Derived.Deleting,
		Nominations: e.Derived.Nominations, Pods: u.Pods, Terminating: u.Terminating, DoNotDisruptPods: u.DoNotDisrupt}
}

func pairs() []pair {
	e1, e2 := entries()
	q1, q2 := quotaOf(e1), quotaOf(e2)
	// The quota subsets of two versions of a NodeClaim's object differ in nodeClaim; compare one version's, read twice.
	q2.NodeClaim = q1.NodeClaim
	l1, l2 := launchOf(e1), launchOf(e2)
	d1, d2 := disruptionOf(e1), disruptionOf(e2)
	return []pair{
		{"quotaInputs", q1, q2, func() bool { return q1.Equal(q2) }},
		{"launchInputs", l1, l2, func() bool { return l1.Equal(l2) }},
		{"disruptionInputs", d1, d2, func() bool { return d1.Equal(d2) }},
	}
}

func TestAgree(t *testing.T) {
	for _, p := range pairs() {
		if !p.eq() || !equality.Semantic.DeepEqual(p.a, p.b) {
			t.Errorf("%s: Equal %t, Semantic.DeepEqual %t; want both true", p.name, p.eq(), equality.Semantic.DeepEqual(p.a, p.b))
		}
	}
}

var sink bool

// BenchmarkEqual compares two equal subsets, the common case of a write that moves nothing a subset reads, which
// compares every field. benchstat -col /impl compares the two.
func BenchmarkEqual(b *testing.B) {
	for _, p := range pairs() {
		b.Run("subset="+p.name+"/impl=semantic", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				sink = equality.Semantic.DeepEqual(p.a, p.b)
			}
		})
		b.Run("subset="+p.name+"/impl=generated", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				sink = p.eq()
			}
		})
	}
}

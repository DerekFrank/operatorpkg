package single

import (
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/awslabs/operatorpkg/state/gen/testdata/stub/state"
)

func TestFields(t *testing.T) {
	if got := []int{Fields.Linked.Slot(), Fields.Pods.Slot(), Fields.Requests.Slot()}; !slices.Equal(got, []int{0, 1, 5}) {
		t.Errorf("got slots %v", got)
	}
	if got := Fields.Capacity.Name(); got != "single.NodeDerived.Capacity" {
		t.Errorf("got name %s", got)
	}
	if got := state.Get(Fields.Pods, state.NewEntry[*corev1.Node](nil, NodeDerived{Pods: 3})); got != 3 {
		t.Errorf("got %d pods", got)
	}
	if got := nodeInputsSubset.ReadsDerived; !slices.Equal(got, []int{0, 1, 2, 3, 4}) {
		t.Errorf("got ReadsDerived %v", got)
	}
}

func TestOfNil(t *testing.T) {
	if got := nodeInputsSubset.Of("a", Entry{}); !got.Equal(nodeInputs{}) || got.labels != nil {
		t.Errorf("got %+v of the zero entry, want the zero subset", got)
	}
}

func TestOf(t *testing.T) {
	node := &corev1.Node{Spec: corev1.NodeSpec{ProviderID: "id", ConfigSource: &corev1.NodeConfigSource{
		ConfigMap: &corev1.ConfigMapNodeConfigSource{Name: "cm"}}}}
	node.Labels = map[string]string{"a": "b"}
	d := NodeDerived{Pods: 2, Deleting: true, Usage: &Usage{Pods: 4}, Linked: Linked{Node: node},
		Capacity: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")}}
	got := nodeInputsSubset.Of("a", state.NewEntry(node, d, 0, 7, 0, 9))
	want := nodeInputs{node: node, providerID: "id", labels: node.Labels, configMap: "cm", deleting: true,
		capacity: state.Versioned[corev1.ResourceList]{Version: 9}, usedPods: 4, pods: state.Versioned[int]{Version: 7}, linked: node}
	if !got.Equal(want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if got.capacity.Value.Cpu().Cmp(resource.MustParse("1")) != 0 || got.pods.Value != 2 {
		t.Errorf("got values %v, %v", got.capacity.Value, got.pods.Value)
	}
	// A Versioned compares by its version alone.
	other := want
	other.pods.Value = 100
	if !got.Equal(other) {
		t.Errorf("a Versioned of another value at the same version compares unequal")
	}
	other.pods.Version++
	if got.Equal(other) {
		t.Errorf("a Versioned at another version compares equal")
	}
}

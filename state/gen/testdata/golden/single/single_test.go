package single

import (
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"

	"github.com/awslabs/operatorpkg/state"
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
}

func TestVersionedEqual(t *testing.T) {
	node := &corev1.Node{}
	want := nodeInputs{node: node, pods: state.Versioned[int]{Version: 7, Value: 2}}
	got := want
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

package single

import (
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"

	"github.com/awslabs/operatorpkg/state"
)

func TestFields(t *testing.T) {
	// An entry keeps each field's version at its slot.
	e := state.NewEntry[*corev1.Node](nil, NodeDerived{}, 1, 2, 3, 4, 5, 6)
	if got := []uint64{state.VersionOf(e, Fields.Linked), state.VersionOf(e, Fields.Pods), state.VersionOf(e, Fields.Requests)}; !slices.Equal(got, []uint64{1, 2, 6}) {
		t.Errorf("got versions %v", got)
	}
}

func TestMapEqual(t *testing.T) {
	node := &corev1.Node{}
	want := nodeInputs{node: node, pods: state.Map[string, int]{}.Set("a", 2)}
	got := want
	// A persistent Map compares by identity: a copy is equal, and a Set of the same value is another map.
	if !got.Equal(want) {
		t.Errorf("a copy of a Map compares unequal")
	}
	other := want
	other.pods = other.pods.Set("a", 2)
	if got.Equal(other) {
		t.Errorf("a Map Set again compares equal")
	}
}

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

package single

import (
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"

	"github.com/awslabs/operatorpkg/state"
)

// source is an entry of the store a field's DerivedField reads.
type source = state.Entry[int, struct{}]

// onto returns a DerivedField's key: "n" for the source named name, nothing for another.
func onto(name string) func(string, source) string {
	return func(k string, _ source) string {
		if k == name {
			return "n"
		}
		return ""
	}
}

func TestFields(t *testing.T) {
	// A write of one field moves its version alone: an entry keeps each field's version at its own slot.
	sources := state.NewStore[string, int, struct{}]()
	store := state.NewObjectStore[string, *corev1.Node, NodeDerived](nil, state.NewGate(),
		state.WithDerived(state.DerivedFieldOf[string, *corev1.Node](sources.Reader, onto("linked"),
			func(_ string, e source) state.Value[Linked] {
				return state.Value[Linked]{V: Linked{Usage: Usage{Pods: e.Object}}}
			},
			Fields.Linked)),
		state.WithDerived(state.DerivedFieldOf[string, *corev1.Node](sources.Reader, onto("pods"),
			func(_ string, e source) state.Sum[int] { return state.Sum[int]{N: e.Object} }, Fields.Pods)),
		state.WithDerived(state.DerivedFieldOf[string, *corev1.Node](sources.Reader, onto("requests"),
			func(_ string, e source) state.Value[map[string]int] {
				return state.Value[map[string]int]{V: map[string]int{"cpu": e.Object}}
			}, Fields.Requests)))
	versions := func() []uint64 {
		e, _ := store.Get("n")
		return []uint64{state.VersionOf(e, Fields.Linked), state.VersionOf(e, Fields.Pods), state.VersionOf(e, Fields.Requests)}
	}
	prev := versions()
	if !slices.Equal(prev, []uint64{0, 0, 0}) {
		t.Fatalf("got versions %v before any write, want none moved", prev)
	}
	for i, name := range []string{"linked", "pods", "requests"} {
		sources.Feed(name, 1)
		got := versions()
		for j := range got {
			if moved := got[j] != prev[j]; moved != (i == j) {
				t.Errorf("a write of %s: got versions %v of Linked, Pods and Requests from %v, want only %s's moved", name, got, prev, name)
			}
		}
		prev = got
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

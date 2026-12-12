package holds

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/awslabs/operatorpkg/state"
)

func TestHolds(t *testing.T) {
	pods := state.NewObjectStore[types.NamespacedName, *corev1.Pod, struct{}](nil, state.NewGate())
	// Nominations are held for pods, so a DerivedField from the pods, which contributes nothing, binds them.
	nominations := state.DerivedFieldOf[string, *corev1.Node](state.ObjectSubset(pods.Reader),
		func(types.NamespacedName, state.Object[*corev1.Pod]) string { return "" },
		func(types.NamespacedName, state.Object[*corev1.Pod]) Nominations { return 0 },
		Fields.Nominations)
	var store *Store = state.NewObjectStore[string, *corev1.Node, NodeClaimDerived](nil, state.NewGate(), state.WithDerived(nominations))
	// A held field's handle has Holds; another field's is a plain state.Field, which doesn't compile with Holds.
	nominationHolds, usageHolds := Fields.Nominations.Holds(store), Fields.Usage.Holds(store)
	if nominationHolds == nil || usageHolds == nil {
		t.Fatal("no holds")
	}
	var _ state.Field[string, *corev1.Node, NodeClaimDerived, bool] = Fields.Deleting
	// A hold on one held field moves its version alone: each is at its own slot.
	versions := func() (uint64, uint64) {
		e, _ := store.Get("n")
		return state.VersionOf(e, Fields.Nominations.Field), state.VersionOf(e, Fields.Usage.Field)
	}
	admit := func(string, Entry) bool { return true }
	if n, u := versions(); n != 0 || u != 0 {
		t.Fatalf("got Nominations' version %d and Usage's %d before any hold, want neither moved", n, u)
	}
	if _, ok := usageHolds.Set("n", []string{"n"}, Usage{Pods: 1}, 0, admit); !ok {
		t.Fatal("a Set of Usage refused")
	}
	nv, uv := versions()
	if nv != 0 || uv == 0 {
		t.Errorf("a Set of Usage: got Nominations' version %d and Usage's %d, want only Usage's moved", nv, uv)
	}
	if _, ok := nominationHolds.Set(types.NamespacedName{Name: "p"}, []string{"n"}, 2, 0, admit); !ok {
		t.Fatal("a Set of Nominations refused")
	}
	if n2, u2 := versions(); n2 == nv || u2 != uv {
		t.Errorf("a Set of Nominations: got Nominations' version %d from %d and Usage's %d from %d, want only Nominations' moved", n2, nv, u2, uv)
	}
	u := Usage{Pods: 1, CPU: 1000}
	if got := u.Update(Usage{}, Usage{}); !got.Equal(u) {
		t.Errorf("got %+v, want %+v", got, u)
	}
}

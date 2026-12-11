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
	if Fields.Nominations.Holds(store) == nil || Fields.Usage.Holds(store) == nil {
		t.Fatal("no holds")
	}
	var _ state.Field[string, *corev1.Node, NodeClaimDerived, bool] = Fields.Deleting
	if got := state.VersionOf(state.NewEntry(&corev1.Node{}, NodeClaimDerived{}, 0, 0, 0, 7), Fields.Usage.Field); got != 7 {
		t.Errorf("got Usage's version %d, want it at slot 3", got)
	}
	e := state.NewEntry(&corev1.Node{}, NodeClaimDerived{Nominations: 2, Usage: Usage{Pods: 1}}, 0, 5)
	if got := state.VersionOf(e, Fields.Nominations.Field); got != 5 {
		t.Errorf("got version %d", got)
	}
	u := Usage{Pods: 1, CPU: 1000}
	if got := u.Update(Usage{}, Usage{}); !got.Equal(u) {
		t.Errorf("got %+v, want %+v", got, u)
	}
}

package holds

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"

	"github.com/awslabs/operatorpkg/state"
)

func TestHolds(t *testing.T) {
	pods := state.NewObjectStore[types.NamespacedName, *corev1.Pod, struct{}](nil)
	// Nominations are held for pods, so a DerivedField from the pods, which contributes nothing, binds them.
	nominations := state.DerivedFieldOf[string, *corev1.Node](state.ObjectSubset(pods.Reader),
		func(types.NamespacedName, state.Object[*corev1.Pod]) string { return "" },
		func(types.NamespacedName, state.Object[*corev1.Pod]) Nominations { return 0 },
		func(d *NodeClaimDerived) *Nominations { return &d.Nominations })
	var store *objectStore = state.NewObjectStore[string, *corev1.Node, NodeClaimDerived](nil, state.WithDerived(nominations))
	// A held field's handle has Holds; another field's is a plain state.Field, which doesn't compile with Holds.
	if Fields.Nominations.Holds(store) == nil || Fields.Usage.Holds(store) == nil {
		t.Fatal("no holds")
	}
	var _ state.Field[NodeClaimDerived, bool] = Fields.Deleting
	if got := []int{Fields.Cost.Slot(), Fields.Nominations.Slot(), Fields.Deleting.Slot(), Fields.Usage.Slot()}; got[1] != 1 || got[3] != 3 {
		t.Errorf("got slots %v", got)
	}
	e := state.NewEntry(&corev1.Node{}, NodeClaimDerived{Nominations: 2, Usage: Usage{Pods: 1}}, 0, 5)
	if got := nominationInputsSubset.Of("a", e); got.nominations.Version != 5 || got.nominations.Value != 2 {
		t.Errorf("got %+v", got)
	}
	if got := state.Get(Fields.Usage.Field, e); got.Pods != 1 {
		t.Errorf("got %+v", got)
	}
	u := Usage{Pods: 1, Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")}}
	if got := u.Update(Usage{}, Usage{}); !got.Equal(u) {
		t.Errorf("got %+v, want %+v", got, u)
	}
}

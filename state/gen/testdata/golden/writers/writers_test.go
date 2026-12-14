package writers

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/awslabs/operatorpkg/state"
)

func TestWriters(t *testing.T) {
	pods := state.NewObjectStore[types.NamespacedName, *corev1.Pod, struct{}, struct{}](nil, state.NewGate())
	// Usage's permits are of the NodeClaims themselves, so a Deriver from the store's own entries covers them.
	usage := state.SelfDeriverOf(func(_ string, e Entry) state.Object[*corev1.Node] {
		return state.Object[*corev1.Node]{Object: e.Object}
	},
		func(string, state.Object[*corev1.Node]) string { return "" },
		func(string, state.Object[*corev1.Node]) Usage { return Usage{} },
		Fields.Usage)
	// A permit field's handle takes an Issuer, a note field's a Notetaker, From the pods for notes of pods, and
	// another field's is a state.DerivedField, which takes neither.
	notetaker, issuer := state.NotetakerOf(Fields.Nominations, state.From(pods.Reader)), state.IssuerOf(Fields.Usage)
	var store *Store = state.NewObjectStore[string, *corev1.Node, NodeClaimDerived, NodeClaimNotes](nil, state.NewGate(),
		state.WithDeriver(usage), state.WithNotetaker(notetaker), state.WithNotetaker(state.NotetakerOf(Fields.Drift)),
		state.WithIssuer(issuer))
	var _ state.DerivedField[string, *corev1.Node, NodeClaimDerived, NodeClaimNotes, bool] = Fields.Deleting
	// A permit or a note on one field moves its version alone: each is at its own slot.
	versions := func() (uint64, uint64) {
		e, _ := store.Get("n")
		return Fields.Nominations.VersionOf(e), Fields.Usage.VersionOf(e)
	}
	admit := func(string, Entry) bool { return true }
	if n, u := versions(); n != 0 || u != 0 {
		t.Fatalf("got Nominations' version %d and Usage's %d before any write, want neither moved", n, u)
	}
	if _, _, ok := issuer.Issue("n", []string{"n"}, func(Usage, bool) Usage { return Usage{Pods: 1} }, 0, nil, admit); !ok {
		t.Fatal("an Issue of Usage refused")
	}
	nv, uv := versions()
	if nv != 0 || uv == 0 {
		t.Errorf("an Issue of Usage: got Nominations' version %d and Usage's %d, want only Usage's moved", nv, uv)
	}
	if _, ok := notetaker.Jot(types.NamespacedName{Name: "p"}, []string{"n"}, 2, 0, admit); !ok {
		t.Fatal("a Jot of Nominations refused")
	}
	if n2, u2 := versions(); n2 == nv || u2 != uv {
		t.Errorf("a Jot of Nominations: got Nominations' version %d from %d and Usage's %d from %d, want only Nominations' moved", n2, nv, u2, uv)
	}
	u := Usage{Pods: 1, CPU: 1000}
	if got := u.Update(Usage{}, Usage{}); !got.Equal(u) {
		t.Errorf("got %+v, want %+v", got, u)
	}
}

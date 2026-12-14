package writers

import (
	"testing"

	"github.com/awslabs/operatorpkg/state"
)

func TestWriters(t *testing.T) {
	// Usage's permits are of the NodeClaims themselves, so a Deriver from the store's own entries replaces them.
	usage := state.SelfDeriverOf(func(_ string, e Entry) state.Object[string] {
		return state.Object[string]{Object: e.Object}
	},
		func(string, state.Object[string]) string { return "" },
		func(string, state.Object[string]) Usage { return Usage{} },
		Fields.Usage)
	// A permit field's handle takes an Issuer, a note field's a Notetaker, and another field's is a
	// state.DerivedField, which takes neither.
	notetaker, issuer := state.NotetakerOf(Fields.Nominations), state.IssuerOf(Fields.Usage)
	drift, reason := state.NotetakerOf(Fields.Drift), state.NotetakerOf(Fields.Reason)
	var store *Store = state.NewStore[string, string, NodeClaimDerived, NodeClaimNotes](
		state.WithDeriver(usage), state.WithNotetaker(notetaker), state.WithNotetaker(drift), state.WithNotetaker(reason),
		state.WithIssuer(issuer))
	var _ state.DerivedField[string, string, NodeClaimDerived, NodeClaimNotes, bool] = Fields.Deleting
	// A permit moves its field's version, and a note, versioned apart from the Derived fields, moves none.
	admit := func(string, Entry) bool { return true }
	usageVersion := func() uint64 {
		e, _ := store.Get("n")
		return Fields.Usage.VersionOf(e)
	}
	store.Feed("n", "node n")
	if _, _, ok := issuer.Issue("n", []string{"n"}, func(Usage, bool) Usage { return Usage{Pods: 1} }, nil, admit); !ok {
		t.Fatal("an Issue of Usage refused")
	}
	uv := usageVersion()
	if uv == 0 {
		t.Error("an Issue of Usage moved no version of Usage")
	}
	if got, ok := notetaker.Jot("n", 2); !ok || got != 2 {
		t.Fatalf("a Jot of Nominations: got %d, %t, want 2, true", got, ok)
	}
	if e, _ := store.Get("n"); e.Notes.Nominations != 2 || usageVersion() != uv {
		t.Errorf("a Jot of Nominations: got the note %d and Usage's version %d from %d, want 2 and Usage's unmoved", e.Notes.Nominations, usageVersion(), uv)
	}
	// A note of another contribution folds each Jot in; one of a state.Value replaces it.
	drift.Jot("n", Failure{Max: 2})
	if got, _ := drift.Jot("n", Failure{Max: 2}); got != (Backoff{Level: 2}) {
		t.Errorf("got %+v after two failures, want level 2", got)
	}
	if got, _ := reason.Jot("n", state.Value[string]{V: "drifted"}); got != "drifted" {
		t.Errorf("got reason %q, want drifted", got)
	}
	u := Usage{Pods: 1, CPU: 1000}
	if got := u.Update(Usage{}, Usage{}); !got.Equal(u) {
		t.Errorf("got %+v, want %+v", got, u)
	}
}

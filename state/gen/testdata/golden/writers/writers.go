// Package writers covers +state:permits and +state:notes: a Derived struct whose permit field gets a
// state.PermitField and whose others a state.DerivedField, and a Notes struct whose note fields get a state.NoteField,
// each of the store's key or of the source key type the marker names.
package writers

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
)

// Nominations is a contribution of its own, written by hand.
type Nominations int

// Update returns f with n in place of prev.
func (n Nominations) Update(f Nominations, prev Nominations) Nominations { return f + n - prev }

// Equal compares the nominations.
func (n Nominations) Equal(o Nominations) bool { return n == o }

// Covers returns whether n nominates anything.
func (n Nominations) Covers(Nominations) bool { return n != 0 }

// Usage is a generated contribution into itself, which a permit field may be though its methods are generated.
//
// +state:contribution=sum
type Usage struct {
	Pods int
	CPU  int64
}

// NodeClaimDerived mixes a permit field of a generated contribution with fields only Derivers write, and its notes,
// NodeClaimNotes, a note field of a hand-written one.
//
// +state:derived:store=NodeClaim,key=string,object=*corev1.Node,notes=NodeClaimNotes
type NodeClaimDerived struct {
	Cost     float64
	Deleting bool
	Usage    Usage // +state:permits
	Phase    corev1.NodePhase
}

// NodeClaimNotes are NodeClaimDerived's notes, at the slots after its fields'.
type NodeClaimNotes struct {
	// Nominations are notes of pods a scheduling pass nominated, keyed by their namespaced names.
	//
	// +state:notes,source=types.NamespacedName
	Nominations Nominations
	// Drift is a note about the NodeClaim itself.
	Drift Nominations // +state:notes
}

// nominationInputs reads a note field's version.
//
// +state:equal
type nominationInputs struct {
	nominations Nominations
	deleting    bool
}

// nominated is the source a nomination is a note of.
var nominated types.NamespacedName

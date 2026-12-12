// Package writers covers +state:permits and +state:notes: a Derived struct whose permit field gets a
// state.PermitField and whose note field a state.NoteField, each of the store's key or of the source key type the
// marker names, and whose others a state.DerivedField.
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

// NodeClaimDerived mixes a note field of a hand-written contribution and a permit field of a generated one with
// fields only Derivers write.
//
// +state:derived:store=NodeClaim,key=string,object=*corev1.Node
type NodeClaimDerived struct {
	Cost float64
	// Nominations are notes of pods a scheduling pass nominated, keyed by their namespaced names.
	//
	// +state:notes,source=types.NamespacedName
	Nominations Nominations
	Deleting    bool
	Usage       Usage // +state:permits
	Phase       corev1.NodePhase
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

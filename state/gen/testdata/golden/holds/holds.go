// Package holds covers +state:holds: a Derived struct whose held fields get a state.HoldableField and whose others a
// state.Field.
package holds

import (
	corev1 "k8s.io/api/core/v1"

	"github.com/awslabs/operatorpkg/state/gen/testdata/stub/state"
)

// Nominations is a contribution of its own, written by hand.
type Nominations int

// Update returns f with n in place of prev.
func (n Nominations) Update(f Nominations, prev Nominations) Nominations { return f + n - prev }

// Equal compares the nominations.
func (n Nominations) Equal(o Nominations) bool { return n == o }

// Covers returns whether n nominates anything.
func (n Nominations) Covers(Nominations) bool { return n != 0 }

// Usage is a generated contribution into itself, which a held field may be though its methods are generated.
//
// +state:contribution=sum
type Usage struct {
	Pods     int
	Requests corev1.ResourceList
}

// NodeClaimDerived mixes held fields, one of a hand-written contribution and one of a generated one, with fields
// that aren't held.
//
// +state:derived:store=NodeClaim,key=string,object=*corev1.Node
type NodeClaimDerived struct {
	Cost float64
	// Nominations are held for pods a scheduling pass nominated.
	//
	// +state:holds
	Nominations Nominations
	Deleting    bool
	Usage       Usage // +state:holds
}

// nominationInputs reads a held field's version.
//
// +state:subset=Derived.Nominations,Derived.Deleting
type nominationInputs struct {
	nominations state.Versioned[Nominations]
	deleting    bool
}

// Package writers covers +state:permits and +state:notes: a Derived struct whose permit field gets a
// state.PermitField and whose others a state.DerivedField, and a Notes struct whose note fields get a state.NoteField
// of the contribution the marker names, of the field's own type if it's a contribution of itself, or of a state.Value
// of it.
package writers

import (
	corev1 "k8s.io/api/core/v1"
)

// Nominations is a contribution of its own, written by hand.
type Nominations int

// Update returns f with n in place of prev.
func (n Nominations) Update(f Nominations, prev Nominations) Nominations { return f + n - prev }

// Equal compares the nominations.
func (n Nominations) Equal(o Nominations) bool { return n == o }

// Failure is a contribution that folds into a Backoff, written by hand: a note of another type than its field's.
type Failure struct{ Max int }

// Update returns the next level of prev, up to x's Max, or the zero Backoff for the zero Failure.
func (x Failure) Update(prev Backoff, _ Failure) Backoff {
	if x == (Failure{}) {
		return Backoff{}
	}
	return Backoff{Level: min(prev.Level+1, x.Max)}
}

// Equal compares the failures.
func (x Failure) Equal(o Failure) bool { return x == o }

// Step is a contribution that folds into a Backoff, whose Update is written by hand and whose Equal state-gen writes.
//
// +state:equal
type Step struct{ By int }

// Update returns prev raised by x's By, or the zero Backoff for the zero Step.
func (x Step) Update(prev Backoff, _ Step) Backoff {
	if x.Equal(Step{}) {
		return Backoff{}
	}
	return Backoff{Level: prev.Level + x.By}
}

// Backoff is a level of back-off that a Failure raises.
type Backoff struct{ Level int }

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
// +state:derived:store=NodeClaim,key=string,object=string,notes=NodeClaimNotes
type NodeClaimDerived struct {
	Cost     float64
	Deleting bool
	Usage    Usage // +state:permits
	Phase    corev1.NodePhase
}

// NodeClaimNotes are NodeClaimDerived's notes, at slots of their own.
type NodeClaimNotes struct {
	// Nominations is a note that's a contribution of itself.
	//
	// +state:notes
	Nominations Nominations
	// Drift is a note whose Jot takes a Failure.
	Drift Backoff // +state:notes,contribution=Failure
	// Escalation is a note whose Jot takes a Step, whose Equal is generated.
	Escalation Backoff // +state:notes,contribution=Step
	// Reason is a note whose Jot takes a state.Value of it, which replaces it.
	Reason string // +state:notes
}

// nominationInputs reads a note field's version.
//
// +state:equal
type nominationInputs struct {
	nominations Nominations
	deleting    bool
}

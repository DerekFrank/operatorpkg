// Package crossb covers fields of another package's types whose methods are generated there: each compares by its
// generated Equal, and a note field's is its own Contribution, as they do when that package's generated file is missing
// or a run generates both packages at once.
package crossb

import (
	corev1 "k8s.io/api/core/v1"

	"github.com/awslabs/operatorpkg/state/gen/testdata/golden/crossa"
)

// Quota compares crossa's Limits, Usage and a slice of Limits by their generated Equal, and its Window by ==.
//
// +state:equal
type Quota struct {
	Name   string
	Limits crossa.Limits
	Tiers  []crossa.Limits
	Usage  crossa.Usage
	Window crossa.Window
}

// NodeDerived's notes, NodeNotes, note crossa's Usage, a contribution of itself generated in crossa.
//
// +state:derived:key=string,object=*corev1.Node,notes=NodeNotes
type NodeDerived struct {
	Cost float64
}

// NodeNotes are NodeDerived's notes.
type NodeNotes struct {
	Usage crossa.Usage // +state:notes
}

// node is an object of the store of NodeDerived, named in its marker.
var node *corev1.Node

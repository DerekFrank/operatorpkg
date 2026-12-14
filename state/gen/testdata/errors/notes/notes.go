// Package notes has the errors of +state:notes and notes=.
package notes

import (
	corev1 "k8s.io/api/core/v1"
)

// Backoff is a contribution of itself.
type Backoff int

func (b Backoff) Update(f, prev Backoff) Backoff { return f + b - prev }
func (b Backoff) Equal(o Backoff) bool           { return b == o }
func (b Backoff) Covers(Backoff) bool            { return false }

// PoolDerived notes a field of its Derived struct, which is no note.
//
// +state:derived:store=Pool,key=string,object=*corev1.Node,notes=PoolNotes
type PoolDerived struct {
	Count int
	// +state:notes
	Backoff Backoff
}

// PoolNotes has a field without +state:notes.
type PoolNotes struct {
	Drift Backoff // +state:notes
	Plain int
}

// ClaimDerived names Notes the package doesn't have.
//
// +state:derived:store=Claim,key=string,object=*corev1.Node,notes=Missing
type ClaimDerived struct{ Count int }

// NodeDerived names PoolDerived's Notes.
//
// +state:derived:store=Node,key=string,object=*corev1.Node,notes=PoolNotes
type NodeDerived struct{ Count int }

// Orphan's notes are no kind's.
type Orphan struct {
	X Backoff // +state:notes
}

// PodDerived's Notes have a field of the name of one of its own.
//
// +state:derived:store=Pod,key=string,object=*corev1.Node,notes=PodNotes
type PodDerived struct{ Count int }

// PodNotes' Count clashes with PodDerived's.
type PodNotes struct {
	Count Backoff // +state:notes
}

// +state:derived:store=Bad,key=string,object=*corev1.Node,notes=a-b
type BadNotes struct{}

var _ corev1.Node

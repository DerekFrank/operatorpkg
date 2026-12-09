// Package derived has the errors of +state:derived and +state:holds.
package derived

import (
	corev1 "k8s.io/api/core/v1"
)

// +state:derived:store=A
type MissingKey struct{}

// +state:derived:key=string
type MissingObject struct{}

// +state:derived:key=string,object=*corev1.Node,color=red
type UnknownOpt struct{}

// +state:derived:key=string,object=*v1.Node
type Unresolved struct{}

// +state:derived:key=len,object=*corev1.Node
type NotAType struct{}

// +state:derived:key=map[string]int,object=*corev1.Node
type NotComparable struct{}

// +state:derived=key=string
type WrongSep struct{}

// +state:derived:store=a-b,key=string,object=*corev1.Node
type BadStore struct{}

// +state:derived:key=string,object=*corev1.Node,key=int
type DupOpt struct{}

// +state:derived:key=string,object=*corev1.Node,novalue
type NotKeyValue struct{}

// Held holds on a field whose type is no contribution of itself.
//
// +state:derived:key=string,object=*corev1.Node
type Held struct {
	// +state:holds
	Count int
}

// NotDerived holds on a field of a struct that's no +state:derived.
type NotDerived struct {
	X int // +state:holds
}

var _ corev1.Node

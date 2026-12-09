// Package clash declares names the generated file would declare.
package clash

import (
	corev1 "k8s.io/api/core/v1"
)

// Derived would generate Entry, which the package declares.
//
// +state:derived:key=string,object=*corev1.Node
type Derived struct {
	Pods int
}

// Entry clashes with the generated alias.
type Entry struct{}

// inputs would generate inputsSubset, which the package declares.
//
// +state:subset=Derived.Pods
type inputs struct {
	pods int
}

var inputsSubset = 1

var _ = inputsSubset

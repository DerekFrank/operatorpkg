// Package multisubset has two kinds and a subset that doesn't say which it reads.
package multisubset

import (
	corev1 "k8s.io/api/core/v1"
)

// +state:derived:store=Node,key=string,object=*corev1.Node
type NodeDerived struct{ Pods int }

// +state:derived:store=Pod,key=string,object=*corev1.Pod
type PodDerived struct{ Bound bool }

// +state:subset=Derived.Pods
type inputs struct{ pods int }

var _ corev1.Node

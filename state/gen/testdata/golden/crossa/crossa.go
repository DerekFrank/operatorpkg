// Package crossa declares types whose Equal and contribution are generated, which crossb's generated code calls from
// another package, whether a run generates the two together or apart, and whether this one's generated file exists.
package crossa

import corev1 "k8s.io/api/core/v1"

// Limits is comparable, but its Equal is generated, so another package's Equal compares it by Equal, not ==.
//
// +state:equal
type Limits struct {
	CPU, Memory int64
}

// Window is comparable, without a generated Equal, so another package's Equal compares it by ==, whatever a stale
// generated file of this package declares.
type Window struct {
	Start, End int64
}

// Usage is a generated contribution into itself, not comparable, which another package's held field may be.
//
// +state:contribution=value
type Usage struct {
	Pods     int
	Requests corev1.ResourceList
}

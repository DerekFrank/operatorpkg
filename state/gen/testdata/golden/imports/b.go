package imports

import (
	corev1 "k8s.io/api/core/v1"
)

// Labels' file imports core/v1 as corev1, and a.go, the first file, as v1, which the generated file uses.
//
// +state:equal
type Labels struct {
	Taints map[string]corev1.Taint
	Total  int
}

var _ = maps + resource

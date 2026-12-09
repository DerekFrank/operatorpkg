// Package derivedmulti has more than one +state:derived, some without store= and two of one store.
package derivedmulti

import (
	corev1 "k8s.io/api/core/v1"
)

// +state:derived:key=string,object=*corev1.Node
type A struct{}

// +state:derived:key=string,object=*corev1.Node
type B struct{}

// +state:derived:store=S,key=string,object=*corev1.Node
type C struct{}

// +state:derived:store=S,key=string,object=*corev1.Node
type D struct{}

var _ corev1.Node

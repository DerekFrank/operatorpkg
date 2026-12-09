// Package imports covers the generated file's imports: the alias the package's first file gives a package, a package
// the source never imports, and names that clash with the package's own declarations.
package imports

import (
	v1 "k8s.io/api/core/v1"

	st "github.com/awslabs/operatorpkg/state/gen/testdata/stub/state"
)

// maps and resource clash with the packages the generated file imports, which it then imports as maps2 and resource2.
var (
	maps     = 1
	resource = 2
)

// Derived are the fields derived about a Node.
//
// +state:derived:store=Node,key=string,object=*v1.Node
type Derived struct {
	Capacity v1.ResourceList
	Taints   []v1.Taint
}

// inputs reads a ResourceList, whose Quantity's package the source never imports.
//
// +state:subset=Object.Status.Allocatable,Derived.Capacity,Derived.Taints
type inputs struct {
	allocatable v1.ResourceList
	capacity    st.Versioned[v1.ResourceList]
	taints      []v1.Taint
}

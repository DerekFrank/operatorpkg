// Package subset has the errors of +state:subset.
package subset

import (
	corev1 "k8s.io/api/core/v1"

	"github.com/awslabs/operatorpkg/state/gen/testdata/stub/state"
)

// Derived is the package's one kind.
//
// +state:derived:key=string,object=*corev1.Node
type Derived struct {
	Pods   int
	Linked Linked
	Fn     func()
}

// Linked is a nested Derived value.
type Linked struct{ N int }

// +state:subset=Object.Spec.ProviderID
type Count struct{ a, b string }

// +state:subset=Object.Spec.ProviderID
type Mismatch struct{ a int }

// +state:subset=Object.Spec.Nope
type NoField struct{ a string }

// +state:subset=Spec.ProviderID
type BadRoot struct{ a string }

// +state:subset=Derived
type DerivedAlone struct{ a Derived }

// +state:subset=Object.Spec.ProviderID
type VersionedObject struct{ a state.Versioned[string] }

// +state:subset=Derived.Linked.N
type VersionedNested struct{ a state.Versioned[int] }

// +state:subset=Derived.Pods
type VersionedMismatch struct{ a state.Versioned[string] }

// +state:subset=Derived.Pods,store=Other
type UnknownStore struct{ a int }

// +state:subset=Derived.Pods
type Blank struct{ _ int }

// +state:subset=Derived.Pods,color=red
type UnknownOpt struct{ a int }

// +state:subset
type NoPaths struct{ a int }

// +state:subset=Derived.Pods,store=A,store=B
type TwoStores struct{ a int }

// +state:subset=Object.Spec.ProviderID.Foo
type ThroughString struct{ a string }

// +state:subset=Object.DeepCopy
type Method struct{ a string }

// +state:subset=Derived.Fn
type NoEqual struct{ fn func() }

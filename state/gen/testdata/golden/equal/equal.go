// Package equal covers each rule of +state:equal.
package equal

import (
	"maps"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/awslabs/operatorpkg/state/gen/testdata/stub/state"
)

// Named is a named basic type.
type Named string

// Inner has an Equal of its own.
type Inner struct{ vals []int }

// Equal compares the values.
func (i Inner) Equal(o Inner) bool { return slices.Equal(i.vals, o.vals) }

// PtrInner has an Equal on its pointer.
type PtrInner struct{ m map[string]int }

// Equal compares the maps.
func (p *PtrInner) Equal(o PtrInner) bool { return maps.Equal(p.m, o.m) }

// Point is a comparable struct without an Equal.
type Point struct{ X, Y int }

// Nested has a generated Equal, which All's calls.
//
// +state:equal
type Nested struct {
	Tags []string
}

// All has a field of each kind, in an order the generated Equal reorders, cheapest first.
//
// +state:equal
type All struct {
	Requests   corev1.ResourceList
	Labels     map[string]string
	Inners     map[string]Inner
	Nesteds    []Nested
	Names      []string
	Matrix     [][]int
	Quantities []resource.Quantity
	Inner      Inner
	PtrInner   PtrInner
	Nested     Nested
	Quantity   resource.Quantity
	Point      Point
	Array      [2]string
	Any        any
	When       time.Time
	Node       *corev1.Node
	InnerPtr   *Inner
	MinValues  *int
	Label      *string
	Flag       *bool
	Values     *[]string
	Counts     map[string]*int
	Count      int
	Name       Named
	Done       chan struct{}
	Version    state.Versioned[[]string]
	Versions   map[string]state.Versioned[int]
	_          int
}

// Empty has no fields.
//
// +state:equal
type Empty struct{}

// Embeds embeds a type with an Equal.
//
// +state:equal
type Embeds struct {
	Inner
	Point
	Extra string
}

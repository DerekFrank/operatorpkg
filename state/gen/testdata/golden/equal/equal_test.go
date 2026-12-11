package equal

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func all() All {
	return All{
		Requests:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
		Labels:     map[string]string{"a": "b"},
		Inners:     map[string]Inner{"a": {vals: []int{1}}},
		Nesteds:    []Nested{{Tags: []string{"t"}}},
		Names:      []string{"n"},
		Matrix:     [][]int{{1, 2}},
		Quantities: []resource.Quantity{resource.MustParse("2Gi")},
		Inner:      Inner{vals: []int{1}},
		PtrInner:   PtrInner{m: map[string]int{"a": 1}},
		Quantity:   resource.MustParse("100m"),
		When:       time.Unix(1, 0),
	}
}

func ptr[T any](v T) *T { return &v }

// TestPointers compares a pointer to a comparable value other than a struct by what it points to, and any other
// pointer by identity.
func TestPointers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		a, b  All
		equal bool
	}{
		{"both nil", All{}, All{}, true},
		{"one nil", All{MinValues: ptr(1)}, All{}, false},
		{"other nil", All{}, All{Label: ptr("x")}, false},
		{"same pointee", All{MinValues: ptr(1), Label: ptr("x"), Flag: ptr(true)}, All{MinValues: ptr(1), Label: ptr("x"), Flag: ptr(true)}, true},
		{"another pointee", All{Flag: ptr(true)}, All{Flag: ptr(false)}, false},
		{"map of pointers", All{Counts: map[string]*int{"a": ptr(1)}}, All{Counts: map[string]*int{"a": ptr(1)}}, true},
		{"map of other pointers", All{Counts: map[string]*int{"a": ptr(1)}}, All{Counts: map[string]*int{"a": ptr(2)}}, false},
		{"slice pointer by identity", All{Values: &[]string{"a"}}, All{Values: &[]string{"a"}}, false},
		{"struct pointer by identity", All{InnerPtr: &Inner{}}, All{InnerPtr: &Inner{}}, false},
	} {
		if got := tc.a.Equal(tc.b); got != tc.equal {
			t.Errorf("%s: got %t, want %t", tc.name, got, tc.equal)
		}
	}
	shared := &[]string{"a"}
	if !(All{Values: shared}).Equal(All{Values: shared}) {
		t.Error("a pointer compares unequal to itself")
	}
}

func TestEqual(t *testing.T) {
	a, b := all(), all()
	if !a.Equal(b) {
		t.Fatal("equal values compare unequal")
	}
	// Quantities compare by Cmp, so a quantity in another format is equal, and time.Time by its Equal.
	b.Requests = corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1000m")}
	b.Quantity = resource.MustParse("0.1")
	b.When = time.Unix(1, 0).In(time.FixedZone("x", 3600))
	if !a.Equal(b) {
		t.Error("semantically equal values compare unequal")
	}
	for name, change := range map[string]func(*All){
		"Requests":   func(v *All) { v.Requests[corev1.ResourceMemory] = resource.MustParse("1") },
		"Labels":     func(v *All) { v.Labels["a"] = "c" },
		"Inners":     func(v *All) { v.Inners["a"] = Inner{vals: []int{2}} },
		"Nesteds":    func(v *All) { v.Nesteds[0].Tags = nil },
		"Matrix":     func(v *All) { v.Matrix[0] = []int{1} },
		"Quantities": func(v *All) { v.Quantities[0] = resource.MustParse("1Gi") },
		"PtrInner":   func(v *All) { v.PtrInner.m = nil },
		"Quantity":   func(v *All) { v.Quantity = resource.MustParse("1") },
		"Pods":       func(v *All) { v.Pods = v.Pods.Set("a", 1) },
		"Node":       func(v *All) { v.Node = &corev1.Node{} },
	} {
		c := all()
		change(&c)
		if a.Equal(c) {
			t.Errorf("a change of %s compares equal", name)
		}
	}
}

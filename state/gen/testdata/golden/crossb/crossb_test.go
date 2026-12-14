package crossb

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/awslabs/operatorpkg/state"
	"github.com/awslabs/operatorpkg/state/gen/testdata/golden/crossa"
)

func TestCrossPackage(t *testing.T) {
	quota := func(cpu string) Quota {
		return Quota{Name: "q", Limits: crossa.Limits{CPU: 1}, Tiers: []crossa.Limits{{CPU: 2}},
			Usage: crossa.Usage{Pods: 1, Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu)}}}
	}
	a, b := quota("1000m"), quota("1")
	if !a.Equal(b) {
		t.Error("quotas of equal fields differ")
	}
	b.Tiers[0].Memory = 1
	if a.Equal(b) {
		t.Error("quotas of different tiers are equal")
	}
	notes := state.NotetakerOf(Fields.Usage)
	state.NewObjectStore[string, *corev1.Node, NodeDerived, NodeNotes](nil, state.NewGate(), state.WithNotetaker(notes))
	if node != nil {
		t.Fatal("a node")
	}
}

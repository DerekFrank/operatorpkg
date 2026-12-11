package contribution

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"

	"github.com/awslabs/operatorpkg/state"
)

const (
	sources = 6
	steps   = 2000
)

// step returns a random source, and whether this step removes it rather than adding it or replacing its contribution.
func step(r *rand.Rand) (int, bool) { return r.IntN(sources), r.IntN(4) == 0 }

func randomUsage(r *rand.Rand) Usage {
	return Usage{Pods: r.IntN(5), Cost: float64(r.IntN(100)) / 4, CPU: int32(r.IntN(4000))}
}

// sumOf is the field-by-field arithmetic of the current contributions.
func sumOf(current map[int]Usage) Usage {
	var want Usage
	for _, u := range current {
		want.Pods += u.Pods
		want.Cost += u.Cost
		want.CPU += u.CPU
	}
	return want
}

// TestSumProperty adds, replaces and removes random contributions through Update, and checks the field equals the
// field-by-field arithmetic of the current ones, and that Update leaves the field it's given intact.
func TestSumProperty(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	var f Usage
	current := map[int]Usage{}
	for i := range steps {
		src, remove := step(r)
		var next Usage
		if !remove {
			next = randomUsage(r)
		}
		before := f
		got := next.Update(f, current[src])
		if f != before {
			t.Fatalf("step %d: Update changed the field it was given", i)
		}
		f = got
		if remove {
			delete(current, src)
		} else {
			current[src] = next
		}
		if want := sumOf(current); f != want {
			t.Fatalf("step %d: got %+v, want %+v", i, f, want)
		}
	}
	if (Usage{}).Covers(Usage{}) || !(Usage{CPU: 1}).Covers(Usage{}) {
		t.Error("Covers is not whether the contribution adds anything")
	}
}

// TestSumReference checks the counts against the state package's state.Sum, Karpenter's.
func TestSumReference(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	var f NodeCounts
	var nodes, unhealthy int
	var cost Cost
	prev := map[int]nodeCount{}
	for range steps {
		src, remove := step(r)
		var next nodeCount
		if !remove {
			next = nodeCount{nodes: 1, unhealthy: r.IntN(2), cost: Cost(r.IntN(1000))}
		}
		f = next.Update(f, prev[src])
		nodes = state.Sum[int]{N: next.nodes}.Update(nodes, state.Sum[int]{N: prev[src].nodes})
		unhealthy = state.Sum[int]{N: next.unhealthy}.Update(unhealthy, state.Sum[int]{N: prev[src].unhealthy})
		cost = state.Sum[Cost]{N: next.cost}.Update(cost, state.Sum[Cost]{N: prev[src].cost})
		prev[src] = next
		if f != (NodeCounts{Nodes: nodes, Unhealthy: unhealthy, Cost: int64(cost)}) {
			t.Fatalf("got %+v, want %d nodes, %d unhealthy, cost %d", f, nodes, unhealthy, cost)
		}
	}
}

// TestOwnCovers checks a sum with its own Covers keeps it, and sums as any other.
func TestOwnCovers(t *testing.T) {
	f := (Disruption{Nodes: 1, Disrupting: 1}).Update(Disruption{Nodes: 2}, Disruption{Nodes: 1})
	if f != (Disruption{Nodes: 2, Disrupting: 1}) {
		t.Errorf("got %+v", f)
	}
	if (Disruption{Nodes: 1}).Covers(Disruption{}) || !(Disruption{}).Covers(Disruption{Nodes: 1}) {
		t.Error("Covers is not the type's own")
	}
}

// TestValue checks a value sets the field to itself, and covers once it isn't zero.
func TestValue(t *testing.T) {
	q := Quota{UID: "a", Generation: 2}
	if f := q.Update(Quota{UID: "b"}, Quota{UID: "b"}); !f.Equal(q) {
		t.Errorf("got %+v, want %+v", f, q)
	}
	if !q.Covers(Quota{}) || (Quota{}).Covers(q) {
		t.Error("Covers is not whether the value isn't zero")
	}
}

// referenceLatest is latestContribution.Update written out by hand, the reference the generated one must match.
func referenceLatest(c latestContribution, l Latest, prev latestContribution) Latest {
	present := func(c latestContribution) bool { return c.pod != types.NamespacedName{} }
	newerThan := func(c latestContribution, l Latest) bool {
		if !c.createdAt.Equal(l.CreatedAt) {
			return c.createdAt.After(l.CreatedAt)
		}
		if c.pod.Namespace != l.Pod.Namespace {
			return c.pod.Namespace > l.Pod.Namespace
		}
		return c.pod.Name >= l.Pod.Name
	}
	if present(c) {
		l.N++
	}
	if present(prev) {
		l.N--
	}
	if l.N <= 0 {
		return Latest{}
	}
	if present(c) && (l.Pod == types.NamespacedName{} || newerThan(c, l)) {
		l.Pod, l.CreatedAt, l.Requests = c.pod, c.createdAt, c.requests
	}
	return l
}

// TestLatestEquivalence checks the generated latest against referenceLatest on random sequences of pods, whose
// creation times and keys collide often, so the tiebreak decides.
func TestLatestEquivalence(t *testing.T) {
	r := rand.New(rand.NewPCG(9, 10))
	base := time.Unix(1_700_000_000, 0)
	var got, want Latest
	prev := map[int]latestContribution{}
	for i := range steps {
		src, remove := step(r)
		var next latestContribution
		if !remove {
			next = latestContribution{
				pod:       types.NamespacedName{Namespace: fmt.Sprintf("ns%d", r.IntN(2)), Name: fmt.Sprintf("pod%d", src)},
				createdAt: base.Add(time.Duration(r.IntN(3)) * time.Second),
				requests:  corev1.ResourceList{corev1.ResourceCPU: *resource.NewMilliQuantity(int64(r.IntN(1000)), resource.DecimalSI)},
			}
		}
		got, want = next.Update(got, prev[src]), referenceLatest(next, want, prev[src])
		prev[src] = next
		if got.Pod != want.Pod || !got.CreatedAt.Equal(want.CreatedAt) || got.N != want.N ||
			!maps.EqualFunc(got.Requests, want.Requests, func(a, b resource.Quantity) bool { return a.Cmp(b) == 0 }) {
			t.Fatalf("step %d: got %+v, want %+v", i, got, want)
		}
	}
}

// TestInitialisms checks a field samples and adds into F's field of its name in another case.
func TestInitialisms(t *testing.T) {
	if f := (revisionByID{id: "a", revision: 3}).Update(Revision{}, revisionByID{}); f != (Revision{ID: "a", Revision: 3}) {
		t.Errorf("got %+v", f)
	}
	if f := (idCount{ids: 2}).Update(IDCounts{IDs: 1}, idCount{}); f.IDs != 3 {
		t.Errorf("got %+v", f)
	}
}

// TestLatestRevision checks a latest without a count keeps its sample on removal.
func TestLatestRevision(t *testing.T) {
	var f LatestRevision
	a, b := revisionSample{name: "a", revision: 2}, revisionSample{name: "b", revision: 1}
	f = a.Update(f, revisionSample{})
	f = b.Update(f, revisionSample{})
	if f != (LatestRevision{Name: "a", Revision: 2}) {
		t.Errorf("got %+v, want a's sample", f)
	}
	if f = (revisionSample{}).Update(f, a); f.Name != "a" {
		t.Errorf("got %+v after a's removal, want a's sample kept", f)
	}
}

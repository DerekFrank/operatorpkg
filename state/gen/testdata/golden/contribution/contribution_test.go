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
	u := Usage{Pods: r.IntN(5), Cost: float64(r.IntN(100)) / 4, Storage: *resource.NewQuantity(int64(r.IntN(3))<<30, resource.BinarySI)}
	if r.IntN(3) > 0 {
		u.Requests = corev1.ResourceList{}
		for _, name := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory, "nvidia.com/gpu"} {
			if r.IntN(2) == 0 {
				u.Requests[name] = *resource.NewMilliQuantity(int64(r.IntN(4000)), resource.DecimalSI)
			}
		}
	}
	return u
}

// sumOf is the field-by-field arithmetic of the current contributions.
func sumOf(current map[int]Usage) Usage {
	var want Usage
	for _, u := range current {
		want.Pods += u.Pods
		want.Cost += u.Cost
		want.Storage.Add(u.Storage)
		for name, q := range u.Requests {
			if want.Requests == nil {
				want.Requests = corev1.ResourceList{}
			}
			s := want.Requests[name]
			s.Add(q)
			want.Requests[name] = s
		}
	}
	maps.DeleteFunc(want.Requests, func(_ corev1.ResourceName, q resource.Quantity) bool { return q.IsZero() })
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
		before := Usage{Pods: f.Pods, Cost: f.Cost, Storage: f.Storage.DeepCopy(), Requests: maps.Clone(f.Requests)}
		got := next.Update(f, current[src])
		if !f.Equal(before) {
			t.Fatalf("step %d: Update changed the field it was given", i)
		}
		f = got
		if remove {
			delete(current, src)
		} else {
			current[src] = next
		}
		if want := sumOf(current); !f.Equal(want) || f.Cost != want.Cost {
			t.Fatalf("step %d: got %+v, want %+v", i, f, want)
		}
	}
	if (Usage{}).Covers(Usage{}) || !(Usage{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")}}).Covers(Usage{}) {
		t.Error("Covers is not whether the contribution adds anything")
	}
}

// TestCountReference checks the counts against the state package's state.Count, Karpenter's.
func TestCountReference(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	var f NodeCounts
	var nodes, unhealthy int
	var cost Cost
	prev, prevCost := map[int]nodeCount{}, map[int]costSum{}
	for range steps {
		src, remove := step(r)
		var next nodeCount
		var nextCost costSum
		if !remove {
			next = nodeCount{nodes: 1, unhealthy: state.Count(r.IntN(2))}
			nextCost = costSum{cost: Cost(r.IntN(1000))}
		}
		f = next.Update(f, prev[src])
		nodes = next.nodes.Update(nodes, prev[src].nodes)
		unhealthy = next.unhealthy.Update(unhealthy, prev[src].unhealthy)
		cost = nextCost.Update(cost, prevCost[src])
		prev[src], prevCost[src] = next, nextCost
		if f != (NodeCounts{Nodes: nodes, Unhealthy: unhealthy}) {
			t.Fatalf("got %+v, want %d nodes, %d unhealthy", f, nodes, unhealthy)
		}
	}
	var want Cost
	for _, c := range prevCost {
		want += c.cost
	}
	if cost != want {
		t.Errorf("got cost %d, want %d", cost, want)
	}
}

// TestValueReference checks a value against the state package's state.Value.
func TestValueReference(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	nodes := []*corev1.Node{nil, {}, {}}
	var f, ref *corev1.Node
	var prev linked
	for range steps {
		next := linked{node: nodes[r.IntN(len(nodes))]}
		f = next.Update(f, prev)
		ref = state.Value[*corev1.Node]{V: next.node}.Update(ref, state.Value[*corev1.Node]{V: prev.node})
		prev = next
		if f != ref {
			t.Fatalf("got %p, want %p", f, ref)
		}
		if next.Covers(linked{}) != (next.node != nil) {
			t.Fatalf("Covers is not whether the value is set")
		}
	}
}

// TestKeyedReference checks both keyeds against the state package's state.Keyed.
func TestKeyedReference(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 8))
	var persistent, ref state.Map[string, LaunchOption]
	var goMap map[string]int64
	var refInts state.Map[string, intValue]
	prev, prevOffering := map[int]instanceType{}, map[int]offering{}
	for i := range steps {
		src, remove := step(r)
		var next instanceType
		var nextOffering offering
		if !remove {
			key := fmt.Sprintf("k%d", r.IntN(3)+src*3)
			next = instanceType{key: key, value: LaunchOption{Capacity: corev1.ResourceList{corev1.ResourceCPU: *resource.NewQuantity(int64(r.IntN(4)), resource.DecimalSI)}}, set: true}
			nextOffering = offering{Key: key, Value: int64(r.IntN(10)), Set: true}
		}
		before := maps.Clone(goMap)
		persistent = next.Update(persistent, prev[src])
		ref = state.Keyed[string, LaunchOption]{Key: next.key, Value: next.value, Set: next.set}.Update(ref,
			state.Keyed[string, LaunchOption]{Key: prev[src].key, Value: prev[src].value, Set: prev[src].set})
		got := nextOffering.Update(goMap, prevOffering[src])
		if !maps.Equal(goMap, before) {
			t.Fatalf("step %d: Update changed the map it was given", i)
		}
		goMap = got
		refInts = state.Keyed[string, intValue]{Key: nextOffering.Key, Value: intValue(nextOffering.Value), Set: nextOffering.Set}.Update(refInts,
			state.Keyed[string, intValue]{Key: prevOffering[src].Key, Value: intValue(prevOffering[src].Value), Set: prevOffering[src].Set})
		prev[src], prevOffering[src] = next, nextOffering
		if persistent.Len() != ref.Len() || len(goMap) != refInts.Len() {
			t.Fatalf("step %d: got %d and %d keys, want %d and %d", i, persistent.Len(), len(goMap), ref.Len(), refInts.Len())
		}
		for k, v := range ref.All() {
			if got, ok := persistent.Get(k); !ok || !got.Equal(v) {
				t.Fatalf("step %d: key %s: got %v, want %v", i, k, got, v)
			}
		}
		for k, v := range refInts.All() {
			if got, ok := goMap[k]; !ok || got != int64(v) {
				t.Fatalf("step %d: key %s: got %d, want %d", i, k, got, v)
			}
		}
	}
}

// intValue is an int64 with an Equal, which state.Keyed's values need.
type intValue int64

func (v intValue) Equal(o intValue) bool { return v == o }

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

/*
Copyright The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package state

import "reflect"

// number is what a Sum adds: an integer or a float, of any defined type, such as a price in millionths.
type number interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~float32 | ~float64
}

// Sum is a contribution of N to a field of N that sums every source's, such as one to a Node's count of terminating
// pods, or a pod's eviction cost to its Node's disruption cost. The zero Sum contributes nothing.
type Sum[N number] struct{ N N }

// Update returns f with s in place of prev.
func (s Sum[N]) Update(f N, prev Sum[N]) N { return f + (s.N - prev.N) }

// Equal compares sums directly, so an unchanged one costs a comparison and no reflection.
func (s Sum[N]) Equal(o Sum[N]) bool { return s.N == o.N }

// Covers returns whether the real sum adds anything. A field whose holds need more of the real record to end has a
// contribution of its own.
func (s Sum[N]) Covers(Sum[N]) bool { return s.N != 0 }

// CountIf is the Sum of one if set is, and the zero Sum otherwise. A contribution that counts flags keeps them as
// bools and counts them as it writes, f.Terminating = CountIf(p.terminating).Update(f.Terminating,
// CountIf(prev.terminating)), so it stays small.
func CountIf(set bool) Sum[int] {
	if set {
		return Sum[int]{N: 1}
	}
	return Sum[int]{}
}

// CountOne is a DerivedField's contribution of one from each source, whatever its key and subset, such as each Node
// into a cluster-wide count of Nodes: state.CountOne[string, state.Object[*corev1.Node]].
func CountOne[K, T any](K, T) Sum[int] { return Sum[int]{N: 1} }

// Value is a contribution that sets a field to V, for a join such as a Node onto each pod bound to it: Update sets the
// field to V, so the zero Value, which removes a source, zeroes it. It keeps the contribution laws only while each key
// has at most one contributor: a second source contributing to the same key overwrites the first, and the first one's
// removal zeroes the field the second still contributes to. A field many sources fold into is a Sum or a contribution
// of its own.
type Value[V any] struct{ V V }

// Update returns the value.
func (v Value[V]) Update(V, Value[V]) V { return v.V }

// equaler is a V that compares itself to another, cheaper than reflection would.
type equaler[V any] interface{ Equal(V) bool }

// Equal compares the values with V's own Equal when V has one, such as a value that's the same when it holds
// the same maps, which reflection would walk, and with reflect.DeepEqual otherwise. A V that compares unequal though
// the field would read the same, such as an equal quantity in another form, costs a write.
func (v Value[V]) Equal(o Value[V]) bool {
	if e, ok := any(v.V).(equaler[V]); ok {
		return e.Equal(o.V)
	}
	return reflect.DeepEqual(v.V, o.V)
}

// Covers returns whether the real value isn't the zero V, compared as Equal compares.
func (v Value[V]) Covers(Value[V]) bool { return !v.Equal(Value[V]{}) }

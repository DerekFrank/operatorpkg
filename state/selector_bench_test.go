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

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
)

// viewFilter is a LabelFilter of a value, as a DerivedField's key builds one of the source entry it reads, such as the
// quotas whose enforced quota selects a node's view.
type viewFilter struct {
	view   *corev1.Node
	labels map[string]string
	taints []corev1.Taint
}

func (f viewFilter) Equal(o viewFilter) bool        { return f.view == o.view }
func (viewFilter) Matches(string, targetEntry) bool { return true }
func (viewFilter) Terms() []Term                    { return nil }

var benchSelector GenericSelector[string]

// matchingOne is the selector of one labels.Selector, filtered by f, built where the compiler can't inline
// MatchingLabels into its caller's frame.
//
//go:noinline
func matchingOne[F LabelFilter[string, *corev1.Node, poolFields, F]](idx *LabelIndex[string, *corev1.Node, poolFields], f F) GenericSelector[string] {
	return MatchingLabels(idx, f, labels.Everything())
}

// BenchmarkMatchingLabels builds the selector of one labels.Selector, as a DerivedField's key does on every change of a
// source, unfiltered and filtered by a value.
func BenchmarkMatchingLabels(b *testing.B) {
	idx := LabelIndexOn[string, *corev1.Node, poolFields]()
	filter := viewFilter{view: target("n", 1, "a=b")}
	b.Run("unfiltered", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			benchSelector = matchingOne(idx, Unfiltered[string, *corev1.Node, poolFields]{})
		}
	})
	b.Run("filtered", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			benchSelector = matchingOne(idx, filter)
		}
	})
}

// TestMatchingLabelsAllocatesOnce asserts that the selector of one labels.Selector is one allocation, the selector's
// own, unfiltered or filtered by a value.
func TestMatchingLabelsAllocatesOnce(t *testing.T) {
	idx := LabelIndexOn[string, *corev1.Node, poolFields]()
	filter := viewFilter{view: target("n", 1, "a=b")}
	if n := testing.AllocsPerRun(100, func() {
		benchSelector = matchingOne(idx, Unfiltered[string, *corev1.Node, poolFields]{})
	}); n > 1 {
		t.Fatalf("an unfiltered selector of one labels.Selector allocates %v times", n)
	}
	if n := testing.AllocsPerRun(100, func() {
		benchSelector = matchingOne(idx, filter)
	}); n > 1 {
		t.Fatalf("a filtered selector of one labels.Selector allocates %v times", n)
	}
}

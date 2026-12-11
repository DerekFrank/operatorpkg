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
	"maps"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// Resources is a contribution of a resource list to a ResourceList field that sums every source's, such as a pod's
// requests to its Node's. The field drops the resources it sums to zero, and is nil once they all are. A field is never
// changed once stored, so Update returns a new one. The zero Resources contributes nothing.
type Resources corev1.ResourceList

// Update returns a new f with r in place of prev, or f itself if r and prev are equal.
func (r Resources) Update(f corev1.ResourceList, prev Resources) corev1.ResourceList {
	if r.Equal(prev) {
		return f
	}
	sum := make(corev1.ResourceList, len(f)+len(r))
	for name, q := range f {
		sum[name] = q.DeepCopy()
	}
	for name, q := range r {
		s := sum[name]
		s.Add(q)
		sum[name] = s
	}
	for name, q := range prev {
		s := sum[name]
		s.Sub(q)
		sum[name] = s
	}
	maps.DeleteFunc(sum, func(_ corev1.ResourceName, q resource.Quantity) bool { return q.IsZero() })
	if len(sum) == 0 {
		return nil
	}
	return sum
}

// Equal returns whether r and o hold equal quantities of the same resources, an empty list being equal to nil.
func (r Resources) Equal(o Resources) bool {
	return maps.EqualFunc(r, o, func(x, y resource.Quantity) bool { return x.Cmp(y) == 0 })
}

// Covers returns whether r adds anything.
func (r Resources) Covers(Resources) bool { return len(r) != 0 }

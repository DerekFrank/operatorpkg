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
	"iter"
)

// Objects returns the object of each entry seq yields, in its order. seq is a Reader's List, an Index's or a Where of
// one, and the objects are as it returns them: copies, or, with client.UnsafeDisableDeepCopy, the store's own,
// read-only. Such as the pods bound to a Node: Objects(PodsByNode.List(pods, name)).
func Objects[K comparable, O, D any](seq iter.Seq2[K, Entry[O, D]]) []O {
	var objects []O
	for _, e := range seq {
		objects = append(objects, e.Object)
	}
	return objects
}

// Where yields each key and entry seq yields that keep keeps, in its order, as it ranges seq. seq is a Reader's List or
// an Index's, and the entries' objects are as it returns them. Such as the running pods bound to a Node:
// Objects(Where(PodsByNode.List(pods, name), running)).
func Where[K comparable, O, D any](seq iter.Seq2[K, Entry[O, D]], keep func(Entry[O, D]) bool) iter.Seq2[K, Entry[O, D]] {
	return func(yield func(K, Entry[O, D]) bool) {
		for k, e := range seq {
			if keep(e) && !yield(k, e) {
				return
			}
		}
	}
}

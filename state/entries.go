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

	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Objects returns the object of each entry seq yields, in its order. seq is a Reader's List or an Index's, and the
// objects are as it returns them: copies, or, with client.UnsafeDisableDeepCopy, the store's own, read-only. Such as
// the pods bound to a Node: Objects(PodsByNode.List(pods, name)).
func Objects[K comparable, O, D any](seq iter.Seq2[K, Entry[O, D]]) []O {
	var objects []O
	for _, e := range seq {
		objects = append(objects, e.Object)
	}
	return objects
}

// ObjectsOf returns the objects of the entries of store that idx indexes under v, the store's own, read-only: Objects of
// idx.List(store, v, client.UnsafeDisableDeepCopy). Such as the VolumeAttachments to a Node:
// ObjectsOf(ByNode, attachments, name).
func ObjectsOf[K comparable, O, D any, V comparable](idx *Index[K, O, D, V], store Reader[K, O, D], v V) []O {
	return Objects(idx.List(store, v, client.UnsafeDisableDeepCopy))
}

// ObjectsWhere returns the object of each entry seq yields that keep keeps, in its order, as Objects does.
func ObjectsWhere[K comparable, O, D any](seq iter.Seq2[K, Entry[O, D]], keep func(Entry[O, D]) bool) []O {
	var objects []O
	for _, e := range seq {
		if keep(e) {
			objects = append(objects, e.Object)
		}
	}
	return objects
}

// Where returns each entry seq yields that keep keeps, in its order. seq is a Reader's List or an Index's, and the
// entries' objects are as it returns them.
func Where[K comparable, O, D any](seq iter.Seq2[K, Entry[O, D]], keep func(Entry[O, D]) bool) []Entry[O, D] {
	var kept []Entry[O, D]
	for _, e := range seq {
		if keep(e) {
			kept = append(kept, e)
		}
	}
	return kept
}

// Keys returns the key of each entry seq yields, in its order. seq is a Reader's List or an Index's: Keys of
// PodsByNode.List(pods, name, client.UnsafeDisableDeepCopy) names the pods bound to the Node, copying none.
func Keys[K comparable, O, D any](seq iter.Seq2[K, Entry[O, D]]) []K {
	var keys []K
	for k := range seq {
		keys = append(keys, k)
	}
	return keys
}

// DerivedOf returns the fields derived about key in r, read from its entry without a copy: they're shared and never
// change. They count what counts toward key whether or not the store holds its object yet, as Get returns them with
// false, such as the pods bound to a Node the store hasn't seen yet. A spec asserts on them with it:
// Eventually(func() int { return state.DerivedOf(nodes, name).Pods }).Should(Equal(2)).
func DerivedOf[K comparable, O, D any](r Reader[K, O, D], key K) D {
	e, _ := r.Get(key, client.UnsafeDisableDeepCopy)
	return e.Derived
}

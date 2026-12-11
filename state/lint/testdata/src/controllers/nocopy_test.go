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

package controllers

import (
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

// A test that changes the store's object changes what every other spec reads.
func TestWritesHeldObjects(t *testing.T) {
	var pools Pools
	shared, _ := pools.Get("a", client.UnsafeDisableDeepCopy)
	shared.Object.Labels["a"] = "b"                   // want `shared.Object.Labels\["a"\] writes through an object a store holds`
	shared.Object.StatusConditions().SetTrue("Ready") // want `shared.Object writes through an object a store holds`
	plain, _ := pools.Get("a")
	plain.Object.Labels["a"] = "b" // want `plain.Object.Labels\["a"\] writes through an object a store holds`
	copied := plain.Object.DeepCopy()
	copied.Labels["a"] = "b"
	copied.StatusConditions().SetTrue("Ready")
}

// A write of an entry's Derived is the Derived rule's, and only its.
func TestWritesDerived(t *testing.T) {
	var fleets *Fleets
	shared, _ := fleets.Get("a", client.UnsafeDisableDeepCopy)
	shared.Derived.Usage.Resources["a"] = 1 // want `shared.Derived.Usage.Resources\["a"\] writes an entry's Derived`
}

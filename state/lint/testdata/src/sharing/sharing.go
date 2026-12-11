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

// Package sharing writes the objects package wrapped hands out, which only a Shared that names them reports.
package sharing

import (
	"context"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"wrapped"
)

// write writes the objects of the entries a wrapper returned, its values' fields and its view's accessor, and copies
// of them.
func write(ctx context.Context, kubeClient client.Writer, fleets *wrapped.Fleets) {
	for _, e := range fleets.Ready() {
		_ = kubeClient.Update(ctx, e.Object) // want `e.Object is the informer cache's object, which a client write overwrites`
		_ = kubeClient.Update(ctx, e.Object.DeepCopy())
		e.Object.Labels["a"] = "b" // want `e.Object.Labels\["a"\] writes through an object a store holds`
		v := wrapped.ViewOf(e)
		v.Fleet().Spec.Weights[0] = 1        // want `v.Fleet\(\).Spec.Weights\[0\] writes through an object a store holds`
		_ = v.Fleet().StatusConditions()     // want `v.Fleet\(\) is the informer cache's object, which StatusConditions\(\) writes`
		v.Linked.Conditions = nil            // want `v.Linked.Conditions writes through an object a store holds`
		_ = kubeClient.Delete(ctx, v.Linked) // want `v.Linked is the informer cache's object, which a client write overwrites`
		// A Set* of the wrapper's own type writes no object a store holds.
		v.Status.SetReady()
		own := v.Fleet().DeepCopy()
		own.Labels["a"] = "b"
	}
	entries := fleets.Ready()
	entries[0].Object.Conditions = nil // want `entries\[0\].Object.Conditions writes through an object a store holds`
	for _, fleet := range fleets.Objects() {
		fleet.Conditions = nil                // want `fleet.Conditions writes through an object a store holds`
		_ = kubeClient.Patch(ctx, fleet, nil) // want `fleet is the informer cache's object, which a client write overwrites`
	}
	objects := fleets.Objects()
	for _, fleet := range objects {
		fleet.SetLabels(nil) // want `fleet writes through an object a store holds`
	}
}

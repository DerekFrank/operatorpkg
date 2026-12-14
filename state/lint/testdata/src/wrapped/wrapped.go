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

// Package wrapped stands in for a consumer's package that wraps its stores and hands out the objects they hold
// uncopied, which the tests' Shared names: its functions' results, its values' fields, and View's Fleet().
package wrapped

import (
	"github.com/awslabs/operatorpkg/state"

	"objects"
)

type Entry = state.Entry[*objects.Fleet, struct{}, struct{}]

// Fleets wraps a store.
type Fleets struct {
	store *state.Store[string, *objects.Fleet, struct{}, struct{}]
}

// Ready returns the entries the store holds, uncopied.
func (f *Fleets) Ready() []Entry { return nil }

// Objects returns the objects the store holds.
func (f *Fleets) Objects() []*objects.Fleet { return nil }

// View keeps the object of the entry it views.
type View struct {
	fleet  *objects.Fleet
	Linked *objects.Fleet
	Status *Status
}

func ViewOf(e Entry) View { return View{fleet: e.Object, Linked: e.Object, Status: &Status{}} }

func (v View) Fleet() *objects.Fleet { return v.fleet }

// Status is a View's own, which its Set* methods write, and no store's object.
type Status struct{ Ready bool }

func (s *Status) SetReady() { s.Ready = true }

// own writes its own values' fields, which in the package are no store's, and an object a function of it returned.
func (f *Fleets) own(v *View) {
	v.fleet.Labels["a"] = "b"
	v.Linked.Conditions = nil
	for _, e := range f.Ready() {
		e.Object.Labels["a"] = "b" // want `e.Object.Labels\["a"\] writes through an object a store holds`
	}
}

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

// Package gatehook reaches a Gate's pending check from statetest without exporting it from state: state sets Pending
// as it's initialized, and statetest.Pending calls it.
package gatehook

// Pending returns the first check of g, a *state.Gate, that isn't hydrated, as statetest.Pending says.
var Pending func(g any) (name, detail string)

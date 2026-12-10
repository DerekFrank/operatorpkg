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

// Package objkey is an object's name with its key in an informer's store, built once for the several reads of the object
// a store's apply makes through an overlay Source, each of which would otherwise build it again.
package objkey

import (
	"k8s.io/apimachinery/pkg/types"
	toolscache "k8s.io/client-go/tools/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Name is an object's name and its key in an informer's store.
type Name struct {
	types.NamespacedName
	// Key is the informer's key of the object: namespace/name, or a cluster-scoped object's name.
	Key string
}

// Of returns name with its key.
func Of(name types.NamespacedName) Name {
	return Name{NamespacedName: name, Key: toolscache.NewObjectName(name.Namespace, name.Name).String()}
}

// Source is what a store reads of an overlay Source by a Name: Get and Holds, as the Source's own do by a
// NamespacedName.
type Source interface {
	Get(Name) (client.Object, bool)
	Holds(Name, types.UID) bool
}

// SourceOf returns the Source of an overlay Source's reads by a Name. The overlay package sets it.
var SourceOf func(source any) Source

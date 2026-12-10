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

// Package aliased reads a store through another package's alias of it, without importing the state package itself.
package aliased

import (
	"time"

	"stores"
)

// Result stands in for reconcile.Result.
type Result struct{ RequeueAfter time.Duration }

// Controller reads a store through its alias.
type Controller struct{ reader stores.Reader }

func (c Controller) Reconcile() Result {
	return Result{RequeueAfter: time.Minute} // want `RequeueAfter in a controller that reads stores`
}

func (c Controller) Poll() Result {
	return Result{RequeueAfter: time.Minute} //statelint:poll an API no store holds
}

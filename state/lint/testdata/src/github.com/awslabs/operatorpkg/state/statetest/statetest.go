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

// Package statetest is a stand-in for the state package's statetest.
package statetest

import (
	"time"

	"github.com/awslabs/operatorpkg/state"
)

func ExpectContribution[F any, C state.Contribution[F, C]](_ any, _ F, _, _ C) {}

// Result stands in for reconcile.Result.
type Result struct{ RequeueAfter time.Duration }

// requeue is a subpackage of the state package's, which reads stores and requeues without a directive unreported.
func requeue(r state.Reader[string, string, int, struct{}]) Result {
	_, _ = r.Get("a")
	return Result{RequeueAfter: time.Minute}
}

// conditioned is an object with status conditions.
type conditioned struct{}

func (*conditioned) StatusConditions(...bool) any { return nil }

// conditions is a subpackage of the state package's, which reads an object's StatusConditions() without options
// unreported.
func conditions(r state.Reader[string, *conditioned, int, struct{}]) {
	e, _ := r.Get("a")
	_ = e.Object.StatusConditions()
}

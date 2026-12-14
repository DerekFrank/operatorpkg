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

// Package stores names a store by an alias of its own, as a consumer names its stores for its controllers.
package stores

import "github.com/awslabs/operatorpkg/state"

// Reader is a store's reader, by an alias.
type Reader = state.Reader[string, int, struct{}, struct{}]

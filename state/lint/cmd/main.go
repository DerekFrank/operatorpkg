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

// Command lint runs the state lint rules, an analyzer each, which -<rule>=false turns off, and wakefilter's check of
// every package's derived fields together: go run github.com/awslabs/operatorpkg/state/lint/cmd ./...
package main

import "github.com/awslabs/operatorpkg/state/lint"

func main() { lint.Main(lint.Analyzers...) }

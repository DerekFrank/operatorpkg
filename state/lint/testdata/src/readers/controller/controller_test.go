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

package controller

import "testing"

// TestReconcile reads Tested, which a test's read leaves without a reader, and calls the controller's Sources and
// wokenByHelper, which a test's call doesn't make readers.
func TestReconcile(t *testing.T) {
	c := &Controller{}
	e, _ := c.store.Get("")
	_ = e.Derived.Tested
	_ = c.Sources()
	_ = wokenByHelper(e)
}

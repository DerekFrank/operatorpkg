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

// Package controller reads the fields of package readers/fields, in a reconcile, sources, wakes and a collector.
package controller

import (
	"slices"

	"github.com/awslabs/operatorpkg/state"

	"readers/fields"
)

// Controller reconciles the fleets.
type Controller struct {
	store *state.Store[string, int, fields.Derived, struct{}]
}

// Reconcile reads what it acts on.
func (c *Controller) Reconcile(name string) int {
	e, _ := c.store.Get(name)
	entries := []fields.Entry{e}
	if slices.ContainsFunc(entries, func(e fields.Entry) bool { return e.Derived.Sorted > 0 }) {
		return 0
	}
	return e.Derived.Reconciled + e.Derived.Output + e.Derived.Both + helped(e)
}

func helped(e fields.Entry) int { return e.Derived.Helped }

func wokenByHelper(e fields.Entry) int { return e.Derived.WokenByHelper }

// Sources are what the controller wakes on.
func (c *Controller) Sources() []any {
	return []any{
		c.store.Source(state.SubsetOf(c.store.Reader, func(_ string, e fields.Entry) fields.Value {
			return fields.Value(e.Derived.Woken + e.Derived.Both + wokenByHelper(e))
		})),
		c.store.Source(nil, func(name string) []string {
			e, _ := c.store.Get(name)
			if e.Derived.Mapped > 0 {
				return []string{name}
			}
			return nil
		}),
		state.WakeSource(func() {
			e, _ := c.store.Get("")
			_ = e.Derived.Counted
		}),
		c.store.Source(fields.SecondSubset(c.store.Reader)),
		fields.Source(c.store.Reader, func(_ string, e fields.Entry) int { return e.Derived.Wrapped }),
	}
}

// Collector is a metrics collector, which a registry calls.
type Collector struct {
	store *state.Store[string, int, fields.Derived, struct{}]
}

// Collect reads what it scrapes.
func (c *Collector) Collect() int {
	n := 0
	for _, e := range c.store.List() {
		n += e.Derived.Scraped
	}
	return n
}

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

// Package gated registers controllers that read stores, through the gate and otherwise, and builds object stores with
// and without it.
package gated

import (
	"context"

	"github.com/awslabs/operatorpkg/controller"
	"github.com/awslabs/operatorpkg/state"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"plain"
)

// Reconciler reads a store.
type Reconciler struct {
	Pods  state.Reader[string, int, struct{}]
	child *Reconciler
}

// Register registers the reconciler, and its child with the manager it was given, which keeps the gate it came
// through.
func (r *Reconciler) Register(ctx context.Context, m manager.Manager) error {
	if r.child != nil {
		return r.child.Register(ctx, m)
	}
	return nil
}

// Wire registers the controllers.
func Wire(ctx context.Context, m manager.Manager, g *state.Gate, r *Reconciler) error {
	_ = r.Register(ctx, m) // want `r.Register registers a controller outside the gate: register it through state.Gate.Register, or a hydrator through state.Gate.RegisterHydrators`
	var c controller.Controller = r
	_ = c.Register(ctx, m) // want `c.Register registers a controller outside the gate`
	// A controller that reads no stores is registered as it likes.
	_ = plain.Webhook{}.Register(ctx, m)
	if err := g.RegisterHydrators(ctx, m, r); err != nil {
		return err
	}
	return g.Register(ctx, m, r, c)
}

// Stores builds the object stores.
func Stores(g *state.Gate, from any, opts ...state.StoreOption) {
	_ = state.NewObjectStore[string, int, struct{}](from) // want `an object store built without WithGate, which the gate doesn't wait for: build it WithGate`
	_ = state.NewObjectStore[string, int, struct{}](from, state.WithGate(g))
	// The options passed on may hold the gate.
	_ = state.NewObjectStore[string, int, struct{}](from, opts...)
	// A store from NewStore joins the gate of the stores it derives from.
	_ = state.NewStore[string, int, struct{}]()
}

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

// Package plain reads no stores, so it requeues, and registers its controllers, as it likes.
package plain

import (
	"context"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/manager"
)

// Result stands in for reconcile.Result.
type Result struct{ RequeueAfter time.Duration }

func Poll() Result { return Result{RequeueAfter: time.Minute} }

// Webhook is a controller that reads no stores.
type Webhook struct{}

func (Webhook) Register(context.Context, manager.Manager) error { return nil }

// Wire registers the webhook.
func Wire(ctx context.Context, m manager.Manager) error { return Webhook{}.Register(ctx, m) }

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

package state

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

// Source is the store as a controller-runtime source narrowed to a Subset of its entries: it enqueues a request for
// every entry the store holds, then for each key that appears, disappears, or whose subset of Old and of New differ, by
// the subset's Equal, read as the entry counts its permits or as it is without them (WithoutPermits): a subset of a
// permit field wakes when either value moves, such as a permitted NodeClaim being created, which leaves the count with
// permits as it was and raises the count without them. A nil subset is every change of an entry. The subset runs twice
// on every change of the store, and twice more on a change of an entry whose fields without permits differ from its
// Derived fields, before
// or after it, and is a Subset of this store, or Source panics, so a controller's wake and a Deriver can share one. The request
// names the object the key is: a key is a name, or a types.NamespacedName. A store keyed by anything else, such as the
// synthetic Cluster{}, is a source only under WakeSource, which enqueues one empty request.
//
// With mapTo, the source enqueues the requests mapTo returns for each request in place of the request, for a
// controller that wakes on another kind's store, such as a Pod controller woken by a PVC's change, mapped to the pods
// that mount it. mapTo runs on the goroutine that made the change, once the store's lock is released, so it reads the
// stores as they are then, or later: a request for a key that's gone maps only to what mapTo finds without its entry.
// It's cheap and never blocks, and an empty result enqueues nothing. A WakeSource can't fold a mapped Source. Source panics
// on more than one mapTo.
func (r Reader[K, O, D, N]) Source(sub subset[K, O, D, N], mapTo ...func(reconcile.Request) []reconcile.Request) source.SyncingSource {
	if sub != nil && sub.reader().s != r.s {
		panic(fmt.Sprintf("Source of a store of %s narrowed to a Subset of another", reflect.TypeFor[O]()))
	}
	src := storeSource[K, O, D, N]{store: r, subset: sub}
	switch len(mapTo) {
	case 0:
	case 1:
		src.mapTo = mapTo[0]
	default:
		panic(fmt.Sprintf("Source of a store of %s with %d mapTo funcs, want at most one", reflect.TypeFor[O](), len(mapTo)))
	}
	return src
}

type storeSource[K comparable, O, D, N any] struct {
	store Reader[K, O, D, N]
	// subset, if set, narrows the source to the changes of its subset.
	subset subset[K, O, D, N]
	// mapTo, if set, maps each request the source enqueues to the requests it enqueues in its place.
	mapTo func(reconcile.Request) []reconcile.Request
}

func (src storeSource[K, O, D, N]) Start(ctx context.Context, queue workqueue.TypedRateLimitingInterface[reconcile.Request]) error {
	var zero K
	if _, ok := request(zero); !ok {
		return fmt.Errorf("store keyed by %T can't name a request; watch it under state.WakeSource", zero)
	}
	src.subscribe(ctx, func(key K) {
		r, _ := request(key)
		if src.mapTo == nil {
			queue.Add(r)
			return
		}
		for _, req := range src.mapTo(r) {
			queue.Add(req)
		}
	})
	return nil
}

// subscribe calls fn with every key the store holds, then with each key whose change the source enqueues, until ctx is
// done.
func (src storeSource[K, O, D, N]) subscribe(ctx context.Context, fn func(K)) {
	s := src.store
	context.AfterFunc(ctx, s.subscribe(func(c entryChange[K, O, D, N]) {
		if src.changed(c) {
			fn(c.Key)
		}
	}))
	for key := range s.list() {
		fn(key)
	}
}

func (src storeSource[K, O, D, N]) wake(ctx context.Context, fn func()) {
	src.subscribe(ctx, func(K) { fn() })
}

func (src storeSource[K, O, D, N]) changed(c entryChange[K, O, D, N]) bool {
	if src.subset == nil || c.Existed != c.Exists {
		return true
	}
	return !src.subset.same(c) || !src.subset.sameWithoutPermits(c)
}

func request(key any) (reconcile.Request, bool) {
	switch k := key.(type) {
	case string:
		return reconcile.Request{NamespacedName: types.NamespacedName{Name: k}}, true
	case types.NamespacedName:
		return reconcile.Request{NamespacedName: k}, true
	}
	return reconcile.Request{}, false
}

// WaitForSync returns once the store is synced, so that a controller watching it never acts on partial fields.
// controller-runtime bounds the wait with CacheSyncTimeout, which a store meets, since its feeds sync once they apply
// their first List.
func (src storeSource[K, O, D, N]) WaitForSync(ctx context.Context) error {
	return waitForSync(ctx, src.store.Synced)
}

// waker is a source WakeSource folds into one request: a store's Source, or a WakeSource.
type waker interface {
	source.SyncingSource
	// wake calls fn for every change the source enqueues, and for every key it holds when it starts, until ctx is done.
	wake(ctx context.Context, fn func())
	// mapped is whether the source maps its requests, which a WakeSource, enqueueing one empty request, would drop.
	mapped() bool
}

func (src storeSource[K, O, D, N]) mapped() bool { return src.mapTo != nil }

func (w wakes) mapped() bool { return false }

// WakeSource makes sources enqueue one empty request for every change, for a controller that reconciles the whole cluster
// at once, such as a rebalancer: the controller runs when something changed, and the workqueue folds the changes made
// while it runs into one more run. count, if it isn't nil, is called for each change before the request is enqueued,
// so that the run the change wakes sees it counted, for a controller that skips work while nothing it wakes on
// changed, as a rebalancer does; it must be cheap and never block. Each source is a store's Source or a WakeSource, or WakeSource
// panics.
func WakeSource(count func(), sources ...source.SyncingSource) source.SyncingSource {
	w := wakes{count: count}
	for _, src := range sources {
		s, ok := src.(waker)
		if !ok || s.mapped() {
			panic(fmt.Sprintf("WakeSource of a %T, which isn't a store's unmapped Source or a WakeSource", src))
		}
		w.sources = append(w.sources, s)
	}
	return w
}

type wakes struct {
	count   func()
	sources []waker
}

func (w wakes) Start(ctx context.Context, queue workqueue.TypedRateLimitingInterface[reconcile.Request]) error {
	w.wake(ctx, func() { queue.Add(reconcile.Request{}) })
	return nil
}

func (w wakes) wake(ctx context.Context, fn func()) {
	for _, src := range w.sources {
		src.wake(ctx, func() {
			if w.count != nil {
				w.count()
			}
			fn()
		})
	}
}

func (w wakes) WaitForSync(ctx context.Context) error {
	for _, src := range w.sources {
		if err := src.WaitForSync(ctx); err != nil {
			return err
		}
	}
	return nil
}

// waitForSync returns once synced does, polling it each 10ms, or ctx's error once it's done.
func waitForSync(ctx context.Context, synced func() bool) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if synced() {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for stores to sync, %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

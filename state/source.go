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
// the subset's Equal. A nil subset is every change of an entry. The subset runs twice on every change of the store, and
// is a Subset of this store, or Source panics, so a controller's wake and a DerivedField can share one. The request
// names the object the key is: a key is a name, or a types.NamespacedName. A store keyed by anything else, such as the
// synthetic Cluster{}, is a source only under Wake, which enqueues one empty request.
func (r Reader[K, O, D]) Source(sub subset[K, O, D]) source.SyncingSource {
	if sub != nil && sub.reader().s != r.s {
		panic(fmt.Sprintf("Source of a store of %s narrowed to a Subset of another", reflect.TypeFor[O]()))
	}
	return storeSource[K, O, D]{store: r, subset: sub}
}

type storeSource[K comparable, O, D any] struct {
	store Reader[K, O, D]
	// subset, if set, narrows the source to the changes of its subset.
	subset subset[K, O, D]
}

func (src storeSource[K, O, D]) Start(ctx context.Context, queue workqueue.TypedRateLimitingInterface[reconcile.Request]) error {
	var zero K
	if _, ok := request(zero); !ok {
		return fmt.Errorf("store keyed by %T can't name a request; watch it under state.Wake", zero)
	}
	src.subscribe(ctx, func(key K) {
		r, _ := request(key)
		queue.Add(r)
	})
	return nil
}

// subscribe calls fn with every key the store holds, then with each key whose change the source enqueues, until ctx is
// done.
func (src storeSource[K, O, D]) subscribe(ctx context.Context, fn func(K)) {
	s := src.store
	context.AfterFunc(ctx, s.subscribe(func(c Change[K, O, D]) {
		if src.changed(c) {
			fn(c.Key)
		}
	}))
	for key := range s.list() {
		fn(key)
	}
}

func (src storeSource[K, O, D]) wake(ctx context.Context, fn func()) {
	src.subscribe(ctx, func(K) { fn() })
}

func (src storeSource[K, O, D]) changed(c Change[K, O, D]) bool {
	if src.subset == nil || c.Existed != c.Exists {
		return true
	}
	return !src.subset.same(c)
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
func (src storeSource[K, O, D]) WaitForSync(ctx context.Context) error {
	return waitForSync(ctx, src.store)
}

// waker is a source Wake folds into one request: a store's Source, or a Wake.
type waker interface {
	source.SyncingSource
	// wake calls fn for every change the source enqueues, and for every key it holds when it starts, until ctx is done.
	wake(ctx context.Context, fn func())
}

// Wake makes sources enqueue one empty request for every change, for a controller that reconciles the whole cluster
// at once, such as a rebalancer: the controller runs when something changed, and the workqueue folds the changes made
// while it runs into one more run. count, if it isn't nil, is called for each change before the request is enqueued,
// so that the run the change wakes sees it counted, for a controller that skips work while nothing it wakes on
// changed, as a rebalancer does; it must be cheap and never block. Each source is a store's Source or a Wake, or Wake
// panics.
func Wake(count func(), sources ...source.SyncingSource) source.SyncingSource {
	w := wakes{count: count}
	for _, src := range sources {
		s, ok := src.(waker)
		if !ok {
			panic(fmt.Sprintf("Wake of a %T, which isn't a store's Source or a Wake", src))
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

// Merge starts each of sources on the controller's queue, and is synced once each is, for a controller that wakes on
// several stores' Sources and reconciles the key each request names, such as a Pod controller woken by its pods and by
// their PVCs, mapped to the pods that mount them. A request enqueued by more than one source is reconciled once, as
// the workqueue folds it. Unlike a Wake, it keeps each request, so a Wake can't fold it.
func Merge(sources ...source.SyncingSource) source.SyncingSource { return merged(sources) }

type merged []source.SyncingSource

func (m merged) Start(ctx context.Context, queue workqueue.TypedRateLimitingInterface[reconcile.Request]) error {
	for _, src := range m {
		if err := src.Start(ctx, queue); err != nil {
			return err
		}
	}
	return nil
}

func (m merged) WaitForSync(ctx context.Context) error {
	for _, src := range m {
		if err := src.WaitForSync(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Mapped starts src, such as a store's Source, on a queue that enqueues the requests to returns for each request src
// enqueues, and is synced once src is, for a controller that wakes on another kind's store, such as a Pod controller
// woken by a PVC's change, mapped to the pods that mount it. to runs on the goroutine that made the change, once the
// store's lock is released, so it reads the stores as they are then, or later: a request for a key that's gone maps
// only to what to finds without its entry. It's cheap and never blocks, and an empty result enqueues nothing. A Wake
// can't fold it.
func Mapped(src source.SyncingSource, to func(reconcile.Request) []reconcile.Request) source.SyncingSource {
	return mapped{SyncingSource: src, to: to}
}

type mapped struct {
	source.SyncingSource
	to func(reconcile.Request) []reconcile.Request
}

func (m mapped) Start(ctx context.Context, queue workqueue.TypedRateLimitingInterface[reconcile.Request]) error {
	return m.SyncingSource.Start(ctx, mappedQueue{TypedRateLimitingInterface: queue, to: m.to})
}

// mappedQueue is the controller's queue src enqueues on: each request src adds is added as the requests to maps it to.
type mappedQueue struct {
	workqueue.TypedRateLimitingInterface[reconcile.Request]
	to func(reconcile.Request) []reconcile.Request
}

func (q mappedQueue) Add(r reconcile.Request) {
	for _, req := range q.to(r) {
		q.TypedRateLimitingInterface.Add(req)
	}
}

func (q mappedQueue) AddAfter(r reconcile.Request, after time.Duration) {
	for _, req := range q.to(r) {
		q.TypedRateLimitingInterface.AddAfter(req, after)
	}
}

func (q mappedQueue) AddRateLimited(r reconcile.Request) {
	for _, req := range q.to(r) {
		q.TypedRateLimitingInterface.AddRateLimited(req)
	}
}

// Synced is a store, or anything else that reports whether it holds what its sources held when it started.
type Synced interface {
	Synced() bool
}

// waitForSync returns once every store is synced, polling each 10ms, or ctx's error once it's done.
func waitForSync(ctx context.Context, stores ...Synced) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if synced(stores) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for stores to sync, %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func synced(stores []Synced) bool {
	for _, s := range stores {
		if !s.Synced() {
			return false
		}
	}
	return true
}

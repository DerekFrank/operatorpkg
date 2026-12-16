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
	"sync/atomic"

	"k8s.io/apimachinery/pkg/types"
	toolscache "k8s.io/client-go/tools/cache"
	"k8s.io/utils/clock"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/awslabs/operatorpkg/state/overlay"
)

// Source is the newest version of each object of a keyed set that something outside the stores holds, such as a cloud
// provider's catalog, read on notification: a store from NewSourceStore follows one. The overlay client's Source of a
// kind is one, of its objects by namespaced name.
type Source[K comparable, O any] interface {
	// Get returns the newest version of the object under key, and whether the source holds one, read when it's called.
	// The object is the source's, shared and read-only.
	Get(key K) (O, bool)
	// Keys returns the key of every object the source holds, read when it's called.
	Keys() []K
	// Subscribe calls fn with the key of each object whose newest version may have changed, on the goroutine of the
	// change, after it's visible to Get, holding none of the source's locks, since fn reads the source. It returns a
	// func that stops it.
	Subscribe(fn func(K)) (stop func())
	// HasSynced returns whether the source holds what it first reports, such as an informer that has listed. A store
	// reads it only until it first returns true.
	HasSynced() bool
}

var _ Source[types.NamespacedName, client.Object] = (*overlay.Source)(nil)

// NewSourceStore returns the store of the objects src holds, keyed as src keys them. It's level-triggered: on each key
// src notifies, it reads the key's newest version from src and holds it, or drops the entry once src no longer holds
// one, so a version src skips or repeats never reaches it. It applies each notification on the goroutine that notified
// it, so a write that returns once src has notified it returns once the store holds it, and every Deriver from the
// store has run. An entry exists while src holds its object; Derived contributions to a key src doesn't hold wait in
// it, as an object store's do. It compares the object src returns with the one it holds by WithEqual's func, or by
// reflect.DeepEqual, and keeps the one it holds when they're equal.
//
// It's synced once src first is and it has applied every key src held then; Start waits for that, as a manager
// runnable. It builds the indexes and Derivers of opts into the store before it follows src, and joins g, which a
// controller registered through g waits on; a nil g panics. It takes WithIndex, WithDeriver, WithIssuer, WithNotetaker,
// WithEqual, WithClock and WithName, and panics on any other option, and as NewStore does on the indexes and Derivers
// it builds in. An O that's a client.Object panics: an API object's store is an object store, NewObjectStore, which
// orders an object's versions by its UID and resourceVersion.
func NewSourceStore[K comparable, O, D, N any](src Source[K, O], g *Gate, opts ...StoreOption) *Store[K, O, D, N] {
	if t := reflect.TypeFor[O](); t.Implements(reflect.TypeFor[client.Object]()) {
		panic(fmt.Sprintf("NewSourceStore of %s, a client.Object: an API object's store is an object store", t))
	}
	if g == nil {
		panic(fmt.Sprintf("NewSourceStore of %s without a gate: every source store joins the gate its readers wait on", reflect.TypeFor[O]()))
	}
	var clk clock.WithDelayedExecution = clock.RealClock{}
	var name string
	var equal func(a, b O) bool
	var b bindings[K, O, D, N]
	for _, opt := range opts {
		if b.add(opt) {
			continue
		}
		switch o := opt.(type) {
		case nameOption:
			name = o.name
		case clockOption:
			clk = o.clock
		case equalOption[O]:
			equal = o.equal
		default:
			panic(fmt.Sprintf("%T doesn't configure a source store of %s keyed by %T", opt, reflect.TypeFor[O](), *new(K)))
		}
	}
	c := newCore[K, O, D, N](clk)
	if equal != nil {
		c.equal = equal
	}
	f := &sourced[K, O, D, N]{core: c, src: src}
	c.objects = f
	b.index(c)
	s := &Store[K, O, D, N]{Reader[K, O, D, N]{c}}
	b.derive(s)
	joinGate(s, g, name)
	f.unsubscribe = src.Subscribe(f.apply)
	if src.HasSynced() {
		f.sweep()
	}
	return s
}

// sourced follows a Source into a store from NewSourceStore.
type sourced[K comparable, O, D, N any] struct {
	core  *core[K, O, D, N]
	src   Source[K, O]
	swept atomic.Bool
	// unsubscribe stops following src.
	unsubscribe func()
}

func (f *sourced[K, O, D, N]) synced() bool { return f.swept.Load() }

// start waits for src to sync, then applies every key it holds. Notifications meanwhile apply the newest version too,
// which is idempotent.
func (f *sourced[K, O, D, N]) start(ctx context.Context) error {
	if !f.swept.Load() && toolscache.WaitForCacheSync(ctx.Done(), f.src.HasSynced) {
		f.sweep()
	}
	<-ctx.Done()
	return nil
}

func (f *sourced[K, O, D, N]) stop() { f.unsubscribe() }

// sweep applies every key src holds, and delivers each one's entry to the store's subscribers on its own goroutine,
// before it reports the store swept, as an object store's sweep does.
func (f *sourced[K, O, D, N]) sweep() {
	for _, k := range f.src.Keys() {
		f.apply(k)
		f.core.touch(k)
	}
	f.swept.Store(true)
}

// apply holds the newest version of key's object. It reads it without the store's lock, and reads again after each
// commit, repeating while what it reads isn't what it committed, so that of two applies of a key on two goroutines,
// the last commit is from a read after every earlier one.
func (f *sourced[K, O, D, N]) apply(key K) {
	obj, ok := f.src.Get(key)
	for {
		c := f.core
		c.mu.Lock()
		c.feedLocked(key, obj, ok)
		c.unlock()
		again, held := f.src.Get(key)
		if held == ok && (!ok || c.equal(again, obj)) {
			return
		}
		obj, ok = again, held
	}
}

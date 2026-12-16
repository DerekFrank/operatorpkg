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
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/awslabs/operatorpkg/controller"
	"github.com/awslabs/operatorpkg/serrors"
	"github.com/awslabs/operatorpkg/state/internal/gatehook"
)

const (
	// gatePoll is how often the gate checks whether the state is hydrated.
	gatePoll = 50 * time.Millisecond
	// gateLog is how often the gate logs what it's still waiting on, when what it waits on hasn't changed.
	gateLog = 10 * time.Second
	// defaultCacheSyncTimeout is controller-runtime's CacheSyncTimeout for a manager that sets none, which bounds the
	// gate's wait as it bounds a controller's for its sources.
	defaultCacheSyncTimeout = 2 * time.Minute
)

// Gate is the one startup gate of a consumer's controllers: every controller registered through Register holds its
// Start until the state is hydrated, so that none acts on state that is still filling.
//
// The state is hydrated once everything that joined the gate is: each store built WithGate, or with a Deriver from
// one, once it's Synced, and each hook Await adds, such as a feed's first pass over what it feeds, once
// it says so. The gate checks them in the order they joined, which is the order the stores were built in, so it waits on,
// and names, the first that isn't hydrated. Hydration is bounded by the manager's CacheSyncTimeout, as an informer's sync
// is: a store or hook that isn't hydrated within it fails the manager with an error naming it, so that a replica that
// can't hydrate, such as one whose feed's upstream is down, fails its rollout rather than run controllers on partial
// state. Meanwhile the gate logs what it's waiting on whenever that changes, and every 10s.
//
// The gate opens once, and stays open: a store or hook joining after it's open doesn't hold it.
//
// The gate also records each store that joins it: RegisterHydrators adds each object or source store among them to
// the manager, and Close closes them all, so a consumer keeps no list of its stores.
//
//	g := state.NewGate()
//	pods := state.NewObjectStore[types.NamespacedName, *corev1.Pod, PodFields](podSource, g)
//	nodes := state.NewObjectStore[string, *corev1.Node, NodeFields](nodeSource, g,
//		state.WithDeriver(nodeUsage))
//	// The PVC driver feed fills a NewStore of each PVC's driver, which joins the gate through its first List.
//	g.Await("PVC drivers", pvcFeed.Pending)
//	_ = g.RegisterHydrators(ctx, m, pvcFeed) // adds pods and nodes to m
//	_ = g.Register(ctx, m, controllers...)
//	defer g.Close()
type Gate struct {
	mu sync.Mutex
	// checks are what the gate waits on, in the order they joined, under mu.
	checks []gateCheck
	// stores are the stores that joined, in the order they joined, under mu, and added how many of them
	// RegisterHydrators has added to a manager.
	stores []joinedStore
	added  int
	// done closes once the gate opens.
	done chan struct{}
	open sync.Once
	// opened is whether done is closed.
	opened atomic.Bool
	// add adds the gate's poll to the first manager Register registers controllers with.
	add sync.Once
}

// gateCheck is one thing the gate waits on.
type gateCheck struct {
	// name is what the gate logs and fails with while it waits on the check.
	name string
	// store is whether the check is a store's sync, as opposed to a hook's.
	store bool
	// pending returns what the check still waits on, or "" once it's hydrated.
	pending func() string
}

// joinedStore is a store that joined the gate.
type joinedStore struct {
	close func()
	// runnable is an object store or a source store, which follows its source once a manager starts it, or nil for a
	// store from NewStore.
	runnable manager.Runnable
}

// NewGate returns a gate that waits on nothing yet: build the stores WithGate, and add hooks with Await.
func NewGate() *Gate { return &Gate{done: make(chan struct{})} }

type gateOption struct{ gate *Gate }

func (gateOption) storeOption() {}

// WithGate makes the store join g as it's built: g waits for it to be Synced. A store built with a Deriver from a
// store that joined a gate joins it too, without WithGate. A store's sync is one-way, so once synced it holds the gate
// no more.
func WithGate(g *Gate) StoreOption {
	if g == nil {
		panic("WithGate of a nil Gate")
	}
	return gateOption{gate: g}
}

type nameOption struct{ name string }

func (nameOption) storeOption() {}

// WithName names the store name in the gate it joins, which logs and fails with the name while it waits on the store:
// the store's Kind, for a store whose Go type doesn't say it, such as an object store of an interface its kinds
// implement, or a NewStore store of a type named Object. A store built without it is named after its type (see
// storeName).
func WithName(name string) StoreOption { return nameOption{name: name} }

// Await makes g wait until pending returns "", for what fills the state from outside the stores' sources, such as a
// feed's first pass, or a source that isn't an informer. pending says what of name it still waits on, such as which PVC
// a driver feed hasn't resolved yet, or name itself for a hook with nothing more to say. g logs it with name while it
// waits, and fails with both once the CacheSyncTimeout passes; it logs again whenever the first check it waits on
// changes, not on each change of what pending returns. pending is called from the gate's poll, every 50ms until the
// gate opens, so it's cheap and never blocks.
func (g *Gate) Await(name string, pending func() string) {
	g.join(gateCheck{name: name, pending: pending})
}

// joinStore makes g wait until synced returns true, for a store named name, and records the store, its close and its
// runnable, if it's an object store.
func (g *Gate) joinStore(name string, synced func() bool, store joinedStore) {
	g.join(gateCheck{name: name, store: true, pending: func() string {
		if synced() {
			return ""
		}
		return name
	}})
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stores = append(g.stores, store)
}

// Close closes every store that joined the gate, as Store.Close does: each stops following its source and everything
// it follows, and keeps its entries. It's idempotent.
func (g *Gate) Close() {
	g.mu.Lock()
	stores := g.stores
	g.mu.Unlock()
	for _, s := range stores {
		s.close()
	}
}

func (g *Gate) join(c gateCheck) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.checks = append(g.checks, c)
}

func init() {
	gatehook.Pending = func(g any) (name, detail string) {
		name, detail, _ = g.(*Gate).pending()
		return name, detail
	}
}

// pending returns the first check, in the order they joined, that isn't hydrated: its name, the store's or the hook's,
// and what it says it waits on, which is the name for a store, or "", "" once every check is hydrated; and whether
// every store that joined has synced. statetest.Pending returns its name and detail. Past the first pending
// check it checks only stores, until one hasn't synced.
func (g *Gate) pending() (name, detail string, storesSynced bool) {
	g.mu.Lock()
	checks := g.checks
	g.mu.Unlock()
	for _, c := range checks {
		if name != "" && !c.store {
			continue
		}
		p := c.pending()
		if p == "" {
			continue
		}
		if name == "" {
			name, detail = c.name, p
		}
		if c.store {
			return name, detail, false
		}
	}
	return name, detail, true
}

// Hydrated returns whether the gate is open: every check that had joined it was hydrated at once. It's one-way, as the
// gate is, so a metric reads it as whether the state has hydrated since the replica started. A call that finds the state
// hydrated opens the gate, as the gate's poll would.
func (g *Gate) Hydrated() bool {
	if g.opened.Load() {
		return true
	}
	if name, _, _ := g.pending(); name != "" {
		return false
	}
	g.openGate()
	return true
}

func (g *Gate) openGate() {
	g.open.Do(func() {
		g.opened.Store(true)
		close(g.done)
	})
}

// Register registers controllers with m, each holding its runnables' Start until the gate opens: it's the one way a
// controller that reads the state is registered, so that none acts on state that is still filling. Each runnable keeps
// the group it runs in, leader-elected or not, and loses its warmup (a Warmup method): a warmup starts a runnable's
// sources before leader election and fails the manager unless they sync, and a store's Source syncs only once the store
// starts, which a standby's leader-elected stores never do. The first call adds the gate's poll to m, as a
// leader-elected runnable, which starts as the stores do; it fails, failing the manager, once the state hasn't hydrated
// within m's CacheSyncTimeout.
func (g *Gate) Register(ctx context.Context, m manager.Manager, controllers ...controller.Controller) error {
	var err error
	g.add.Do(func() {
		timeout := m.GetControllerOptions().CacheSyncTimeout
		if timeout == 0 {
			timeout = defaultCacheSyncTimeout
		}
		err = m.Add(manager.RunnableFunc(func(ctx context.Context) error { return g.poll(ctx, timeout) }))
	})
	if err != nil {
		return fmt.Errorf("adding the state's hydration gate, %w", err)
	}
	return register(ctx, gatedManager{Manager: m, done: g.done}, controllers)
}

// RegisterHydrators adds each object or source store that joined the gate to m, as a runnable that applies what its
// source holds once m's caches sync, each once however many times it's called, and registers hydrators with m: what
// fills the state from outside the stores' sources, such as a feed into a NewStore store, whose hooks the gate waits
// on. Neither is held by the gate, which it would hold in turn; a hydrator waits only on the stores it reads, through
// its sources, and loses its warmup, as Register's controllers do, since its sources are stores too.
func (g *Gate) RegisterHydrators(ctx context.Context, m manager.Manager, hydrators ...controller.Controller) error {
	g.mu.Lock()
	stores := g.stores[g.added:]
	g.added = len(g.stores)
	g.mu.Unlock()
	for _, s := range stores {
		if s.runnable == nil {
			continue
		}
		if err := m.Add(s.runnable); err != nil {
			return fmt.Errorf("adding a store, %w", err)
		}
	}
	return register(ctx, gatedManager{Manager: m, done: opened}, hydrators)
}

func register(ctx context.Context, m gatedManager, controllers []controller.Controller) error {
	for _, c := range controllers {
		if err := c.Register(ctx, m); err != nil {
			return fmt.Errorf("registering %T, %w", c, err)
		}
	}
	return nil
}

// poll polls the gate until the state is hydrated, then opens it, logging what it waits on as that changes, and every
// 10s. It returns an error naming what it waits on once timeout passes from its start.
func (g *Gate) poll(ctx context.Context, timeout time.Duration) error {
	started := time.Now()
	ticker := time.NewTicker(gatePoll)
	defer ticker.Stop()
	// stage is what the gate last logged waiting on, and storesSynced how long the stores took to sync, so that the log
	// says where the gate spent its time.
	var stage string
	var logged time.Time
	storesSynced := time.Duration(-1)
	for {
		name, detail, synced := g.pending()
		if synced && storesSynced < 0 {
			storesSynced = time.Since(started)
		}
		if name == "" || g.opened.Load() {
			g.openGate()
			log.FromContext(ctx).WithValues("duration", time.Since(started).String(), "stores-synced-after", storesSynced.String()).
				Info("state hydrated, starting controllers")
			return nil
		}
		if time.Since(started) >= timeout {
			return serrors.Wrap(errors.New("state didn't hydrate, timed out"), "waiting-on", name, "pending", detail, "timeout", timeout.String())
		}
		if name != stage || time.Since(logged) >= gateLog {
			stage, logged = name, time.Now()
			l := log.FromContext(ctx).WithValues("waiting-on", name, "elapsed", time.Since(started).String())
			if detail != name {
				l = l.WithValues("pending", detail)
			}
			l.Info("waiting for state to hydrate before starting controllers")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// opened is a gate that is open, for a gatedManager that only drops its runnables' warmup.
var opened = func() <-chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}()

// gatedManager is a manager whose runnables start once done is closed, without their warmup.
type gatedManager struct {
	manager.Manager
	done <-chan struct{}
}

// Add adds r to the manager, held until the gate opens, in the group r runs in, leader-elected or not, without r's
// warmup.
func (m gatedManager) Add(r manager.Runnable) error {
	return m.Manager.Add(gatedRunnable{runnable: r, done: m.done})
}

// gatedRunnable is a runnable that starts once done is closed, or never, if ctx is done first. It has no
// Warmup method, whatever the runnable it holds has, so the manager never warms it up.
type gatedRunnable struct {
	runnable manager.Runnable
	done     <-chan struct{}
}

func (g gatedRunnable) Start(ctx context.Context) error {
	select {
	case <-g.done:
	case <-ctx.Done():
		return nil
	}
	return g.runnable.Start(ctx)
}

// NeedLeaderElection is the runnable's, and true for one that doesn't say, as the manager reads a runnable that
// doesn't.
func (g gatedRunnable) NeedLeaderElection() bool {
	if le, ok := g.runnable.(manager.LeaderElectionRunnable); ok {
		return le.NeedLeaderElection()
	}
	return true
}

// gated is a store's core as a Deriver into another store reads it: the gate the store joined, or nil.
type gated interface{ joined() *Gate }

func (c *core[K, O, D, N]) joined() *Gate { return c.gate }

// joinGate makes the store s, built of opts' gate, or else the gate of a store a Deriver into it is from, join
// that gate, if there's one, as name, or else as storeName names it.
func joinGate[K comparable, O, D, N any](s *Store[K, O, D, N], explicit *Gate, name string) {
	c := s.s
	g := explicit
	if g == nil {
		g = c.inherited
	}
	if g == nil {
		return
	}
	c.gate = g
	if name == "" {
		name = storeName[K, O, D, N]()
	}
	store := joinedStore{close: s.Close}
	if c.objects != nil {
		store.runnable = s
	}
	g.joinStore(name, s.Synced, store)
}

// storeName names a store of K, O and D for the gate's log: its object's type, without a pointer, or, for a store of
// keys alone, its Derived fields' type, or else its key's.
func storeName[K comparable, O, D, N any]() string {
	for _, t := range []reflect.Type{reflect.TypeFor[O](), reflect.TypeFor[D](), reflect.TypeFor[K]()} {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Name() != "" {
			return t.Name()
		}
	}
	return reflect.TypeFor[O]().String()
}

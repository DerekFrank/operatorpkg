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
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
	ginkgo "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/awslabs/operatorpkg/state/internal/statetest"
	"github.com/awslabs/operatorpkg/state/overlay"
)

// recordingManager is a manager that records the runnables added to it, for a spec that starts them itself, with
// cacheSyncTimeout as its controllers' CacheSyncTimeout.
type recordingManager struct {
	manager.Manager
	mu               sync.Mutex
	runnables        []manager.Runnable
	cacheSyncTimeout time.Duration
}

func (m *recordingManager) Add(r manager.Runnable) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runnables = append(m.runnables, r)
	return nil
}

func (m *recordingManager) GetControllerOptions() config.Controller {
	return config.Controller{CacheSyncTimeout: m.cacheSyncTimeout}
}

// runnable returns the i-th runnable added.
func (m *recordingManager) runnable(i int) manager.Runnable {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runnables[i]
}

// start starts every runnable added but the gate's poll, the first, until ctx is done.
func (m *recordingManager) start(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.runnables[1:] {
		go func() { _ = r.Start(ctx) }()
	}
}

// gate starts the gate's poll, the first runnable added, until ctx is done, and returns what its Start returns.
func (m *recordingManager) gate(ctx context.Context) <-chan error {
	done := make(chan error, 1)
	r := m.runnable(0)
	go func() { done <- r.Start(ctx) }()
	return done
}

// startedController is a controller whose one runnable closes started once it starts.
type startedController struct {
	started chan struct{}
	leader  bool
}

func newStartedController(leader bool) startedController {
	return startedController{started: make(chan struct{}), leader: leader}
}

func (c startedController) Register(_ context.Context, m manager.Manager) error { return m.Add(c) }

func (c startedController) Start(ctx context.Context) error {
	close(c.started)
	<-ctx.Done()
	return nil
}

func (c startedController) NeedLeaderElection() bool { return c.leader }

// warmedController is a controller whose one runnable warms up, as a controller-runtime controller with warmup on does.
type warmedController struct{ startedController }

func (c warmedController) Register(_ context.Context, m manager.Manager) error { return m.Add(c) }

func (c warmedController) Warmup(context.Context) error { return nil }

// gateLogs records what the gate logs, a line each.
type gateLogs struct {
	mu    sync.Mutex
	lines []string
}

func (l *gateLogs) logger() logr.Logger {
	return funcr.New(func(prefix, args string) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.lines = append(l.lines, args)
	}, funcr.Options{})
}

func (l *gateLogs) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

// podStore and nodeStore are a Pod and a Node object store over from, which join g.
func podStore(from *statetest.Objects, g *Gate) *Store[types.NamespacedName, *corev1.Pod, struct{}, struct{}] {
	return objectStoreOf[types.NamespacedName, *corev1.Pod, struct{}, struct{}](from, WithGate(g))
}

func nodeStore(from *statetest.Objects, g *Gate, opts ...StoreOption) *Store[string, *corev1.Node, nodePods, struct{}] {
	return objectStoreOf[string, *corev1.Node, nodePods, struct{}](from, append([]StoreOption{WithGate(g)}, opts...)...)
}

var _ = ginkgo.Describe("Gate", func() {
	var g *Gate
	var m *recordingManager
	var c startedController
	var started context.Context
	var logs *gateLogs
	ginkgo.BeforeEach(func() {
		g = NewGate()
		m = &recordingManager{cacheSyncTimeout: time.Minute}
		c = newStartedController(true)
		logs = &gateLogs{}
		var stop func()
		started, stop = context.WithCancel(log.IntoContext(ctx, logs.logger()))
		ginkgo.DeferCleanup(stop)
	})

	ginkgo.It("should start no controller until every store that joined it has synced", func() {
		// The pod informer hasn't synced as the stores are built, as before its first List.
		unsynced := statetest.NewUnsyncedObjects()
		pods := podStore(unsynced, g)
		nodeStore(statetest.NewObjects(), g)
		Expect(g.Register(started, m, c)).To(Succeed())
		m.start(started)
		gate := m.gate(started)
		go func() { _ = pods.Start(started) }()

		Consistently(c.started, "300ms").ShouldNot(BeClosed(), "started before the pod store synced")
		name, _, _ := g.pending()
		Expect(name).To(Equal("Pod"))
		Expect(g.Hydrated()).To(BeFalse())
		unsynced.SetSynced()
		Eventually(c.started).Should(BeClosed())
		Eventually(gate).Should(Receive(BeNil()))
		Expect(g.Hydrated()).To(BeTrue())
	})
	ginkgo.It("should wait on the stores in the order they were built", func() {
		podStore(statetest.NewUnsyncedObjects(), g)
		nodeStore(statetest.NewUnsyncedObjects(), g)
		name, _, _ := g.pending()
		Expect(name).To(Equal("Pod"))
	})
	ginkgo.It("should hold an object store built with a Deriver from an unsynced store until that one syncs", func() {
		unsynced := statetest.NewUnsyncedObjects()
		pods := podStore(unsynced, g)
		count := DeriverOf[string, *corev1.Node](pods.Reader, func(_ types.NamespacedName, e Entry[*corev1.Pod, struct{}, struct{}]) string {
			return e.Object.Spec.NodeName
		}, func(types.NamespacedName, Entry[*corev1.Pod, struct{}, struct{}]) Sum[int] { return Sum[int]{N: 1} }, nodePodsFields.Pods)
		// The Node store's own source has synced.
		nodes := nodeStore(statetest.NewObjects(), g, WithDeriver(count))
		Expect(nodes.Synced()).To(BeFalse())
		g.mu.Lock()
		names := lo.Map(g.checks, func(c gateCheck, _ int) string { return c.name })
		g.mu.Unlock()
		Expect(names).To(Equal([]string{"Pod", "Node"}))
	})
	ginkgo.It("should name a store WithName", func() {
		pods := objectStoreOf[types.NamespacedName, *corev1.Pod, struct{}, struct{}](statetest.NewUnsyncedObjects(), WithGate(g), WithName("Workload"))
		count := DeriverOf[string, *corev1.Node](pods.Reader, func(_ types.NamespacedName, e Entry[*corev1.Pod, struct{}, struct{}]) string {
			return e.Object.Spec.NodeName
		}, func(types.NamespacedName, Entry[*corev1.Pod, struct{}, struct{}]) Sum[int] { return Sum[int]{N: 1} }, nodePodsFields.Pods)
		objectStoreOf[string, *corev1.Node, nodePods, struct{}](statetest.NewObjects(), WithGate(g), WithDeriver(count), WithName("Host"))
		NewStore[string, int, struct{}, struct{}](WithGate(g), WithName("Count"))
		g.mu.Lock()
		names := lo.Map(g.checks, func(c gateCheck, _ int) string { return c.name })
		g.mu.Unlock()
		Expect(names).To(Equal([]string{"Workload", "Host", "Count"}))
		name, _, _ := g.pending()
		Expect(name).To(Equal("Workload"))
	})
	ginkgo.It("should start no controller until a hook says it's hydrated", func() {
		nodeStore(statetest.NewObjects(), g)
		listed := atomic.Bool{}
		g.Await("PVC drivers", pendingUnless("PVC drivers", listed.Load))
		Expect(g.Register(started, m, c)).To(Succeed())
		m.start(started)
		gate := m.gate(started)

		Consistently(c.started, "300ms").ShouldNot(BeClosed(), "started before the PVC drivers were listed")
		name, detail, _ := g.pending()
		Expect(name).To(Equal("PVC drivers"))
		Expect(detail).To(Equal("PVC drivers"))
		listed.Store(true)
		Eventually(gate).Should(Receive(BeNil()))
		Eventually(c.started).Should(BeClosed())
	})
	ginkgo.It("should log what it waits on, and for how long, as that changes, and when the stores synced once it opens", func() {
		unsynced := statetest.NewUnsyncedObjects()
		pods := podStore(unsynced, g)
		pending := atomic.Pointer[string]{}
		pending.Store(lo.ToPtr("PVC default/data"))
		g.Await("PVC drivers", func() string { return *pending.Load() })
		Expect(g.Register(started, m, c)).To(Succeed())
		gate := m.gate(started)
		go func() { _ = pods.Start(started) }()

		Eventually(logs.all).Should(ContainElement(And(ContainSubstring(`"waiting-on"="Pod"`), ContainSubstring(`"elapsed"=`))))
		unsynced.SetSynced()
		Eventually(logs.all).Should(ContainElement(And(ContainSubstring(`"waiting-on"="PVC drivers"`), ContainSubstring(`"pending"="PVC default/data"`), ContainSubstring(`"elapsed"=`))))
		// What the hook waits on moving within it isn't a change of stage.
		pending.Store(lo.ToPtr("PVC default/logs"))
		Consistently(logs.all, "200ms").ShouldNot(ContainElement(ContainSubstring("PVC default/logs")))
		pending.Store(lo.ToPtr(""))
		Eventually(gate).Should(Receive(BeNil()))
		Expect(logs.all()).To(ContainElement(And(ContainSubstring("state hydrated"), ContainSubstring(`"stores-synced-after"=`), ContainSubstring(`"duration"=`))))
	})
	ginkgo.It("should fail, naming the store, once a store hasn't synced within the CacheSyncTimeout", func() {
		podStore(statetest.NewUnsyncedObjects(), g)
		m.cacheSyncTimeout = 200 * time.Millisecond
		Expect(g.Register(started, m, c)).To(Succeed())
		Eventually(m.gate(started), "5s").Should(Receive(MatchError(ContainSubstring("waiting-on=Pod"))))
		Expect(c.started).ToNot(BeClosed())
	})
	ginkgo.It("should fail, naming the hook, once a hook hasn't hydrated within the CacheSyncTimeout", func() {
		nodeStore(statetest.NewObjects(), g)
		g.Await("PVC drivers", func() string { return "PVC default/data" })
		m.cacheSyncTimeout = 200 * time.Millisecond
		Expect(g.Register(started, m, c)).To(Succeed())
		Eventually(m.gate(started), "5s").Should(Receive(MatchError(And(ContainSubstring("waiting-on=PVC drivers"), ContainSubstring("pending=PVC default/data")))))
		Expect(c.started).ToNot(BeClosed())
	})
	ginkgo.It("should stay open, and Hydrated, once it opens", func() {
		listed := atomic.Bool{}
		listed.Store(true)
		g.Await("PVC drivers", pendingUnless("PVC drivers", listed.Load))
		Expect(g.Hydrated()).To(BeTrue())
		listed.Store(false)
		g.Await("Predictions", func() string { return "Predictions" })
		Expect(g.Hydrated()).To(BeTrue())
		Expect(g.Register(started, m, c)).To(Succeed())
		m.start(started)
		Eventually(c.started).Should(BeClosed())
	})
	ginkgo.It("should keep whether each controller's runnable needs leader election, and add the poll once", func() {
		follower := newStartedController(false)
		Expect(g.Register(started, m, c)).To(Succeed())
		Expect(g.Register(started, m, follower)).To(Succeed())
		// The poll, then each controller's runnable.
		Expect(m.runnables).To(HaveLen(3))
		_, says := m.runnables[0].(manager.LeaderElectionRunnable)
		Expect(says).To(BeFalse(), "the poll runs once the manager is elected leader, as the stores do")
		Expect(m.runnables[1].(manager.LeaderElectionRunnable).NeedLeaderElection()).To(BeTrue())
		Expect(m.runnables[2].(manager.LeaderElectionRunnable).NeedLeaderElection()).To(BeFalse())
	})
	ginkgo.It("should add a controller's runnable without its warmup, which would wait on stores a standby never starts", func() {
		Expect(g.Register(started, m, warmedController{c})).To(Succeed())
		Expect(m.runnables).To(HaveLen(2))
		_, warms := m.runnables[1].(interface{ Warmup(context.Context) error })
		Expect(warms).To(BeFalse())
	})
	ginkgo.It("should close every store that joined it", func() {
		nodeClaims := objectStoreOf[types.NamespacedName, *corev1.Node, struct{}, struct{}](statetest.NewObjects(), WithGate(g))
		// The pools join the gate as the store their Deriver is from did.
		s := newPools(WithDeriver(DeriverOf(nodeClaims.Reader, poolOf, usageOf, usageField)))
		put(nodeClaims, nodeClaim("a", "x", 1, "2"))
		g.Close()
		put(nodeClaims, nodeClaim("b", "x", 2, "4"))
		_, ok := nodeClaims.Get(types.NamespacedName{Name: "b"})
		Expect(ok).To(BeFalse(), "an object store followed its source once the gate closed")
		Expect(fields(s, "x")).To(cpuAndCount(2, 1), "a Deriver followed its source once the gate closed")
		g.Close()
	})
	ginkgo.It("should start a hydrator at once, without its warmup", func() {
		pods := podStore(statetest.NewUnsyncedObjects(), g)
		NewStore[string, int, struct{}, struct{}](WithGate(g))
		Expect(g.RegisterHydrators(started, m, warmedController{c})).To(Succeed())
		Expect(m.runnables).To(HaveLen(2), "the object store that joined, then the hydrator, and no poll")
		Expect(m.runnables[0]).To(BeIdenticalTo(pods), "the object store, added as it is")
		_, warms := m.runnables[1].(interface{ Warmup(context.Context) error })
		Expect(warms).To(BeFalse())
		Expect(g.RegisterHydrators(started, m)).To(Succeed())
		Expect(m.runnables).To(HaveLen(2), "a store added once")
		go func() { _ = m.runnables[1].Start(started) }()
		Eventually(c.started).Should(BeClosed())
		Expect(g.Hydrated()).To(BeFalse())
	})

	ginkgo.Describe("in a manager", ginkgo.Ordered, func() {
		var env *envtest.Environment
		var cfg *rest.Config
		ginkgo.BeforeAll(func() {
			env = &envtest.Environment{Scheme: scheme.Scheme}
			cfg = lo.Must(env.Start())
			ginkgo.DeferCleanup(func() { Expect(env.Stop()).To(Succeed()) })
		})
		// holdLease makes another replica hold the lease name, so that a manager electing on it stays a standby.
		holdLease := func(name string) *coordinationv1.Lease {
			lease := &coordinationv1.Lease{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
				Spec: coordinationv1.LeaseSpec{
					HolderIdentity:       lo.ToPtr("another-replica"),
					LeaseDurationSeconds: lo.ToPtr(int32(3600)),
					AcquireTime:          &metav1.MicroTime{Time: time.Now()},
					RenewTime:            &metav1.MicroTime{Time: time.Now()},
				},
			}
			Expect(lo.Must(client.New(cfg, client.Options{})).Create(ctx, lease)).To(Succeed())
			return lease
		}
		// newManager returns a manager electing on the lease name, whose client overlays Pods and Nodes, with warmup on,
		// and the Pod and Node stores over it, which join g, added to it, and the Pod store's Reader.
		newManager := func(lease string, cacheSyncTimeout time.Duration) (manager.Manager, Reader[types.NamespacedName, *corev1.Pod, struct{}, struct{}]) {
			var overlaid *overlay.Client
			mgr := lo.Must(manager.New(cfg, manager.Options{
				Scheme:                  scheme.Scheme,
				LeaderElection:          true,
				LeaderElectionID:        lease,
				LeaderElectionNamespace: "default",
				LeaseDuration:           lo.ToPtr(2 * time.Second),
				RenewDeadline:           lo.ToPtr(time.Second),
				RetryPeriod:             lo.ToPtr(200 * time.Millisecond),
				Metrics:                 metricsserver.Options{BindAddress: "0"},
				HealthProbeBindAddress:  "0",
				Controller:              config.Controller{EnableWarmup: lo.ToPtr(true), CacheSyncTimeout: cacheSyncTimeout, SkipNameValidation: lo.ToPtr(true)},
				NewClient: func(cfg *rest.Config, opts client.Options) (client.Client, error) {
					c, err := client.New(cfg, opts)
					if err != nil {
						return nil, err
					}
					overlaid, err = overlay.New(ctx, c, opts.Cache.Reader.(cache.Informers), &corev1.Pod{}, &corev1.Node{})
					return overlaid, err
				},
			}))
			pods := NewObjectStore[types.NamespacedName, *corev1.Pod, struct{}, struct{}](lo.Must(overlaid.Source(&corev1.Pod{})), g)
			NewObjectStore[string, *corev1.Node, struct{}, struct{}](lo.Must(overlaid.Source(&corev1.Node{})), g)
			ginkgo.DeferCleanup(g.Close)
			// The gate adds the stores that joined it, each once however many times RegisterHydrators is called.
			Expect(g.RegisterHydrators(started, mgr)).To(Succeed())
			return mgr, pods.Reader
		}
		// watching is a controller-runtime controller, warmed up with the manager's warmup on, woken by the pod store.
		watching := func(name string, pods Reader[types.NamespacedName, *corev1.Pod, struct{}, struct{}]) registered {
			return func(_ context.Context, m manager.Manager) error {
				return builder.ControllerManagedBy(m).Named(name).WatchesRawSource(pods.Source(nil)).
					Complete(reconcile.Func(func(context.Context, reconcile.Request) (reconcile.Result, error) { return reconcile.Result{}, nil }))
			}
		}
		// run starts mgr until the spec ends, and returns what its Start returns, which the spec's end waits for.
		run := func(mgr manager.Manager) <-chan error {
			failed := make(chan error, 1)
			running, stop := context.WithCancel(started)
			go func() { failed <- mgr.Start(running) }()
			ginkgo.DeferCleanup(func() {
				stop()
				Eventually(failed, "10s").Should(Receive())
			})
			return failed
		}

		ginkgo.It("should run a standby with warmup on, whose controllers and hydrators wait on stores it never starts", func() {
			const lease = "standby-warmup"
			holdLease(lease)
			const cacheSyncTimeout = time.Second
			mgr, pods := newManager(lease, cacheSyncTimeout)
			Expect(g.RegisterHydrators(started, mgr, watching(fmt.Sprintf("%s-hydrator", lease), pods))).To(Succeed())
			Expect(g.Register(started, mgr, watching(fmt.Sprintf("%s-controller", lease), pods), c)).To(Succeed())
			failed := run(mgr)
			Consistently(failed, 4*cacheSyncTimeout).ShouldNot(Receive(), "the standby's manager failed")
			Expect(c.started).ToNot(BeClosed())
			Expect(g.Hydrated()).To(BeFalse())
		})
		ginkgo.It("should hold a leader-elected standby's controllers until it's elected, then open once its stores sync", func() {
			const lease = "standby-elected"
			held := holdLease(lease)
			mgr, _ := newManager(lease, 10*time.Second)
			follower := newStartedController(false)
			Expect(g.Register(started, mgr, c, follower)).To(Succeed())
			failed := run(mgr)
			Consistently(c.started, "1s").ShouldNot(BeClosed(), "a standby's leader-elected controller started")
			Expect(follower.started).ToNot(BeClosed(), "a standby's controller started before the gate opened")
			Expect(g.Hydrated()).To(BeFalse())
			// The other replica goes, and this one is elected.
			Expect(lo.Must(client.New(cfg, client.Options{})).Delete(ctx, held)).To(Succeed())
			Eventually(c.started, "10s").Should(BeClosed())
			Expect(follower.started).To(BeClosed())
			Expect(g.Hydrated()).To(BeTrue())
			Expect(failed).ToNot(Receive())
		})
	})
})

// registered is a controller that is its Register func.
type registered func(context.Context, manager.Manager) error

func (r registered) Register(ctx context.Context, m manager.Manager) error { return r(ctx, m) }

// pendingUnless returns a gate hook that waits on name until hydrated returns true.
func pendingUnless(name string, hydrated func() bool) func() string {
	return func() string {
		if hydrated() {
			return ""
		}
		return name
	}
}

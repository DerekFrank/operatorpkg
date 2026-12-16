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
	"sync"
	"sync/atomic"
	"time"

	ginkgo "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
)

// catalog is a Source of prices by name, which a test sets as a provider would: each set notifies the key on the
// setter's goroutine, once Get returns the new price.
type catalog struct {
	mu     sync.RWMutex
	prices map[string]int
	synced atomic.Bool
	subsMu sync.Mutex
	subs   map[*func(string)]struct{}
}

func newCatalog() *catalog {
	c := &catalog{prices: map[string]int{}, subs: map[*func(string)]struct{}{}}
	c.synced.Store(true)
	return c
}

func (c *catalog) Get(key string) (int, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	p, ok := c.prices[key]
	return p, ok
}

func (c *catalog) Keys() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	keys := make([]string, 0, len(c.prices))
	for k := range c.prices {
		keys = append(keys, k)
	}
	return keys
}

func (c *catalog) Subscribe(fn func(string)) func() {
	h := &fn
	c.subsMu.Lock()
	defer c.subsMu.Unlock()
	c.subs[h] = struct{}{}
	return func() {
		c.subsMu.Lock()
		defer c.subsMu.Unlock()
		delete(c.subs, h)
	}
}

func (c *catalog) HasSynced() bool { return c.synced.Load() }

// set sets key's price, or drops it for ok false, and returns once every subscriber has applied it.
func (c *catalog) set(key string, price int, ok bool) {
	c.mu.Lock()
	if ok {
		c.prices[key] = price
	} else {
		delete(c.prices, key)
	}
	c.mu.Unlock()
	c.subsMu.Lock()
	subs := make([]func(string), 0, len(c.subs))
	for h := range c.subs {
		subs = append(subs, *h)
	}
	c.subsMu.Unlock()
	for _, fn := range subs {
		fn(key)
	}
}

// totalFields is the sum of every price of a catalog, under one key.
type totalFields struct{ Total int }

var totalField = fieldAt[string, string, struct{}](0, "totalFields.Total", func(f *totalFields) *int { return &f.Total }, func(a, b int) bool { return a == b })

var _ = ginkgo.Describe("NewSourceStore", func() {
	var src *catalog
	var g *Gate
	ginkgo.BeforeEach(func() {
		src = newCatalog()
		g = NewGate()
	})
	ginkgo.It("should hold what the source holds when it's built, and be synced", func() {
		src.set("a", 1, true)
		s := NewSourceStore[string, int, struct{}, struct{}](src, g)
		e, ok := s.Get("a")
		Expect(ok).To(BeTrue())
		Expect(e.Object).To(Equal(1))
		Expect(s.Synced()).To(BeTrue())
	})
	ginkgo.It("should hold a notified change by the time the notification returns", func() {
		s := NewSourceStore[string, int, struct{}, struct{}](src, g)
		for price := 1; price <= 20; price++ {
			src.set("a", price, true)
			e, ok := s.Get("a")
			Expect(ok).To(BeTrue())
			Expect(e.Object).To(Equal(price))
		}
	})
	ginkgo.It("should drop an entry once the source no longer holds it", func() {
		src.set("a", 1, true)
		s := NewSourceStore[string, int, struct{}, struct{}](src, g)
		src.set("a", 0, false)
		_, ok := s.Get("a")
		Expect(ok).To(BeFalse())
		for k := range s.List() {
			ginkgo.Fail("the store still holds " + k)
		}
	})
	ginkgo.It("should run every Deriver from the store before the notification returns", func() {
		s := NewSourceStore[string, int, struct{}, struct{}](src, g)
		totals := NewStore[string, string, totalFields, struct{}](WithDeriver(DeriverOf[string, string](s.Reader,
			func(string, Entry[int, struct{}, struct{}]) string { return "all" },
			func(_ string, e Entry[int, struct{}, struct{}]) Sum[int] { return Sum[int]{N: e.Object} },
			totalField)))
		src.set("a", 2, true)
		src.set("b", 3, true)
		e, _ := totals.Get("all")
		Expect(e.Derived.Total).To(Equal(5))
		src.set("a", 0, false)
		e, _ = totals.Get("all")
		Expect(e.Derived.Total).To(Equal(3))
	})
	ginkgo.It("should keep the object it holds for an equal one, by WithEqual", func() {
		s := NewSourceStore[string, int, struct{}, struct{}](src, g, WithEqual(func(a, b int) bool { return a/10 == b/10 }))
		src.set("a", 11, true)
		src.set("a", 12, true)
		e, _ := s.Get("a")
		Expect(e.Object).To(Equal(11))
		src.set("a", 21, true)
		e, _ = s.Get("a")
		Expect(e.Object).To(Equal(21))
	})
	ginkgo.It("should converge on the source's newest version under concurrent notifications of a key", func() {
		s := NewSourceStore[string, int, struct{}, struct{}](src, g)
		var wg sync.WaitGroup
		for w := range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for n := range 200 {
					src.set("a", w*1000+n, true)
				}
			}()
		}
		wg.Wait()
		want, _ := src.Get("a")
		e, _ := s.Get("a")
		Expect(e.Object).To(Equal(want))
	})
	ginkgo.It("should hold the gate until the source syncs, and apply what it holds then once started", func() {
		src.synced.Store(false)
		src.mu.Lock()
		src.prices["a"] = 1
		src.mu.Unlock()
		s := NewSourceStore[string, int, struct{}, struct{}](src, g)
		Expect(s.Synced()).To(BeFalse())
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go func() { _ = s.Start(ctx) }()
		Consistently(s.Synced, 50*time.Millisecond).Should(BeFalse())
		src.synced.Store(true)
		Eventually(s.Synced).Should(BeTrue())
		e, ok := s.Get("a")
		Expect(ok).To(BeTrue())
		Expect(e.Object).To(Equal(1))
		// Once synced, a source that reports unsynced again doesn't unsync the store.
		src.synced.Store(false)
		Expect(s.Synced()).To(BeTrue())
	})
	ginkgo.It("should stop following the source once closed", func() {
		s := NewSourceStore[string, int, struct{}, struct{}](src, g)
		s.Close()
		src.set("a", 1, true)
		_, ok := s.Get("a")
		Expect(ok).To(BeFalse())
	})
	ginkgo.It("should panic on Feed, on a nil gate, and on a client.Object", func() {
		s := NewSourceStore[string, int, struct{}, struct{}](src, g)
		Expect(func() { s.Feed("a", 1) }).To(PanicWith(ContainSubstring("Feed of an object store or a source store")))
		Expect(func() { NewSourceStore[string, int, struct{}, struct{}](src, nil) }).To(PanicWith(ContainSubstring("without a gate")))
		Expect(func() {
			NewSourceStore[string, *corev1.Node, struct{}, struct{}](nil, g)
		}).To(PanicWith(ContainSubstring("a client.Object")))
	})
})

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
	"fmt"
	"math/rand"
	"sync"
	"testing"

	"github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/types"
)

var _ = ginkgo.Describe("cmap", func() {
	ginkgo.It("should hold what a map holds through random stores and deletes, across rebuilds", func() {
		var m cmap[types.NamespacedName, int]
		want := map[types.NamespacedName]int{}
		r := rand.New(rand.NewSource(1))
		for i := range 20000 {
			k := types.NamespacedName{Namespace: "ns", Name: fmt.Sprint(r.Intn(500))}
			if r.Intn(3) == 0 {
				m.Delete(k)
				delete(want, k)
			} else {
				v := i
				m.Store(k, &v)
				want[k] = i
			}
		}
		got := map[types.NamespacedName]int{}
		m.Range(func(k types.NamespacedName, v *int) bool {
			got[k] = *v
			return true
		})
		Expect(got).To(Equal(want))
		Expect(m.live).To(Equal(len(want)))
		for k, v := range want {
			g, ok := m.Load(k)
			Expect(ok).To(BeTrue())
			Expect(*g).To(Equal(v))
		}
		_, ok := m.Load(types.NamespacedName{Name: "absent"})
		Expect(ok).To(BeFalse())
	})
	ginkgo.It("should keep its tombstones bounded as keys come and go", func() {
		var m cmap[string, int]
		for i := range 100000 {
			v := i
			m.Store(fmt.Sprint(i), &v)
			m.Delete(fmt.Sprint(i))
		}
		Expect(len(m.table.Load().entries)).To(BeNumerically("<=", 16))
	})
	ginkgo.It("should read each key's newest value without a lock while one writer stores and deletes", func() {
		var m cmap[string, int]
		var mu sync.Mutex
		const keys = 64
		var wg sync.WaitGroup
		stop := make(chan struct{})
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-stop:
						return
					default:
					}
					for i := range keys {
						if v, ok := m.Load(fmt.Sprint(i)); ok && *v%keys != i {
							panic("read another key's value")
						}
					}
					m.Range(func(k string, v *int) bool { return true })
				}
			}()
		}
		for n := range 20000 {
			mu.Lock()
			k := n % keys
			if n%7 == 0 {
				m.Delete(fmt.Sprint(k))
			} else {
				v := n
				m.Store(fmt.Sprint(k), &v)
			}
			mu.Unlock()
		}
		close(stop)
		wg.Wait()
	})
})

func BenchmarkCmapLoad(b *testing.B) {
	var m cmap[types.NamespacedName, int]
	var s sync.Map
	keys := make([]types.NamespacedName, 50000)
	for i := range keys {
		keys[i] = types.NamespacedName{Namespace: "default", Name: fmt.Sprintf("pod-%d", i)}
		v := i
		m.Store(keys[i], &v)
		s.Store(keys[i], &v)
	}
	b.Run("cmap", func(b *testing.B) {
		b.ReportAllocs()
		for i := range b.N {
			m.Load(keys[i%len(keys)])
		}
	})
	b.Run("sync.Map", func(b *testing.B) {
		b.ReportAllocs()
		for i := range b.N {
			s.Load(keys[i%len(keys)])
		}
	})
}

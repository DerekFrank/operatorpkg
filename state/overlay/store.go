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

package overlay

import (
	"container/heap"
	"maps"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	"k8s.io/apimachinery/pkg/types"
	toolscache "k8s.io/client-go/tools/cache"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/awslabs/operatorpkg/state/internal/objkey"
)

type overlay struct {
	entries sync.Map
	w       atomic.Uint64
	newest  atomic.Uint64

	heapMu sync.Mutex
	byRV   rvHeap

	pinMu  sync.Mutex
	pinned map[uint64]int

	indexMu sync.RWMutex
	indexed map[indexKey]map[types.NamespacedName]struct{}

	cached func(types.NamespacedName) bool
	// lookup reads the informer's own object, without the tombstones; nil without an informer store.
	lookup func(objkey.Name) (client.Object, bool)
	// tombstones are the UIDs of the objects the client deleted, a *tombstone by key, which reads hide while the
	// informer's store still holds them.
	tombstones sync.Map
	buriedN    atomic.Int64

	informer cache.Informer
	store    toolscache.Store

	handlersMu  sync.RWMutex
	keyHandlers map[*func(types.NamespacedName)]struct{}
}

type entry struct {
	obj       client.Object
	rv        uint64
	indexKeys []indexKey
	created   bool
}

type indexKey struct {
	field, value string
}

func (e *entry) newerThan(cached client.Object) bool {
	rv := parseResourceVersion(cached.GetResourceVersion())
	return rv != 0 && e.rv > rv
}

func parseResourceVersion(resourceVersion string) uint64 {
	rv, err := strconv.ParseUint(resourceVersion, 10, 64)
	if err != nil {
		return 0
	}
	return rv
}

func newOverlay() *overlay {
	return &overlay{pinned: map[uint64]int{}, indexed: map[indexKey]map[types.NamespacedName]struct{}{},
		keyHandlers: map[*func(types.NamespacedName)]struct{}{}}
}

func (o *overlay) standsIn(key types.NamespacedName, e *entry) bool {
	return e.created || (o.cached != nil && o.cached(key))
}

func (o *overlay) record(obj client.Object, indexers map[string]client.IndexerFunc, created bool) {
	rv := parseResourceVersion(obj.GetResourceVersion())
	if rv == 0 || rv <= o.w.Load() {
		return
	}
	key := client.ObjectKeyFromObject(obj)
	e := &entry{obj: obj, rv: rv, created: created}
	for field, indexer := range indexers {
		for _, value := range indexer(obj) {
			e.indexKeys = append(e.indexKeys, indexKey{field: field, value: value})
		}
	}
	for {
		cur, loaded := o.entries.LoadOrStore(key, e)
		if !loaded {
			break
		}
		if cur.(*entry).rv >= rv {
			return
		}
		e.created = created || cur.(*entry).created
		if o.entries.CompareAndSwap(key, cur, e) {
			break
		}
	}
	storeMax(&o.newest, rv)
	o.indexMu.Lock()
	for _, k := range e.indexKeys {
		if o.indexed[k] == nil {
			o.indexed[k] = map[types.NamespacedName]struct{}{}
		}
		o.indexed[k][key] = struct{}{}
	}
	o.indexMu.Unlock()
	o.heapMu.Lock()
	heap.Push(&o.byRV, rvItem{rv: rv, key: key, entry: e})
	o.heapMu.Unlock()
}

func (o *overlay) unindex(key types.NamespacedName, e *entry) {
	o.indexMu.Lock()
	defer o.indexMu.Unlock()
	var current []indexKey
	if v, ok := o.entries.Load(key); ok {
		current = v.(*entry).indexKeys
	}
	for _, k := range e.indexKeys {
		if slices.Contains(current, k) {
			continue
		}
		delete(o.indexed[k], key)
		if len(o.indexed[k]) == 0 {
			delete(o.indexed, k)
		}
	}
}

func (o *overlay) indexedKeys(k indexKey) []types.NamespacedName {
	o.indexMu.RLock()
	defer o.indexMu.RUnlock()
	return slices.Collect(maps.Keys(o.indexed[k]))
}

func (o *overlay) observe(raw any) {
	if tombstone, ok := raw.(toolscache.DeletedFinalStateUnknown); ok {
		raw = tombstone.Obj
	}
	obj, ok := raw.(client.Object)
	if !ok {
		return
	}
	if rv := parseResourceVersion(obj.GetResourceVersion()); rv != 0 {
		storeMax(&o.w, rv)
	}
	key := client.ObjectKeyFromObject(obj)
	o.prune(key)
	o.pinMu.Lock()
	safe := o.w.Load()
	for w0 := range o.pinned {
		safe = min(safe, w0)
	}
	o.pinMu.Unlock()
	evicted := []types.NamespacedName{key}
	o.heapMu.Lock()
	for len(o.byRV) > 0 && o.byRV[0].rv <= safe {
		item := heap.Pop(&o.byRV).(rvItem)
		if o.entries.CompareAndDelete(item.key, item.entry) {
			if item.key != key {
				evicted = append(evicted, item.key)
			}
		}
		o.unindex(item.key, item.entry)
	}
	o.heapMu.Unlock()
	o.notifyKeys(evicted...)
}

// remove forgets the client's writes of an object the server removed, hides the informer's copy of it, and notifies the
// handlers.
func (o *overlay) remove(obj client.Object) {
	key := client.ObjectKeyFromObject(obj)
	o.forget(key)
	o.bury(obj)
	o.notifyKeys(key)
}

// tombstone is the UIDs of the objects under one key the client deleted that the informer's store may still hold:
// each object deleted since the informer's store last held none of them, so that one name deleted, recreated and
// deleted again within the informer's lag hides each. It's replaced, never changed.
type tombstone struct {
	uids []types.UID // bounded: the objects of one name deleted within the informer's lag
}

// has returns whether the tombstone buries uid; a nil tombstone buries nothing.
func (t *tombstone) has(uid types.UID) bool { return t != nil && slices.Contains(t.uids, uid) }

// bury records that the client deleted the object, so that reads hide the informer's copy of it until the informer's
// store drops it. A new object under the same name has another UID, and reads show it.
func (o *overlay) bury(obj client.Object) {
	key := client.ObjectKeyFromObject(obj)
	uid := obj.GetUID()
	for {
		v, loaded := o.tombstones.Load(key)
		if !loaded {
			if _, loaded := o.tombstones.LoadOrStore(key, &tombstone{uids: []types.UID{uid}}); !loaded {
				o.buriedN.Add(1)
				break
			}
			continue
		}
		t := v.(*tombstone)
		if t.has(uid) || o.tombstones.CompareAndSwap(key, t, &tombstone{uids: append(slices.Clip(t.uids), uid)}) {
			break
		}
	}
	// The informer may have delivered the delete before the tombstone was stored; prune after storing it, since the
	// informer's store only moves forward.
	o.prune(key)
}

// prune drops each UID of the key's tombstone the informer's store no longer holds, and the tombstone once it buries
// none. The informer's store holds one object per key, so a tombstone keeps at most its UID once pruned.
func (o *overlay) prune(key types.NamespacedName) {
	var k objkey.Name
	for {
		v, ok := o.tombstones.Load(key)
		if !ok {
			return
		}
		t := v.(*tombstone)
		if k.Key == "" {
			k = objkey.Of(key)
		}
		cached, inCache := o.lookupCache(k)
		var kept []types.UID
		if inCache && t.has(cached.GetUID()) {
			kept = []types.UID{cached.GetUID()}
		}
		switch {
		case len(kept) == len(t.uids):
			return
		case len(kept) == 0:
			if o.tombstones.CompareAndDelete(key, t) {
				o.buriedN.Add(-1)
				return
			}
		case o.tombstones.CompareAndSwap(key, t, &tombstone{uids: kept}):
			return
		}
	}
}

// buried returns whether the overlay holds a tombstone.
func (o *overlay) buried() bool { return o.buriedN.Load() > 0 }

func (o *overlay) lookupCache(key objkey.Name) (client.Object, bool) {
	if o.lookup == nil {
		return nil, false
	}
	return o.lookup(key)
}

// hidden returns whether obj, the informer's copy of an object, is one the client deleted.
func (o *overlay) hidden(obj client.Object) bool {
	if !o.buried() {
		return false
	}
	return o.tombstoneOf(client.ObjectKeyFromObject(obj)).has(obj.GetUID())
}

// buriedTombstones returns each key's tombstone, or nil when the overlay holds none. A read of the informer's objects
// takes them before it reads: a tombstone is pruned as soon as the informer's store drops the object it buries, so a
// read that copied the object before the informer dropped it must hide it even though the tombstone is gone.
func (o *overlay) buriedTombstones() map[types.NamespacedName]*tombstone {
	if !o.buried() {
		return nil
	}
	tombstones := map[types.NamespacedName]*tombstone{}
	o.tombstones.Range(func(key, t any) bool {
		tombstones[key.(types.NamespacedName)] = t.(*tombstone)
		return true
	})
	return tombstones
}

// tombstoneOf returns key's tombstone, nil for none.
func (o *overlay) tombstoneOf(key types.NamespacedName) *tombstone {
	if !o.buried() {
		return nil
	}
	v, ok := o.tombstones.Load(key)
	if !ok {
		return nil
	}
	return v.(*tombstone)
}

// hiddenSince returns whether obj, the informer's copy of an object, is one the client deleted, either by now or by the
// time the read that copied obj started, which buried holds.
func (o *overlay) hiddenSince(buried map[types.NamespacedName]*tombstone, obj client.Object) bool {
	return buried[client.ObjectKeyFromObject(obj)].has(obj.GetUID()) || o.hidden(obj)
}

// cachedVisible returns the informer's object under key, unless the client deleted it.
func (o *overlay) cachedVisible(key objkey.Name) (client.Object, bool) {
	obj, ok := o.lookupCache(key)
	if !ok || o.hidden(obj) {
		return nil, false
	}
	return obj, true
}

// newestOf returns the newest version of the object under key the overlay knows, without copying it: the client's own
// write when it's newer than the informer's, or the informer's, unless the client deleted it.
func (o *overlay) newestOf(key objkey.Name) (client.Object, bool) {
	cached, inCache := o.cachedVisible(key)
	e, ok := o.get(key.NamespacedName)
	switch {
	case ok && inCache && e.newerThan(cached), ok && !inCache && e.created:
		return e.obj, true
	case inCache:
		return cached, true
	}
	return nil, false
}

func (o *overlay) notifyKeys(keys ...types.NamespacedName) {
	o.handlersMu.RLock()
	defer o.handlersMu.RUnlock()
	for h := range o.keyHandlers {
		for _, key := range keys {
			(*h)(key)
		}
	}
}

func (o *overlay) forget(key types.NamespacedName) {
	v, ok := o.entries.Load(key)
	if !ok || !o.entries.CompareAndDelete(key, v) {
		return
	}
	o.unindex(key, v.(*entry))
}

func (o *overlay) get(key types.NamespacedName) (*entry, bool) {
	v, ok := o.entries.Load(key)
	if !ok || v.(*entry).rv <= o.w.Load() {
		return nil, false
	}
	return v.(*entry), true
}

func (o *overlay) begin() uint64 {
	o.pinMu.Lock()
	defer o.pinMu.Unlock()
	w0 := o.w.Load()
	o.pinned[w0]++
	return w0
}

func (o *overlay) end(w0 uint64) {
	o.pinMu.Lock()
	defer o.pinMu.Unlock()
	if o.pinned[w0]--; o.pinned[w0] == 0 {
		delete(o.pinned, w0)
	}
}

func (o *overlay) visible(w0 uint64) *pinnedEntries {
	return &pinnedEntries{overlay: o, w0: w0}
}

func (o *overlay) visibleWith(w0 uint64, k indexKey) *pinnedEntries {
	keys := o.indexedKeys(k)
	return &pinnedEntries{overlay: o, w0: w0, keys: &keys}
}

type pinnedEntries struct {
	overlay *overlay
	w0      uint64
	keys    *[]types.NamespacedName
}

func (p *pinnedEntries) get(key types.NamespacedName) (*entry, bool) {
	v, ok := p.overlay.entries.Load(key)
	if !ok || v.(*entry).rv <= p.w0 {
		return nil, false
	}
	return v.(*entry), true
}

func storeMax(v *atomic.Uint64, rv uint64) {
	for {
		cur := v.Load()
		if rv <= cur || v.CompareAndSwap(cur, rv) {
			return
		}
	}
}

type rvItem struct {
	rv    uint64
	key   types.NamespacedName
	entry *entry
}

type rvHeap []rvItem

func (h rvHeap) Len() int           { return len(h) }
func (h rvHeap) Less(i, j int) bool { return h[i].rv < h[j].rv }
func (h rvHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *rvHeap) Push(x any)        { *h = append(*h, x.(rvItem)) }
func (h *rvHeap) Pop() any {
	old := *h
	item := old[len(old)-1]
	*h = old[:len(old)-1]
	return item
}

func (o *overlay) len() int {
	n := 0
	o.entries.Range(func(any, any) bool { n++; return true })
	return n
}

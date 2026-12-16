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

// Package state keeps the objects in a cluster and the fields an operator derives about them, permits and notes among
// them, in stores: maps from a key to an entry {Object, Derived}. It knows no object kinds.
package state

import (
	"fmt"
	"iter"
	"reflect"
	"slices"
	"sync"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/clock"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Entry describes one object: the object itself, the fields Derivers compute about it from other stores, permits
// among them, and the notes Notetakers write about it.
type Entry[O, D, N any] struct {
	// Object is what the entry is about: an API object in an object store, a Go type a feed reports in a store from
	// NewStore, or the zero O for an entry of such a store that exists only by its contributions.
	Object O
	// Derived are the fields computed from other stores, written only by Derivers, and the permits an Issuer issues
	// on them: everything a rebuild of the store from its objects reproduces, and the permits the decisions in flight
	// hold until their objects count. A read hides a permit whose Until passed, as its expiry will, as it hides a note.
	Derived D
	// Notes are the fields Notetakers write, one each: records about the object that no rebuild from the objects
	// reproduces, such as a NodePool's drift back-off. A store without notes has a struct{}. A read hides a note
	// whose Until passed, as its expiry will.
	Notes N
	// versions are the versions of the Derived fields commits changed, which a handle's VersionOf reads, by slot.
	versions fieldVersions
	// meta are the versions of the note fields Jots changed, and the deadlines of the notes and permits on the entry
	// that expire, nil for an entry with none. Shared and never changed, as Derived is.
	meta *entryMeta[D, N]
	// objectVersion is the version the store gave Object when it applied it, from the counter its field versions take
	// theirs from, so that two reads of an entry hold one object exactly when their objectVersions are equal.
	objectVersion uint64
	// unheld are the Derived fields without the permits on them, each permit field as its sources' real records alone
	// make it, or nil while they're Derived itself: kept beside Derived from the commit that sets the two apart, a hold
	// or a real record a hold counts in place of, until the one that brings them together, so that a read WithoutPermits
	// takes no lock, and a change of an entry carries both, which a Source compares. Shared and never changed, as
	// Derived is.
	unheld *D
}

// Equal reports whether e and o are one version of an entry: the same object as the store applied it, every Derived
// field at the same version (VersionOf), every note at the same version and deadline, and the same fields without
// holds. It compares no object or field, so it's as cheap for any O, D and N: a store's touch, or a commit that left
// every field as it was, changes no version.
func (e Entry[O, D, N]) Equal(o Entry[O, D, N]) bool {
	return e.objectVersion == o.objectVersion && e.versions.same(o.versions) && e.meta == o.meta && e.unheld == o.unheld
}

// withoutPermits returns e with its Derived fields without what's held on them, and its Notes as they are.
func (e Entry[O, D, N]) withoutPermits() Entry[O, D, N] {
	if e.unheld != nil {
		e.Derived = *e.unheld
	}
	return e
}

// entrySubset returns the Subset of store's entries that is the whole entry, an DeriverOf's of a Reader, for one
// whose key or contribution reads the entry's Derived fields, such as a pod's eviction cost onto its Node, which reads
// the pod's own Derived.Cost. A Deriver of it recomputes on every change and touch without comparing subsets: an
// entry moves on nearly every change, so keeping what to compare with costs more than the recomputes it saves. A
// Deriver that reads less takes a narrower Subset, as one that reads only the object takes ObjectSubset.
func entrySubset[K comparable, O, D, N any](store Reader[K, O, D, N]) *Subset[K, O, D, N, Entry[O, D, N]] {
	t := SubsetOf(store, func(_ K, e Entry[O, D, N]) Entry[O, D, N] { return e })
	t.entry = true
	return t
}

// entryChange is a change of one key's entry. Existed and Exists say whether the entry existed before and after.
type entryChange[K comparable, O, D, N any] struct {
	Key             K
	Old, New        Entry[O, D, N]
	Existed, Exists bool
	// touched is whether a sweep's touch made the change, which changes nothing, so that a Deriver compares the
	// entry with the one its record was computed from rather than skip it from the change alone.
	touched bool
}

// slot is what a store keeps under a key: the entry, and whether it exists. A key's Derived can wait in a slot for the
// object, such as the pods bound to a Node the store hasn't seen yet. A slot never changes once stored.
type slot[O, D, N any] struct {
	entry  Entry[O, D, N]
	exists bool
	// fed is whether a feed reports the entry's object, in a store from NewStore, whose entry exists while it's fed or
	// contributed to.
	fed bool
	// gone are the UIDs an object store removed under the key while its source still holds them, so that a stale read
	// of one is dropped.
	gone []types.UID
}

// core is a store's state, shared by its Reader and its Store.
type core[K comparable, O, D, N any] struct {
	slots cmap[K, slot[O, D, N]] // written under mu, read without it
	// none is the slot load returns for a key without one, which every caller only reads.
	none slot[O, D, N]

	mu sync.Mutex
	// refs counts each key's contributions, holds among them, under mu.
	refs        map[K]int
	subscribers []*func(entryChange[K, O, D, N])
	// pending are the changes made under mu, notified once it's released.
	pending []entryChange[K, O, D, N]
	// pendingBuf is the slice pending appends to, taken from pendingBufs, or nil for one allocated: the unlock clears
	// it once notified and puts it back, so that a commit's changes reuse a slice an earlier commit notified from.
	pendingBuf  *[]entryChange[K, O, D, N]
	pendingBufs sync.Pool // of *[]entryChange[K, O, D, N]
	// writing is one more than the index in pending of the change of the write whose terms the selector Derivers
	// re-resolve (touchedLocked), or 0: what they contribute to the written key in the same commit merges into it.
	writing int
	// objects follows the source of an object store, the overlay's Source of its kind, or of a store from
	// NewSourceStore; it's nil in a store from NewStore.
	objects feed
	// sources are the Derivers into the store, by Deriver; it's synced once they are.
	sources map[any]func() bool
	// stops are what Close stops, by owner: each Deriver into the store and the expiry timer.
	stops map[any]func()
	// gones are told of each key whose object goes, by owner: each Deriver into the store, which ends the holds
	// there.
	gones map[any]func(K)
	// closed is whether Close ran.
	closed bool
	// indexes are the store's Indexes, kept under mu.
	indexes []indexer[K, O, D, N]
	// listeners are the Derivers keyed by selectors onto the store, told under mu of the terms each write touches.
	listeners []termListener[K]
	// watched counts the terms the listeners register on, by each term's Index, under mu: a write builds the terms of
	// only the indexes some selector registers on, so that one that moves an entry under an index no selector reads, such
	// as a pod binding to a Node, touches nothing.
	watched map[any]int
	// touched holds the terms of each write being stored, under mu: a write nested in another's stores its own after
	// the outer write's, and drops them once it's stored, so that a write's terms take no allocation of their own.
	touched []term
	// equal is whether Feed's object equals the one held, which Feed then doesn't set: WithEqual's, or
	// reflect.DeepEqual.
	equal func(a, b O) bool
	// clock is what holds expire on, through expiry.
	clock  clock.WithDelayedExecution
	expiry expiry[K]
	// fields are the Derived fields the Derivers into the store write, each once, under mu.
	fields []*registeredField[D]
	// version is the store's newest version, under mu: each object the store applies, and each field a commit changes,
	// takes the next.
	version uint64
	// indexStates are the state of each index built into the store, by its Index or LabelIndex, written only as the
	// store is built, so read without mu.
	indexStates map[any]any
	// derived are the state of each Deriver built into the store, its *builtField, by the Deriver, under mu.
	derived map[any]any
	// writers are the *builtFields writing each Derived field, by its slot, in the order they were built, under mu.
	writers map[int][]any
	// written are the slots of the Derived fields an Issuer writes, each once, under mu.
	written map[int]bool
	// noted are the slots of the note fields a Notetaker writes, each once, under mu.
	noted map[int]bool
	// gate is the Gate the store joined as it was built, or nil, and inherited the gate of the first store a
	// Deriver into it is from that joined one, which it joins without WithGate. Both are written only as the store
	// is built.
	gate, inherited *Gate
}

// Reader reads a store: Get, List, Synced, and Source, the one way to follow it. A package that owns stores exports
// Readers, so that a store's entries are written only by the writers its model names; read-only code takes a Reader.
type Reader[K comparable, O, D, N any] struct{ s *core[K, O, D, N] }

// Store is a store and its writes: Feed, of a store from NewStore; its Issuers and Notetakers, attached as it's
// built (WithIssuer, WithNotetaker), write the permits and notes of its entries.
type Store[K comparable, O, D, N any] struct{ Reader[K, O, D, N] }

func newCore[K comparable, O, D, N any](clk clock.WithDelayedExecution) *core[K, O, D, N] {
	c := &core[K, O, D, N]{refs: map[K]int{}, sources: map[any]func() bool{}, stops: map[any]func(){}, gones: map[any]func(K){},
		clock: clk, equal: func(a, b O) bool { return reflect.DeepEqual(a, b) }, indexStates: map[any]any{}, derived: map[any]any{},
		writers: map[int][]any{}, written: map[int]bool{}, noted: map[int]bool{}}
	c.stops[&c.expiry] = c.stopExpiry
	return c
}

// NewStore returns a store of Go types a feed reports, such as a PVC's resolved driver, or of keys alone, such as the
// singleton Cluster{} or a zone's unhealthy Node counts: an entry exists while a feed reports its object (Feed) or
// something contributes to it, a Deriver or a permit: a note is only ever on an entry whose object is fed. An entry that exists only by its contributions holds the
// zero O, so its reader reads its key. Its permits and notes expire on the clock WithClock gives, or on the real clock;
// Feed compares objects by WithEqual's func, or by reflect.DeepEqual. WithIndex and WithDeriver build indexes and
// Derivers into it as it's built, WithIssuer and WithNotetaker attach its writers after them, and WithGate makes it join a Gate, as a Deriver from a store that joined one
// does, named WithName. It takes no other option, and panics naming one that doesn't configure it, such
// as another store's. An O that's a client.Object panics: an API object's store is an object store, and a NewStore
// object never reaches a client write. Building in an index or a Deriver panics as WithIndex, LabelIndexOn and
// DeriverOf say: one built into the store twice.
func NewStore[K comparable, O, D, N any](opts ...StoreOption) *Store[K, O, D, N] {
	if t := reflect.TypeFor[O](); t.Implements(reflect.TypeFor[client.Object]()) {
		panic(fmt.Sprintf("NewStore of %s, a client.Object: an API object's store is an object store", t))
	}
	var clk clock.WithDelayedExecution = clock.RealClock{}
	var equal func(a, b O) bool
	var g *Gate
	var name string
	var b bindings[K, O, D, N]
	for _, opt := range opts {
		if b.add(opt) {
			continue
		}
		switch o := opt.(type) {
		case gateOption:
			g = o.gate
		case nameOption:
			name = o.name
		case clockOption:
			clk = o.clock
		case equalOption[O]:
			equal = o.equal
		default:
			panic(fmt.Sprintf("%T doesn't configure a store from NewStore of %s", opt, reflect.TypeFor[O]()))
		}
	}
	c := newCore[K, O, D, N](clk)
	if equal != nil {
		c.equal = equal
	}
	b.index(c)
	s := &Store[K, O, D, N]{Reader[K, O, D, N]{c}}
	b.derive(s)
	joinGate(s, g, name)
	return s
}

// Get returns key's entry, and whether it exists. An entry that doesn't exist can hold Derived contributions waiting
// for its object, which Get returns. The object is the store's own, which every reader shares: a caller never changes
// it, and changes a DeepCopy instead, such as one it writes through the client. Derived is shared too, and never
// changes. With WithoutPermits, its fields leave out the permits on them, and keep the notes. A note or a permit past
// its Until reads as ended, before its expiry runs, so Get reads the store's clock for an entry with one that expires: never
// call it under a lock the clock's AfterFunc takes, as a fake clock's does.
func (r Reader[K, O, D, N]) Get(key K, opts ...readOption) (Entry[O, D, N], bool) {
	if withoutPermitsIn(opts) {
		return r.unheld(key)
	}
	return r.get(key)
}

// readOption is an option of a read: a Reader's Get or List, or an Index's List. WithoutPermits is the one there is.
type readOption struct {
	withoutPermits bool
}

// WithoutPermits is the option of a read, a Reader's Get or List or an Index's List, that returns each entry's Derived
// fields without the permits on them: each permit field as its sources' real records alone make it, as though no
// permit were, and its Notes as they are, since nothing real replaces a note. Each entry keeps them beside
// its Derived fields while a permit sets them apart, so such a read takes no lock, and is of the same moment as the
// entry.
func WithoutPermits() readOption { return readOption{withoutPermits: true} }

// withoutPermitsIn returns whether opts has WithoutPermits.
func withoutPermitsIn(opts []readOption) bool {
	for _, o := range opts {
		if o.withoutPermits {
			return true
		}
	}
	return false
}

// unheld returns key's entry with its Derived fields without the holds on them.
func (r Reader[K, O, D, N]) unheld(key K) (Entry[O, D, N], bool) {
	e, ok := r.get(key)
	return e.withoutPermits(), ok
}

// get returns key's entry as Get does, without copying it.
func (r Reader[K, O, D, N]) get(key K) (Entry[O, D, N], bool) {
	sl, ok := r.s.slots.Load(key)
	if !ok {
		return Entry[O, D, N]{}, false
	}
	return r.s.visible(sl.entry), sl.exists
}

// List returns every entry that exists. Each entry is from one moment, but different entries may be from different
// moments. Each object is the store's own, as Get's is, its notes are as Get reads them, and its fields leave out the
// permits WithoutPermits. Listing the
// entries that return a value, such as the pods bound to a Node, is an Index's List.
func (r Reader[K, O, D, N]) List(opts ...readOption) iter.Seq2[K, Entry[O, D, N]] {
	if !withoutPermitsIn(opts) {
		return r.list()
	}
	return func(yield func(K, Entry[O, D, N]) bool) {
		for k, e := range r.list() {
			if !yield(k, e.withoutPermits()) {
				return
			}
		}
	}
}

// list returns every entry that exists, as List does, without copying it.
func (r Reader[K, O, D, N]) list() iter.Seq2[K, Entry[O, D, N]] {
	return func(yield func(K, Entry[O, D, N]) bool) {
		r.s.slots.Range(func(k K, sl *slot[O, D, N]) bool {
			return !sl.exists || yield(k, r.s.visible(sl.entry))
		})
	}
}

// subscribe calls fn with each change of an entry that exists before or after it, and returns a func that stops it. fn
// runs on the goroutine that made the change, after the store's lock is released, so it must be cheap and never block:
// it updates a counter or enqueues. A closed store keeps no subscribers, so subscribe to one calls fn with nothing.
func (r Reader[K, O, D, N]) subscribe(fn func(entryChange[K, O, D, N])) func() {
	s := r.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return func() {}
	}
	sub := &fn
	s.subscribers = append(slices.Clip(s.subscribers), sub)
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.subscribers = slices.DeleteFunc(slices.Clone(s.subscribers), func(other *func(entryChange[K, O, D, N])) bool { return other == sub })
	}
}

// Synced returns whether the store holds what its sources held when it started: an object store has applied every key
// its source held once it synced, and every Deriver into the store has applied its source's entries.
func (r Reader[K, O, D, N]) Synced() bool {
	s := r.s
	if s.objects != nil && !s.objects.synced() {
		return false
	}
	// A Deriver can add a source while a caller polls; read the sources under the lock, and call them after it,
	// since each reads another store.
	s.mu.Lock()
	sources := make([]func() bool, 0, len(s.sources))
	for _, synced := range s.sources {
		sources = append(sources, synced)
	}
	s.mu.Unlock()
	for _, synced := range sources {
		if !synced() {
			return false
		}
	}
	return true
}

// touch stores key's entry again in a new slot and notifies its subscribers, so that the Derivers from the store
// recompute key's contribution: a store's sweep does, so that it reports synced only once the Derivers from it ran
// for every object it held.
func (c *core[K, O, D, N]) touch(key K) {
	c.mu.Lock()
	cur, ok := c.load(key)
	if !ok || !cur.exists {
		c.mu.Unlock()
		return
	}
	next := *cur
	c.slots.Store(key, &next)
	c.appendChangeLocked(entryChange[K, O, D, N]{Key: key, Old: cur.entry, New: next.entry, Existed: true, Exists: true, touched: true})
	c.unlock()
}

// Close stops everything that keeps the store current or holds a timer on it, and everything that follows it: an
// object store stops following its source, each Deriver into it stops following its source, after which the permits
// and notes against it don't expire, and its expiry timer stops, after which none expires. It drops every subscriber, so each
// Deriver from it and each Source a controller follows sees no change from it again, and a later subscriber is
// never added. The entries stay as they were. It's idempotent.
func (s *Store[K, O, D, N]) Close() {
	c := s.s
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	stops := make([]func(), 0, len(c.stops)+1)
	for _, stop := range c.stops {
		stops = append(stops, stop)
	}
	c.stops = map[any]func(){}
	c.subscribers = nil
	if c.objects != nil {
		stops = append(stops, c.objects.stop)
	}
	c.mu.Unlock()
	// Each stop takes the lock of the store it stops following, or this one's.
	for _, stop := range stops {
		stop()
	}
}

// Feed sets key's object in a store from NewStore, or removes it with the zero object, which drops the entry unless
// something still contributes to it. An object store's or a source store's source feeds it, so Feed of one panics.
func (s *Store[K, O, D, N]) Feed(key K, obj O) {
	c := s.s
	if c.objects != nil {
		panic("Feed of an object store or a source store")
	}
	c.mu.Lock()
	c.feedLocked(key, obj, !reflect.ValueOf(&obj).Elem().IsZero())
	c.unlock()
}

// unlock releases the lock, notifies the changes made under it, and then arms the expiry timer if a write under it
// moved the timer's deadline, so that nothing calls the clock under the lock.
func (c *core[K, O, D, N]) unlock() {
	changed, buf, subscribers, arm := c.pending, c.pendingBuf, c.subscribers, c.expiry.rearm
	c.pending, c.pendingBuf, c.expiry.rearm = nil, nil, false
	c.mu.Unlock()
	notify(subscribers, changed)
	c.keepPending(changed, buf)
	if arm {
		c.arm()
	}
}

func (c *core[K, O, D, N]) load(key K) (*slot[O, D, N], bool) {
	sl, ok := c.slots.Load(key)
	if !ok {
		return &c.none, false
	}
	return sl, true
}

// write is which of an entry's fields an update writes: the Derived fields, which count what's held, and the fields
// without holds (Entry.unheld), which count each source's real record. A source no hold counts in place of moves both
// alike; a hold moves the Derived fields alone, and a real record a hold counts in place of the unheld fields alone.
type write uint8

const (
	// writeBoth writes a source's real record no hold counts in place of: Derived, and the unheld fields while they're
	// kept apart.
	writeBoth write = iota
	// writeHeld writes a hold, or the move between it and its source's real record: Derived alone, keeping the unheld
	// fields apart as they were.
	writeHeld
	// writeUnheld writes the real record of a source a hold counts in place of: the unheld fields alone.
	writeUnheld
)

// derivedLocked updates key's Derived field f, or its field without holds, as w says, in the copy of its slot it
// stores, and adds refs to the key's contributions, unless it writes only the field without holds: update replaces the
// field, in the D it's given, and shares the rest, changing no map or slice it holds, and f takes a new version if it
// changed. An entry of a store from NewStore exists while it's fed or has a contribution. The fields without holds are
// kept apart from Derived only while some field differs between them.
func (c *core[K, O, D, N]) derivedLocked(f *registeredField[D], key K, update func(*D), refs int, w write) {
	cur, _ := c.load(key)
	next := *cur
	switch w {
	case writeUnheld:
		before := cur.entry.withoutPermits().Derived
		unheld := before
		update(&unheld)
		if !f.changed(&before, &unheld) {
			return
		}
		next.entry.unheld = c.apartLocked(&next.entry.Derived, &unheld)
		c.storeLocked(key, cur, &next)
		return
	case writeHeld:
		if next.entry.unheld == nil {
			unheld := cur.entry.Derived
			next.entry.unheld = &unheld
		}
		update(&next.entry.Derived)
		next.entry.unheld = c.apartLocked(&next.entry.Derived, next.entry.unheld)
	case writeBoth:
		update(&next.entry.Derived)
		if cur.entry.unheld != nil {
			unheld := *cur.entry.unheld
			update(&unheld)
			next.entry.unheld = c.apartLocked(&next.entry.Derived, &unheld)
		}
	}
	c.committedLocked(f, key, cur, &next, refs)
}

// committedLocked versions f in next, the copy of key's slot cur a write of f made, adds refs to the key's
// contributions, and stores next.
func (c *core[K, O, D, N]) committedLocked(f *registeredField[D], key K, cur, next *slot[O, D, N], refs int) {
	next.entry.versions = c.versionLocked(f, &cur.entry, &next.entry)
	if c.refs[key] += refs; c.refs[key] == 0 {
		delete(c.refs, key)
	}
	if exists := cur.fed || c.refs[key] != 0; c.objects == nil && exists != cur.exists {
		next.exists = exists
	}
	c.storeLocked(key, cur, next)
}

// apartLocked returns unheld, the fields without holds of an entry whose Derived fields are derived, or nil once every
// field the store's Derivers write is the same in both, by its handle's equal.
func (c *core[K, O, D, N]) apartLocked(derived, unheld *D) *D {
	for _, f := range c.fields {
		if f.permits && f.changed(derived, unheld) {
			return unheld
		}
	}
	return nil
}

// feedLocked sets key's object as objectLocked does, unless it holds an equal one.
func (c *core[K, O, D, N]) feedLocked(key K, obj O, ok bool) {
	if cur, _ := c.load(key); cur.fed == ok && (!ok || c.equal(cur.entry.Object, obj)) {
		return
	}
	c.objectLocked(key, obj, ok)
}

// objectLocked sets key's object, or removes it with ok false, which drops the entry, unless, in a store from NewStore,
// something still contributes to it; Derived waits for the next object.
func (c *core[K, O, D, N]) objectLocked(key K, obj O, ok bool) {
	cur, _ := c.load(key)
	next := *cur
	next.fed = ok
	next.exists = ok || (c.objects == nil && c.refs[key] != 0)
	next.entry.Object = obj
	c.version++
	next.entry.objectVersion = c.version
	c.storeLocked(key, cur, &next)
	if cur.fed && !ok {
		c.goneLocked(key)
	}
}

// storeLocked stores next under key, or deletes the slot once its entry doesn't exist and nothing contributes to it,
// counted or real, and records the change of an entry that existed before or after. It indexes next before storing it, so a reader that
// reads the new slot finds it in the indexes.
func (c *core[K, O, D, N]) storeLocked(key K, cur, next *slot[O, D, N]) {
	var touched []term
	if cur.exists || next.exists {
		// The terms go on c.touched, past those of the writes this one is nested in, which it leaves as they were.
		base := len(c.touched)
		c.indexLocked(key, cur, next)
		touched = c.touched[base:len(c.touched):len(c.touched)]
		defer func() { clear(c.touched[base:]); c.touched = c.touched[:base] }()
	}
	// The selector Derivers re-resolve the sources on the terms the write touched once it's stored, in the same
	// commit, so that what they contribute to key lands on the slot stored, and is notified after the write: a write
	// that stores no entry touches nothing.
	if next.exists || c.refs[key] != 0 || len(next.gone) != 0 || next.entry.unheld != nil {
		c.slots.Store(key, next)
	} else {
		c.slots.Delete(key)
	}
	if !cur.exists && !next.exists {
		return
	}
	change := entryChange[K, O, D, N]{Key: key, Existed: cur.exists, Exists: next.exists}
	if cur.exists {
		change.Old = cur.entry
	}
	if next.exists {
		change.New = next.entry
	}
	written := c.appendPendingLocked(change)
	outer := c.writing
	c.writing = written + 1
	c.touchedLocked(key, touched)
	c.writing = outer
}

// appendPendingLocked adds change to what the unlock notifies, and returns its index there. It's merged into the change
// of the write being re-resolved (writing), or else into the change before it, when that's of the same key, which it
// left existing, and change keeps it existing: one write and what the selector Derivers contribute to it in the
// same commit (touchedLocked) notify as one change, though the commit moves contributions off other keys between the
// two, so that a subscriber never sees the entry without them. A change that deletes the entry, or one after it, isn't
// merged, so that every deletion is notified.
func (c *core[K, O, D, N]) appendPendingLocked(change entryChange[K, O, D, N]) int {
	merges := func(i int) bool {
		prev := &c.pending[i]
		if prev.Key != change.Key || !prev.Exists || !change.Existed || !change.Exists {
			return false
		}
		prev.New = change.New
		return true
	}
	// The written key's change takes change only while it's the key's newest: the changes after it are the commit's
	// moves off other keys, few.
	if i := c.writing - 1; i >= 0 && c.pending[i].Key == change.Key && !slices.ContainsFunc(c.pending[i+1:], func(p entryChange[K, O, D, N]) bool { return p.Key == change.Key }) && merges(i) {
		return i
	}
	if n := len(c.pending); n > 0 && merges(n-1) {
		return n - 1
	}
	c.appendChangeLocked(change)
	return len(c.pending) - 1
}

// pendingBufMax is the largest slice of changes an unlock keeps for the next commit: a sweep's commit of many is dropped.
const pendingBufMax = 64

// appendChangeLocked appends change to pending, starting it on a slice an earlier commit notified from if one is kept.
func (c *core[K, O, D, N]) appendChangeLocked(change entryChange[K, O, D, N]) {
	if c.pending == nil {
		if buf, ok := c.pendingBufs.Get().(*[]entryChange[K, O, D, N]); ok {
			c.pendingBuf, c.pending = buf, (*buf)[:0]
		}
	}
	c.pending = append(c.pending, change)
}

// keepPending clears changed, the slice an unlock notified, and keeps it in pendingBufs for a later commit, in buf, the
// pointer it was taken in, or a new one.
func (c *core[K, O, D, N]) keepPending(changed []entryChange[K, O, D, N], buf *[]entryChange[K, O, D, N]) {
	if cap(changed) == 0 || cap(changed) > pendingBufMax {
		return
	}
	clear(changed)
	if buf == nil {
		buf = new([]entryChange[K, O, D, N])
	}
	*buf = changed[:0]
	c.pendingBufs.Put(buf)
}

// touchedLocked tells each selector Deriver onto the store of the terms a write of key touched.
func (c *core[K, O, D, N]) touchedLocked(key K, touched []term) {
	if len(touched) == 0 {
		return
	}
	for _, l := range c.listeners {
		l.touchedLocked(key, touched)
	}
}

func notify[K comparable, O, D, N any](subscribers []*func(entryChange[K, O, D, N]), changed []entryChange[K, O, D, N]) {
	for _, c := range changed {
		for _, subscriber := range subscribers {
			(*subscriber)(c)
		}
	}
}

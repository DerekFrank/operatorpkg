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
	"reflect"
	"slices"
	"time"
	"unsafe"
)

// NoteField is a field of the Notes of a store of K, O, D and N, of type F, which its one Notetaker writes with
// contributions of type C: a record about the entry's object that no rebuild from the objects reproduces, such as a
// NodePool's drift back-off. A note is about the entry it's on, and ends once the entry's object goes or another UID
// replaces it, so an object recreated under the key never reads its predecessor's.
//
// Each Jot folds its contribution c into the field under the store's lock, as c.Update(field, prev): field is the
// field's value as the store holds it, and prev the contribution the Jot before wrote, the zero C if none did or the
// note ended since. A Value[V], +state:contribution=value, replaces the field with each write. A contribution of its
// own merges each write into the field, such as one that keeps the first time it's given. The zero C ends the note,
// or resets it, as its Update defines. Update is pure and cheap: it reads no store and no clock, and calls no writer,
// since it runs under the store's lock.
//
// It isn't a DerivedField or a PermitField: no Deriver writes it. Its slot is among the Notes' own, apart from the Derived fields'. Make
// one with NoteFieldAt, as a generated handle of a field of a kind's Notes struct is. Its one Notetaker is NotetakerOf
// it.
type NoteField[K comparable, O, D, N, F any, C Contribution[F, C]] struct {
	slot int
	name string
	// set is whether NoteFieldAt made the field, which the zero NoteField, naming no field, isn't.
	set bool
	// offset is the field's offset in an N.
	offset uintptr
}

// NoteFieldAt returns the NoteField of the field ptr picks out of an N, named name, at slot among N's fields, which a
// Jot compares with equal to tell whether it changed the field, as DerivedFieldAt does of a D. K, O and D are the store's,
// and C the field's contribution, which the caller names. It panics as DerivedFieldAt does.
func NoteFieldAt[K comparable, O, D any, C Contribution[F, C], N, F any](slot int, name string, ptr func(*N) *F, equal func(a, b F) bool) NoteField[K, O, D, N, F, C] {
	return NoteField[K, O, D, N, F, C]{slot: slot, name: name, set: true, offset: slotAt(slot, name, ptr, equal)}
}

// at returns the field in n.
func (f NoteField[K, O, D, N, F, C]) at(n *N) *F {
	return (*F)(unsafe.Add(unsafe.Pointer(n), f.offset))
}

// describe names the field, by its name, or its type and slot for a field without one.
func (f NoteField[K, O, D, N, F, C]) describe() string {
	if f.name != "" {
		return f.name
	}
	return fmt.Sprintf("the note field of %s at slot %d", reflect.TypeFor[N](), f.slot)
}

// notetakerOption configures a Notetaker: InvalidatedBy.
type notetakerOption struct {
	// moved is InvalidatedBy's func(read, current Entry[O, D, N]) bool: whether the subset moved since read.
	moved any
}

// InvalidatedBy is the option of a Notetaker whose writes are computed from sub of the entry, such as the NodeClaim's
// UID and whether it's deleting for a nomination of its node: each Jot names the read it computed its contribution
// from with Since, and is refused if sub of the current entry no longer Equals sub of the read. sub is pure and cheap,
// as a Subset's func is: it reads no store and no clock, and runs under the store's lock.
func InvalidatedBy[T Equaler[T], O, D, N any](sub func(Entry[O, D, N]) T) notetakerOption {
	return notetakerOption{moved: func(read, cur Entry[O, D, N]) bool { return !sub(read).Equal(sub(cur)) }}
}

// JotOption is an option of a Jot, or of an Issue: Since, or Until.
type JotOption struct {
	// since is Since's read, an Entry[O, D, N], or nil.
	since any
	// until is Until's deadline, or the zero time.
	until time.Time
}

// Since is the option of a Jot whose contribution is computed from read, the entry as the caller read it, for a
// Notetaker InvalidatedBy a subset of it: the Jot is refused if the subset moved since. A Jot of a Notetaker without
// InvalidatedBy panics on it, as does an Issue.
func Since[O, D, N any](read Entry[O, D, N]) JotOption { return JotOption{since: read} }

// Until is the option of a Jot, or of an Issue, that ends the note, or the permit, at deadline on the store's clock:
// the store expires it then, notifying its entry, and a read of the entry hides a note or a permit past its deadline
// however late the expiry runs. Without it, or with the zero time, a note or a permit never expires. A later Jot replaces the
// note's deadline with its own.
func Until(deadline time.Time) JotOption { return JotOption{until: deadline} }

// untilOf returns the deadline of an Issue's opts, what, the zero time for none, and panics on a Since.
func untilOf(what string, opts []JotOption) time.Time {
	var until time.Time
	for _, o := range opts {
		if o.since != nil {
			panic(fmt.Sprintf("Since of %s: Since names the read a Jot of a note is computed from, and a permit's admit reads the entry under the lock", what))
		}
		if !o.until.IsZero() {
			until = o.until
		}
	}
	return until
}

// Notetaker writes the notes on one NoteField of a store's entries, alone, with Jot. Make one with NotetakerOf, and
// attach it to its store with WithNotetaker; read-only code reads the field through a Reader.
type Notetaker[K comparable, O, D, N, F any, C Contribution[F, C]] struct {
	field NoteField[K, O, D, N, F, C]
	// moved is InvalidatedBy's: whether the subset the writes are computed from moved since a read, nil without it.
	moved func(read, cur Entry[O, D, N]) bool
	at    attachment[notesOf[K, O, D, N, F, C]]
}

// NotetakerOf returns the Notetaker of f, for WithNotetaker to attach to f's store. It panics on the zero NoteField,
// on an InvalidatedBy of another store's entries, and on a second InvalidatedBy.
func NotetakerOf[K comparable, O, D, N, F any, C Contribution[F, C]](f NoteField[K, O, D, N, F, C], opts ...notetakerOption) *Notetaker[K, O, D, N, F, C] {
	if !f.set {
		panic(fmt.Sprintf("a Notetaker of the zero NoteField of %s: name the field by its handle in the generated Fields", reflect.TypeFor[N]()))
	}
	n := &Notetaker[K, O, D, N, F, C]{field: f}
	for _, opt := range opts {
		moved, ok := opt.moved.(func(read, cur Entry[O, D, N]) bool)
		switch {
		case !ok:
			panic(fmt.Sprintf("a Notetaker of %s with an option that isn't an InvalidatedBy of its entries, Entry[%s, %s, %s]",
				f.describe(), reflect.TypeFor[O](), reflect.TypeFor[D](), reflect.TypeFor[N]()))
		case n.moved != nil:
			panic(fmt.Sprintf("a Notetaker of %s InvalidatedBy twice: name the one subset its writes are computed from", f.describe()))
		}
		n.moved = moved
	}
	return n
}

// notesOf is a Notetaker's state in the store it's attached to: what each key's last Jot contributed, under the
// store's lock.
type notesOf[K comparable, O, D, N, F any, C Contribution[F, C]] struct {
	c     *core[K, O, D, N]
	field NoteField[K, O, D, N, F, C]
	// changed returns whether the field differs in b from a, by the equal NoteFieldAt gave it.
	changed func(a, b *N) bool
	// end zeroes the field, ending the note.
	end func(*N)
	// written are what the last Jot of each key contributed, and its deadline, while its note holds.
	written map[K]*noteWrite[C]
}

// noteWrite is what a Jot contributed to a key's note, and when the note ends, the zero time for never.
type noteWrite[C any] struct {
	c      C
	until  time.Time
	expiry *deadline
}

// attach attaches the Notetaker to s, as WithNotetaker does: its notes end as their entries' objects go.
func (n *Notetaker[K, O, D, N, F, C]) attach(s *Store[K, O, D, N]) {
	c := s.s
	f := n.field
	slotsMu.Lock()
	changed := typeSlotsLocked[N]().changed[f.slot].(func(a, b *N) bool)
	slotsMu.Unlock()
	st := &notesOf[K, O, D, N, F, C]{c: c, field: f, changed: changed, written: map[K]*noteWrite[C]{},
		end: func(n *N) { var zero F; *f.at(n) = zero }}
	c.mu.Lock()
	if c.noted[f.slot] {
		c.mu.Unlock()
		panic(fmt.Sprintf("a Notetaker of %s, which another Notetaker writes in the store: a note field is written by one Notetaker", f.describe()))
	}
	c.noted[f.slot] = true
	c.gones[st] = st.goneLocked
	c.mu.Unlock()
	n.at.bind("a Notetaker", f.describe(), st)
}

// Jot contributes c to key's note under the store's lock, as NoteField says, and returns the field as written. It
// refuses, writing nothing and returning the zero F and false, when the store doesn't hold key's object, or, for a
// Notetaker InvalidatedBy a subset, when the subset moved since the read Since names. A Jot that leaves the field as it
// was moves only its deadline, and notifies nothing. opts are Since, which a Notetaker InvalidatedBy a subset requires
// and one without panics on, and Until. It panics if the Notetaker was never attached.
func (n *Notetaker[K, O, D, N, F, C]) Jot(key K, c C, opts ...JotOption) (F, bool) {
	st := n.at.field("a Notetaker", n.field.describe())
	var since *Entry[O, D, N]
	var until time.Time
	for _, o := range opts {
		if o.since != nil {
			read, ok := o.since.(Entry[O, D, N])
			if !ok {
				panic(fmt.Sprintf("a Jot of %s Since a %T, not an entry of its store", n.field.describe(), o.since))
			}
			since = &read
		}
		if !o.until.IsZero() {
			until = o.until
		}
	}
	switch {
	case n.moved != nil && since == nil:
		panic(fmt.Sprintf("a Jot of %s without Since: its Notetaker is InvalidatedBy a subset of the entry, so each Jot "+
			"names the read it computed its contribution from", n.field.describe()))
	case n.moved == nil && since != nil:
		panic(fmt.Sprintf("a Jot of %s Since a read, but its Notetaker has no InvalidatedBy: name the subset its "+
			"contributions are computed from with InvalidatedBy, or drop Since", n.field.describe()))
	}
	return st.jot(key, c, since, until, n.moved)
}

// jot is Jot, once its options are read.
func (st *notesOf[K, O, D, N, F, C]) jot(key K, c C, since *Entry[O, D, N], until time.Time, moved func(read, cur Entry[O, D, N]) bool) (F, bool) {
	// The clock is read before the lock: nothing calls it under the lock (expiry).
	now := st.c.now()
	st.c.lock()
	defer st.c.unlock()
	var none F
	cur, _ := st.c.load(key)
	if !cur.fed {
		return none, false
	}
	if w := st.written[key]; w != nil && !w.until.IsZero() && !now.Before(w.until) {
		// The note is past its deadline, which its expiry hasn't reached yet: it ends first, as a read sees it.
		st.endLocked(key)
		cur, _ = st.c.load(key)
	}
	if moved != nil && moved(*since, cur.entry) {
		return none, false
	}
	var prev C
	w := st.written[key]
	if w != nil {
		prev = w.c
		st.c.unscheduleLocked(w.expiry)
	}
	next := c.Update(*st.field.at(&cur.entry.Notes), prev)
	var zero C
	if c.Equal(zero) {
		// The zero C ends the note: nothing of it is left to expire.
		delete(st.written, key)
		until = time.Time{}
	} else {
		nw := &noteWrite[C]{c: c, until: until}
		if !until.IsZero() {
			nw.expiry = st.c.scheduleLocked(until, func() { st.expireLocked(key, nw) })
		}
		st.written[key] = nw
	}
	st.c.noteLocked(key, st.field.slot, st.changed, func(n *N) { *st.field.at(n) = next }, until, st.end)
	return next, true
}

// endLocked ends key's note: the field goes to the zero F, and nothing of it is left to expire.
func (st *notesOf[K, O, D, N, F, C]) endLocked(key K) {
	if w := st.written[key]; w != nil {
		st.c.unscheduleLocked(w.expiry)
		delete(st.written, key)
	}
	st.c.noteLocked(key, st.field.slot, st.changed, st.end, time.Time{}, st.end)
}

// expireLocked ends key's note at w's deadline, from the store's expiry heap, if w is still its last write.
func (st *notesOf[K, O, D, N, F, C]) expireLocked(key K, w *noteWrite[C]) {
	w.expiry = nil
	if st.written[key] == w {
		st.endLocked(key)
	}
}

// goneLocked ends key's note once its object went, or another UID replaced it, so an object that appears under the key
// never reads it.
func (st *notesOf[K, O, D, N, F, C]) goneLocked(key K) { st.endLocked(key) }

// entryMeta are an entry's note versions, and the deadlines of the notes and the permits on it that expire: what Jots
// and Issues changed, shared and never changed.
type entryMeta[D, N any] struct {
	// versions are the versions of the note fields, by slot among N's, from the store's one counter.
	versions fieldVersions
	// ends are the deadlines of the notes that expire, one per field at most.
	ends []noteEnd[N]
	// holds are the deadlines of the permits on the entry that expire, one per permit.
	holds []holdEnd[D]
}

// noteEnd is when a note expires, and the func that ends it in an N, which a read of the entry runs once it's past.
type noteEnd[N any] struct {
	slot  int
	until time.Time
	end   func(*N)
}

// holdEnd is when a permit on the entry expires, and the func that ends it in a D, which a read of the entry runs once
// it's past, as it runs a note's end: the permit, by its record (provisional), takes its value out of its field.
type holdEnd[D any] struct {
	id    any
	until time.Time
	end   func(*D)
}

// with returns m with what's left of it once ends and holds replace its own, nil for none, sharing versions.
func (m *entryMeta[D, N]) with(ends []noteEnd[N], holds []holdEnd[D]) *entryMeta[D, N] {
	next := &entryMeta[D, N]{ends: ends, holds: holds}
	if m != nil {
		next.versions = m.versions
	}
	if len(next.versions) == 0 && len(ends) == 0 && len(holds) == 0 {
		return nil
	}
	return next
}

// endsWith returns m's ends with the note at slot ending at until, or none for the zero time, and whether they moved.
func (m *entryMeta[D, N]) endsWith(slot int, until time.Time, end func(*N)) ([]noteEnd[N], bool) {
	var ends []noteEnd[N]
	if m != nil {
		ends = m.ends
	}
	i := slices.IndexFunc(ends, func(e noteEnd[N]) bool { return e.slot == slot })
	switch {
	case i < 0 && until.IsZero():
		return ends, false
	case i >= 0 && ends[i].until.Equal(until):
		return ends, false
	}
	next := slices.DeleteFunc(slices.Clone(ends), func(e noteEnd[N]) bool { return e.slot == slot })
	if !until.IsZero() {
		next = append(next, noteEnd[N]{slot: slot, until: until, end: end})
	}
	if len(next) == 0 {
		next = nil
	}
	return next, true
}

// holdsWith returns m's holds with the permit id ending at until, or without it for the zero time, and whether they
// moved.
func (m *entryMeta[D, N]) holdsWith(id any, until time.Time, end func(*D)) ([]holdEnd[D], bool) {
	var holds []holdEnd[D]
	if m != nil {
		holds = m.holds
	}
	i := slices.IndexFunc(holds, func(h holdEnd[D]) bool { return h.id == id })
	if i < 0 && until.IsZero() {
		return holds, false
	}
	next := slices.DeleteFunc(slices.Clone(holds), func(h holdEnd[D]) bool { return h.id == id })
	if !until.IsZero() {
		next = append(next, holdEnd[D]{id: id, until: until, end: end})
	}
	if len(next) == 0 {
		next = nil
	}
	return next, true
}

// holdLocked records, on key's entry, that the permit id on it expires at until, with end, which takes it out of a D,
// or, for the zero time, that it no longer does: the deadline a read hides the permit past (visible). It changes no
// field and no version, and notifies nothing, as a note's deadline alone moving doesn't. A key without a slot has no
// entry to record it on.
func (c *core[K, O, D, N]) holdLocked(key K, id any, until time.Time, end func(*D)) {
	cur, ok := c.load(key)
	if !ok {
		return
	}
	holds, moved := cur.entry.meta.holdsWith(id, until, end)
	if !moved {
		return
	}
	next := *cur
	var ends []noteEnd[N]
	if cur.entry.meta != nil {
		ends = cur.entry.meta.ends
	}
	next.entry.meta = cur.entry.meta.with(ends, holds)
	c.slots.Store(key, &next)
}

// noteLocked writes key's note at slot with write, ending at until, the zero time never, with end, in a copy of its
// slot: the field takes a new version if it changed, by changed, which notifies the entry. A write that moves only the
// note's deadline stores the slot and notifies nothing. A key without a slot has no note to write.
func (c *core[K, O, D, N]) noteLocked(key K, slot int, changed func(a, b *N) bool, write func(*N), until time.Time, end func(*N)) {
	cur, ok := c.load(key)
	if !ok {
		return
	}
	next := *cur
	write(&next.entry.Notes)
	moved := changed(&cur.entry.Notes, &next.entry.Notes)
	ends, endsMoved := cur.entry.meta.endsWith(slot, until, end)
	if !moved && !endsMoved {
		return
	}
	var holds []holdEnd[D]
	if cur.entry.meta != nil {
		holds = cur.entry.meta.holds
	}
	meta := &entryMeta[D, N]{ends: ends, holds: holds}
	if cur.entry.meta != nil {
		meta.versions = cur.entry.meta.versions
	}
	if moved {
		c.version++
		meta.versions = meta.versions.with(slot, c.version)
	}
	next.entry.meta = meta
	if !moved {
		c.slots.Store(key, &next)
		return
	}
	c.storeLocked(key, cur, &next)
}

// visible returns e as a read sees it: with each note and each permit past its deadline ended, as its expiry, which
// may run late, will end it. It reads the clock only for an entry with a note or a permit that expires.
func (c *core[K, O, D, N]) visible(e Entry[O, D, N]) Entry[O, D, N] {
	if e.meta == nil || len(e.meta.ends) == 0 && len(e.meta.holds) == 0 {
		return e
	}
	now := c.clock.Now()
	for _, end := range e.meta.ends {
		if !now.Before(end.until) {
			end.end(&e.Notes)
		}
	}
	for _, h := range e.meta.holds {
		if !now.Before(h.until) {
			h.end(&e.Derived)
		}
	}
	return e
}

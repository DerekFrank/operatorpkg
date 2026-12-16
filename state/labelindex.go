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
	"iter"
	"maps"
	"reflect"
	"slices"

	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
)

// LabelIndex holds a store's entries by their labels, for label selectors: the postings of each label key, and of each
// key=value, kept only for the label keys some selector references, and maintained on every write that relabels an
// entry. It's a description, which holds no entries, as an Index is: make one with LabelIndexOn, and build it into any
// number of stores with WithIndex.
type LabelIndex[K comparable, O, D, N any] struct {
	// _ gives each LabelIndex an address of its own, which its terms name.
	_ byte
}

// labelState is a LabelIndex built into one store.
type labelState[K comparable, O, D, N any] struct {
	index    *LabelIndex[K, O, D, N]
	s        *core[K, O, D, N]
	labelsOf func(K, Entry[O, D, N]) map[string]string
	// labels are each existing entry's labels, the entry's own, read-only, under the store's lock.
	labels map[K]map[string]string
	// watched counts the selector terms referencing each label key, under the store's lock: only a watched key has
	// postings.
	watched map[string]int
	byKey   map[string]map[K]struct{}
	byPair  map[labelPair]map[K]struct{}
}

// labelKey is the term value of the entries that have a label key, whatever its value. A write that adds, removes or
// changes the key's value touches it.
type labelKey string

// labelPair is the term value of the entries whose label Key is Value.
type labelPair struct{ Key, Value string }

// everyEntry is the term value of every entry, which an entry appearing or going touches.
type everyEntry struct{}

// LabelIndexOn is an index of an object store's entries by their objects' labels, GetLabels, which it reads and never
// changes, for MatchingLabels. It's unbound, as IndexOn is: WithIndex builds it into one store of K, O and D, whose O
// has GetLabels, or panics, as a second WithIndex of it into one store does. It reads the labels under the store's lock
// on every write, as an Index's values do.
func LabelIndexOn[K comparable, O, D, N any]() *LabelIndex[K, O, D, N] {
	return &LabelIndex[K, O, D, N]{}
}

// labeled is an object with labels, as every API object is.
type labeled interface{ GetLabels() map[string]string }

// bindLocked builds the index into c, a store being built, which holds no entry yet.
func (x *LabelIndex[K, O, D, N]) bindLocked(c *core[K, O, D, N]) {
	if _, ok := c.indexStates[x]; ok {
		panic(fmt.Sprintf("WithIndex of one LabelIndex of %s twice into a store", reflect.TypeFor[O]()))
	}
	if !reflect.TypeFor[O]().Implements(reflect.TypeFor[labeled]()) {
		panic(fmt.Sprintf("WithIndex of a LabelIndex of %s, which has no GetLabels", reflect.TypeFor[O]()))
	}
	st := &labelState[K, O, D, N]{index: x, s: c, labels: map[K]map[string]string{}, watched: map[string]int{},
		byKey: map[string]map[K]struct{}{}, byPair: map[labelPair]map[K]struct{}{},
		labelsOf: func(_ K, e Entry[O, D, N]) map[string]string { return any(e.Object).(labeled).GetLabels() }}
	c.indexStates[x] = st
	c.indexes = append(slices.Clip(c.indexes), st)
}

// in returns the index's state in the store a lookup reads, and panics if WithIndex didn't build it into it.
func (x *LabelIndex[K, O, D, N]) in(l lookup[K]) *labelState[K, O, D, N] {
	st, ok := l.c.stateLocked(x).(*labelState[K, O, D, N])
	if !ok {
		panic(fmt.Sprintf("a LabelIndex of %s read of a store WithIndex didn't build it into", reflect.TypeFor[O]()))
	}
	return st
}

func (x *labelState[K, O, D, N]) descriptor() any { return x.index }

// labelKeyTerm is the term of the entries with label key, of any value.
func (x *LabelIndex[K, O, D, N]) labelKeyTerm(key string) term {
	return term{Index: x, Value: labelKey(key)}
}

// labelTerm is the term of the entries whose label key is value.
func (x *LabelIndex[K, O, D, N]) labelTerm(key, value string) term {
	return term{Index: x, Value: labelPair{Key: key, Value: value}}
}

// everyTerm is the term of every entry, which an entry appearing or going touches.
func (x *LabelIndex[K, O, D, N]) everyTerm() term { return term{Index: x, Value: everyEntry{}} }

func (x *labelState[K, O, D, N]) updateLocked(key K, next *slot[O, D, N], touched *[]term) {
	prev, had := x.labels[key]
	var cur map[string]string
	if next.exists {
		cur = x.labelsOf(key, next.entry)
	}
	if had && next.exists && len(x.watched) == 0 {
		x.labels[key] = cur
		return
	}
	if touched != nil && had != next.exists {
		*touched = append(*touched, x.index.everyTerm())
	}
	for k := range x.watched {
		pv, pok := prev[k]
		nv, nok := cur[k]
		if pok == nok && pv == nv {
			continue
		}
		if pok {
			x.removeLocked(k, pv, key, nok)
		}
		if nok {
			x.addLocked(k, nv, key)
		}
		if touched != nil {
			*touched = append(*touched, x.index.labelKeyTerm(k))
			if pok {
				*touched = append(*touched, x.index.labelTerm(k, pv))
			}
			if nok {
				*touched = append(*touched, x.index.labelTerm(k, nv))
			}
		}
	}
	if next.exists {
		x.labels[key] = cur
	} else {
		delete(x.labels, key)
	}
}

func (x *labelState[K, O, D, N]) addLocked(k, v string, key K) {
	keys, ok := x.byKey[k]
	if !ok {
		keys = map[K]struct{}{}
		x.byKey[k] = keys
	}
	keys[key] = struct{}{}
	p := labelPair{Key: k, Value: v}
	pairs, ok := x.byPair[p]
	if !ok {
		pairs = map[K]struct{}{}
		x.byPair[p] = pairs
	}
	pairs[key] = struct{}{}
}

// removeLocked drops key from k=v, and from k unless it keeps the key under another value.
func (x *labelState[K, O, D, N]) removeLocked(k, v string, key K, keeps bool) {
	p := labelPair{Key: k, Value: v}
	if pairs := x.byPair[p]; pairs != nil {
		delete(pairs, key)
		if len(pairs) == 0 {
			delete(x.byPair, p)
		}
	}
	if keeps {
		return
	}
	if keys := x.byKey[k]; keys != nil {
		delete(keys, key)
		if len(keys) == 0 {
			delete(x.byKey, k)
		}
	}
}

// watchLocked counts a selector term referencing value's label key, building the key's postings from every entry when
// it's first watched, and dropping them once no selector references it.
func (x *labelState[K, O, D, N]) watchLocked(value any, delta int) {
	var k string
	switch v := value.(type) {
	case labelKey:
		k = string(v)
	case labelPair:
		k = v.Key
	default:
		return
	}
	n := x.watched[k] + delta
	switch {
	case n <= 0:
		delete(x.watched, k)
		if keys, ok := x.byKey[k]; ok {
			for key := range keys {
				x.removeLocked(k, x.labels[key][k], key, false)
			}
		}
	case n == delta:
		x.watched[k] = n
		for key, l := range x.labels {
			if v, ok := l[k]; ok {
				x.addLocked(k, v, key)
			}
		}
	default:
		x.watched[k] = n
	}
}

func (x *labelState[K, O, D, N]) postingsLocked(value any) iter.Seq[K] {
	switch v := value.(type) {
	case labelKey:
		return maps.Keys(x.byKey[string(v)])
	case labelPair:
		return maps.Keys(x.byPair[v])
	default:
		return maps.Keys(x.labels)
	}
}

func (x *labelState[K, O, D, N]) countLocked(value any) int {
	switch v := value.(type) {
	case labelKey:
		return len(x.byKey[string(v)])
	case labelPair:
		return len(x.byPair[v])
	default:
		return len(x.labels)
	}
}

func (x *labelState[K, O, D, N]) holdsLocked(value any, key K) bool {
	l, ok := x.labels[key]
	switch v := value.(type) {
	case labelKey:
		_, has := l[string(v)]
		return has
	case labelPair:
		value, has := l[v.Key]
		return has && value == v.Value
	default:
		return ok
	}
}

// labelFilter is a label selector's post-filter, for what labels can't say, such as whether a DaemonSet tolerates a
// Node's taints: Matches reads one entry; Reads are the indexes of the store, each an *Index built into it, whose
// values Matches reads, so that a write that moves an entry's value in any of them re-checks the entry; and Equal
// compares it with another, so that a selector of an equal filter resolves nothing anew. Reads of anything but an
// *Index panics.
type labelFilter[K comparable, O, D, N any, F any] interface {
	Equaler[F]
	Matches(K, Entry[O, D, N]) bool
	Reads() []any
}

// labelSelector is the selector of the entries whose labels match any of selectors, and that filter keeps. Its
// alternatives are first, then rest, n in all, so that the selector of one, the common one, is one allocation, its
// own, and a pointer to it is a GenericSelector without another.
type labelSelector[K comparable, O, D, N any, F labelFilter[K, O, D, N, F]] struct {
	idx    *LabelIndex[K, O, D, N]
	filter F
	n      int
	first  labelAlt
	rest   []labelAlt
}

// alt returns the selector's i-th alternative, of n.
func (s *labelSelector[K, O, D, N, F]) alt(i int) *labelAlt {
	if i == 0 {
		return &s.first
	}
	return &s.rest[i-1]
}

// labelAlt is one ORed alternative of a label selector: its requirements, ANDed, and their selector's String, which
// Equal compares with the selector's Empty, as labels.Nothing() and labels.Everything() share the String "".
type labelAlt struct {
	requirements labels.Requirements
	selector     labels.Selector
	text         string
}

// MatchingLabels is the selector of the entries of idx's store whose labels match any of selectors, ORed, and that
// filter keeps. It resolves through idx's postings: the narrowest In or Exists requirement of each alternative, or
// every entry for one with none, post-filtered by the alternative's own Matches, which applies NotIn and DoesNotExist,
// and by filter. It registers each In value's key=value term, each other requirement's key term, the term of every
// entry for an alternative that an entry without its keys may match, and every value of each index filter Reads. A write
// re-checks the entry it wrote alone. No selectors selects nothing; labels.Everything() selects every entry. Resolving
// it through a store WithIndex didn't build idx into panics.
//
// filter is a post-filter for what labels can't say, such as whether a DaemonSet tolerates a Node's taints: its
// Matches(key, entry) reads one entry; its Reads() are the *Index values of the store that Matches reads, so that a
// write that moves an entry's value in any of them re-checks the entry, any other panicking; and its Equal compares it
// with another, so that a selector of an equal filter resolves nothing anew.
func MatchingLabels[K comparable, O, D, N any, F labelFilter[K, O, D, N, F]](idx *LabelIndex[K, O, D, N], filter F, selectors ...labels.Selector) GenericSelector[K] {
	s := &labelSelector[K, O, D, N, F]{idx: idx, filter: filter, n: len(selectors)}
	if len(selectors) > 1 {
		s.rest = make([]labelAlt, len(selectors)-1)
	}
	for i, sel := range selectors {
		reqs, _ := sel.Requirements()
		*s.alt(i) = labelAlt{requirements: reqs, selector: sel, text: sel.String()}
	}
	return s
}

// narrowing returns the terms whose postings hold every entry r can match, and false for a requirement any entry
// lacking its key may match.
func (s *labelSelector[K, O, D, N, F]) narrowing(r labels.Requirement) ([]term, bool) {
	switch r.Operator() {
	case selection.In, selection.Equals, selection.DoubleEquals:
		terms := make([]term, 0, r.Values().Len())
		for _, v := range r.Values().UnsortedList() {
			terms = append(terms, s.idx.labelTerm(r.Key(), v))
		}
		return terms, true
	case selection.Exists, selection.GreaterThan, selection.LessThan:
		return []term{s.idx.labelKeyTerm(r.Key())}, true
	}
	return nil, false
}

func (s *labelSelector[K, O, D, N, F]) resolve(l lookup[K]) iter.Seq[K] {
	return func(yield func(K) bool) {
		st := s.idx.in(l)
		for i := range s.n {
			alt := s.alt(i)
			candidates := []term{s.idx.everyTerm()}
			count := l.count(candidates[0])
			for _, r := range alt.requirements {
				terms, ok := s.narrowing(r)
				if !ok {
					continue
				}
				n := 0
				for _, t := range terms {
					n += l.count(t)
				}
				if n < count {
					candidates, count = terms, n
				}
			}
			for _, t := range candidates {
				for k := range l.keys(t) {
					if s.matches(st, k, alt) && !yield(k) {
						return
					}
				}
			}
		}
	}
}

// matches returns whether key's entry exists, alt matches its labels and the filter keeps it.
func (s *labelSelector[K, O, D, N, F]) matches(st *labelState[K, O, D, N], key K, alt *labelAlt) bool {
	l, ok := st.labels[key]
	if !ok || !alt.selector.Matches(labels.Set(l)) {
		return false
	}
	sl, _ := st.s.load(key)
	return s.filter.Matches(key, sl.entry)
}

func (s *labelSelector[K, O, D, N, F]) matchesKey(l lookup[K], key K) bool {
	st := s.idx.in(l)
	for i := range s.n {
		if s.matches(st, key, s.alt(i)) {
			return true
		}
	}
	return false
}

func (s *labelSelector[K, O, D, N, F]) terms() []term {
	var terms []term
	add := func(t term) {
		if !slices.Contains(terms, t) {
			terms = append(terms, t)
		}
	}
	for i := range s.n {
		present := false
		for _, r := range s.alt(i).requirements {
			switch r.Operator() {
			case selection.In, selection.Equals, selection.DoubleEquals:
				present = true
				for _, v := range r.Values().UnsortedList() {
					add(s.idx.labelTerm(r.Key(), v))
				}
			case selection.Exists, selection.GreaterThan, selection.LessThan:
				present = true
				add(s.idx.labelKeyTerm(r.Key()))
			default:
				add(s.idx.labelKeyTerm(r.Key()))
			}
		}
		if !present {
			add(s.idx.everyTerm())
		}
	}
	for _, idx := range s.filter.Reads() {
		add(readTerm(idx))
	}
	return terms
}

// readTerm returns the term of every value of idx, an index a labelFilter Reads.
func readTerm(idx any) term {
	x, ok := idx.(anyTermer)
	if !ok {
		panic(fmt.Sprintf("a labelFilter Reads %T, which isn't an *Index", idx))
	}
	return x.anyTerm()
}

func (s *labelSelector[K, O, D, N, F]) equal(o GenericSelector[K]) bool {
	other, ok := o.(*labelSelector[K, O, D, N, F])
	if !ok || other.idx != s.idx || other.n != s.n {
		return false
	}
	for i := range s.n {
		a, b := other.alt(i), s.alt(i)
		if a.text != b.text || a.selector.Empty() != b.selector.Empty() {
			return false
		}
	}
	return other.filter.Equal(s.filter)
}

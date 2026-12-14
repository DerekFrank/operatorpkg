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

package controllers

import (
	"time"

	"github.com/awslabs/operatorpkg/state"
)

// Backoff is a note's field, which a driftFailure folds into.
type Backoff struct {
	Level int
	Until time.Time
}

// driftFailure is a note's merge contribution, which owes no law test: no Deriver folds it.
type driftFailure struct {
	At  time.Time
	Max int
}

func (x driftFailure) Update(f Backoff, _ driftFailure) Backoff {
	if x == (driftFailure{}) {
		return Backoff{}
	}
	return Backoff{Level: min(f.Level+1, x.Max), Until: x.At.Add(time.Minute)}
}
func (x driftFailure) Equal(o driftFailure) bool { return x == o }

// impureFailure reads the clock and a store in its Update, under the store's lock.
type impureFailure struct{ Max int }

func (x impureFailure) Update(f Backoff, _ impureFailure) Backoff {
	notedReader.Get("a")                            // want `the Update of impureFailure, a note's contribution, reads a store through notedReader.Get`
	return Backoff{Level: x.Max, Until: time.Now()} // want `the Update of impureFailure, a note's contribution, reads the clock through time.Now`
}
func (x impureFailure) Equal(o impureFailure) bool { return x == o }

// firstWins is a note that's a contribution of itself, which keeps the first time jotted: a note's contribution, which
// needs no statetest.ExpectContribution test.
type firstWins struct{ At time.Time }

func (x firstWins) Update(f firstWins, _ firstWins) firstWins {
	if f.At.IsZero() {
		return x
	}
	return f
}
func (x firstWins) Equal(o firstWins) bool { return x.At.Equal(o.At) }

// notedFields are a store's notes.
type notedFields struct{ Drift, Other, Impure Backoff }

type notedEntry = state.Entry[string, Counts, notedFields]

// deletion is what invalidates a note.
type deletion struct {
	UID      string
	Deleting bool
}

func (d deletion) Equal(o deletion) bool { return d == o }

var (
	notedReader state.Reader[string, string, Counts, notedFields]
	driftField  state.NoteField[string, string, Counts, notedFields, Backoff, driftFailure]
	otherField  state.NoteField[string, string, Counts, notedFields, Backoff, driftFailure]
	impureField state.NoteField[string, string, Counts, notedFields, Backoff, impureFailure]
	firstField  state.NoteField[string, string, Counts, notedFields, firstWins, firstWins]
)

// noted holds a Notetaker built InvalidatedBy and one built without.
type noted struct {
	drift *state.Notetaker[string, string, Counts, notedFields, Backoff, driftFailure] // want drift:"invalidatedBy"
	other *state.Notetaker[string, string, Counts, notedFields, Backoff, driftFailure] // want other:"uninvalidated"
}

func newNoted() *noted {
	return &noted{
		drift: state.NotetakerOf(driftField, state.InvalidatedBy(func(e notedEntry) deletion { return deletion{UID: e.Object} })),
		other: state.NotetakerOf(otherField),
	}
}

var again = state.NotetakerOf(driftField) // want again:"uninvalidated" `a second NotetakerOf driftField, which NotetakerOf driftField at .* makes already`

var clocked = state.InvalidatedBy(func(e notedEntry) deletion {
	return deletion{UID: e.Object, Deleting: time.Now().IsZero()} // want `the sub of state.InvalidatedBy reads the clock through time.Now`
})

// jot Jots each Notetaker with Since and without.
func (n *noted) jot(e notedEntry) {
	n.drift.Jot("a", driftFailure{Max: 3}, state.Since(e))
	n.drift.Jot("a", driftFailure{Max: 3}) // want `a Jot of n.drift, which InvalidatedBy builds, without Since`
	n.other.Jot("a", driftFailure{Max: 3}, state.Until(time.Time{}))
	n.other.Jot("a", driftFailure{Max: 3}, state.Since(e)) // want `a Jot of n.other Since an entry, which no InvalidatedBy builds`
	again.Jot("a", driftFailure{})
}

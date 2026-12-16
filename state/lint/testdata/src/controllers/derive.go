package controllers

import (
	"github.com/awslabs/operatorpkg/state"
)

// usageField is the handle of Counts' Usage.
var usageField state.DerivedField[Counts, struct{}, Usage]

// otherByName is an index of the other store.
var otherByName = state.IndexOn(func(string, state.Entry[int, struct{}, struct{}]) []string { return nil })

// deriveImpure derives from the source entry alone, and reports each key or value that reads a store.
func deriveImpure(fleets *Fleets, other *state.Store[string, int, struct{}, struct{}]) {
	source := fleets.Reader
	key := func(string, FleetEntry) string { return "" }
	state.DeriverOf[string, struct{}](source, key, func(_ string, e FleetEntry) int { return len(e.Object.Labels) }, usageField)
	state.DeriverOf[string, struct{}](source, key, func(k string, _ FleetEntry) int {
		e, _ := other.Get(k) // want `a key or value of state.DeriverOf reads a store through other.Get`
		return e.Object
	}, usageField)
	state.DeriverOf[string, struct{}](source, func(string, FleetEntry) string {
		for k := range other.List() { // want `a key or value of state.DeriverOf reads a store through other.List`
			return k
		}
		return ""
	}, nil, usageField)
	subset := func(string, state.Entry[struct{}, Counts, struct{}]) int { return 0 }
	state.SelfDeriverOf(subset, func(k string, _ int) string { return k }, func(string, int) int { return 1 }, usageField)
	state.SelfDeriverOf(subset, nil, func(k string, _ int) int {
		for range otherByName.List(other.Reader, k) { // want `a key or value of state.SelfDeriverOf reads a store through otherByName.List`
		}
		return 1
	}, usageField)
}

// writeDerived writes an entry's Derived, which only Derivers write, its Notes, which only Notetakers write, and a
// value of the Derived's type, which is the caller's.
func writeDerived(e FleetEntry, p *FleetEntry, n NotedEntry) {
	e.Derived = Fields{}                 // want `e.Derived writes an entry's Derived`
	e.Derived.Names = nil                // want `e.Derived.Names writes an entry's Derived`
	p.Derived.Usage.Resources["cpu"] = 1 // want `p.Derived.Usage.Resources\["cpu"\] writes an entry's Derived`
	d := &e.Derived
	d.Pods = nil // want `d.Pods writes an entry's Derived`
	copied := e.Derived
	copied.Names["a"] = 1 // want `copied.Names\["a"\] writes an entry's Derived`
	copied.Names = nil
	names := e.Derived.Names
	names["a"] = 1        // want `names\["a"\] writes an entry's Derived`
	delete(names, "a")    // want `delete\(names, "a"\) writes an entry's Derived`
	clear(e.Derived.Pods) // want `clear\(e.Derived.Pods\) writes an entry's Derived`
	local := Fields{}
	local.Names = nil
	local.Names["a"] = 1
	delete(local.Names, "a")
	e.Object = nil
	n.Notes = Fields{} // want `n.Notes writes an entry's Notes`
	notes := &n.Notes
	notes.Names = nil // want `notes.Names writes an entry's Notes`
}

// readField reads a field of the entry in hand, which reads no store.
var readField = func(_ string, e state.Entry[struct{}, Counts, struct{}]) int { return e.Derived.Active }

// impureValue is a package-level func a Deriver's value is, which reads a store.
var impureValue = func(k string, _ FleetEntry) int {
	e, _ := otherStore.Get(k) // want `a key or value of state.DeriverOf reads a store through otherStore.Get`
	return e.Object
}

// otherStore is a store impureValue reads.
var otherStore *state.Store[string, int, struct{}, struct{}]

// derivePackageFuncs derives with package-level funcs.
func derivePackageFuncs(fleets *Fleets) {
	state.DeriverOf[string, struct{}](fleets.Reader, func(string, FleetEntry) string { return "" }, impureValue, usageField)
	state.SelfDeriverOf(func(string, state.Entry[struct{}, Counts, struct{}]) int { return 0 }, nil, readField, usageField)
	state.SelfDeriverOf(func(string, state.Entry[struct{}, Counts, struct{}]) int { return 0 }, nil,
		func(_ string, e state.Entry[struct{}, Counts, struct{}]) int { return e.Derived.Active }, usageField)
}

package controllers

import (
	"github.com/awslabs/operatorpkg/state"
)

// usageField is the handle of Counts' Usage.
var usageField state.Field[Counts, Usage]

// otherByName is an index of the other store.
var otherByName = state.IndexOn(func(string, state.Entry[int, struct{}]) []string { return nil })

// deriveImpure derives from the source entry alone, and reports each key or value that reads a store.
func deriveImpure(fleets *Fleets, other *state.Store[string, int, struct{}]) {
	source := state.EntrySubset(fleets.Reader)
	key := func(string, FleetEntry) string { return "" }
	state.DerivedFieldOf[string, struct{}](source, key, func(_ string, e FleetEntry) int { return len(e.Object.Labels) }, usageField)
	state.DerivedFieldOf[string, struct{}](source, key, func(k string, _ FleetEntry) int {
		e, _ := other.Get(k) // want `a key or value of state.DerivedFieldOf reads a store through other.Get`
		return e.Object
	}, usageField)
	state.DerivedFieldOf[string, struct{}](source, func(string, FleetEntry) string {
		for k := range other.List() { // want `a key or value of state.DerivedFieldOf reads a store through other.List`
			return k
		}
		return ""
	}, nil, usageField)
	subset := func(string, state.Entry[struct{}, Counts]) int { return 0 }
	state.DeriveFromSelf(subset, func(k string, _ int) string { return k }, func(string, int) int { return 1 }, usageField)
	state.DeriveFromSelf(subset, nil, func(k string, _ int) int {
		for range otherByName.List(other.Reader, k) { // want `a key or value of state.DeriveFromSelf reads a store through otherByName.List`
		}
		return 1
	}, usageField)
}

// writeDerived writes an entry's Derived, which only DerivedFields write, and a value of the Derived's type, which is
// the caller's.
func writeDerived(e FleetEntry, p *FleetEntry) {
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
}

// readField reads a field of the entry in hand with state.Get, which reads no store.
var readField = func(_ string, e state.Entry[struct{}, Counts]) int { return state.Get(activeField, e) }

// activeField is the handle of Counts' Active.
var activeField state.Field[Counts, int]

// impureValue is a package-level func a DerivedField's value is, which reads a store.
var impureValue = func(k string, _ FleetEntry) int {
	e, _ := otherStore.Get(k) // want `a key or value of state.DerivedFieldOf reads a store through otherStore.Get`
	return e.Object
}

// otherStore is a store impureValue reads.
var otherStore *state.Store[string, int, struct{}]

// derivePackageFuncs derives with package-level funcs.
func derivePackageFuncs(fleets *Fleets) {
	state.DerivedFieldOf[string, struct{}](state.EntrySubset(fleets.Reader), func(string, FleetEntry) string { return "" }, impureValue, usageField)
	state.DeriveFromSelf(func(string, state.Entry[struct{}, Counts]) int { return 0 }, nil, readField, usageField)
	state.DeriveFromSelf(func(string, state.Entry[struct{}, Counts]) int { return 0 }, nil,
		func(_ string, e state.Entry[struct{}, Counts]) int { return state.Get(activeField, e) }, usageField)
}

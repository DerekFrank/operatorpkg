package controllers

import (
	"github.com/awslabs/operatorpkg/state"
)

// usageField returns the address of one field.
func usageField(c *Counts) *Usage { return &c.Usage }

// wholeField returns its parameter, the whole Derived.
func wholeField(c *Counts) *Counts { return c }

// deriveFields derives one field per DerivedField, and reports each field func that returns its parameter.
func deriveFields(fleets *Fleets) {
	source := state.EntrySubset(fleets.Reader)
	key := func(string, FleetEntry) string { return "" }
	state.DerivedFieldOf[string, struct{}](source, key, nil, func(c *Counts) *int { return &c.Active })
	state.DerivedFieldOf[string, struct{}](source, key, nil, func(c *Counts) *map[string]int { return &c.Usage.Resources })
	state.DerivedFieldOf[string, struct{}](source, key, nil, usageField)
	state.DerivedFieldOf[string, struct{}](source, key, nil, func(c *Counts) *Counts { return c }) // want `the field func of state.DerivedFieldOf returns its parameter, the whole Derived`
	state.DerivedFieldOf[string, struct{}](source, key, nil, wholeField)                           // want `the field func of state.DerivedFieldOf returns its parameter, the whole Derived`
	whole := func(c *Counts) *Counts { return c }
	state.DerivedFieldOf[string, struct{}](source, key, nil, whole) // want `the field func of state.DerivedFieldOf returns its parameter, the whole Derived`
	subset := func(string, state.Entry[struct{}, Counts]) int { return 0 }
	state.DeriveFromSelf(subset, nil, nil, usageField)
	state.DeriveFromSelf(subset, nil, nil, wholeField) // want `the field func of state.DeriveFromSelf returns its parameter, the whole Derived`
}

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
	local := Fields{}
	local.Names = nil
	e.Object = nil
}

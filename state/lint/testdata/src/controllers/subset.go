package controllers

import "github.com/awslabs/operatorpkg/state"

// zero is a Subset's value whose Equal state-gen writes.
//
// +state:equal
type zero struct{} // want zero:"equal"

// handWritten is marked, but its Equal is hand-written, which can miss a field, and with it a wake.
//
// +state:equal
type handWritten struct{ N int } // want handWritten:"equal"

func (h handWritten) Equal(o handWritten) bool { return h == o } // want `handWritten.Equal is hand-written, and handWritten is a SubsetOf's value`

// unmarked has an Equal, but isn't marked.
type unmarked struct{ N int }

func (u unmarked) Equal(o unmarked) bool { return u == o }

// subsets narrows the fleets four ways, the last to a value of the state package's, which is exempt.
func subsets(fleets *Fleets) {
	_ = state.SubsetOf(fleets.Reader, func(string, FleetEntry) zero { return zero{} })
	_ = state.SubsetOf(fleets.Reader, func(string, FleetEntry) handWritten { return handWritten{} })
	_ = state.SubsetOf(fleets.Reader, func(string, FleetEntry) unmarked { return unmarked{} }) // want `state.SubsetOf's value unmarked isn't a \+state:equal type`
	_ = state.SubsetOf(fleets.Reader, func(string, FleetEntry) state.Count { return 0 })
}

// Package equal has the errors of +state:equal, and of markers misplaced or malformed.
package equal

// noEqual is neither comparable nor has an Equal.
type noEqual struct{ m map[string]int }

// Bad has a field of each type without an equality rule.
//
// +state:equal
type Bad struct {
	Fn     func()
	Struct noEqual
	Map    map[string]func()
	Slice  []noEqual
	Array  [2]noEqual
	Ok     int
}

// +state:equal=x
type Args struct{}

// +state:equal
type NotStruct int

// +state:equal
type Generic[T any] struct{ V T }

// +state:equal
type Alias = Target

// Target is what Alias names.
type Target struct{}

// +state:equals
type Unknown struct{}

// +state:equal
// +state:equal
type Dup struct{}

// +state:equal
type HasEqual struct{}

// Equal is hand-written.
func (HasEqual) Equal(HasEqual) bool { return true }

// +state:equal
func notAType() {}

// WithField has markers on its fields that only types take.
type WithField struct {
	// +state:equal
	X int
	Y int // +state:permits=x
}

// +state:notes
type NotesOnType struct{}

var _ = notAType

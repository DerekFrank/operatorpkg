// Package contribution has the errors of +state:contribution.
package contribution

// +state:contribution=avg
type Unknown struct{ N int }

// +state:contribution
type NoKind struct{ N int }

// +state:contribution=sum,by=x
type BadOpt struct{ N int }

// +state:contribution=sum,into=Nope
type Unresolved struct{ N int }

// +state:contribution=sum
type HasUpdate struct{ N int }

// Update is hand-written.
func (h HasUpdate) Update(f HasUpdate, _ HasUpdate) HasUpdate { return f }

// +state:contribution=sum
type SumString struct{ Name string }

// +state:contribution=sum
type SumEmpty struct{}

// +state:contribution=count
type CountTwo struct{ A, B int }

// +state:contribution=count
type CountFloat struct{ F float64 }

// Target is a struct a sum adds into.
type Target struct{ N int }

// +state:contribution=sum,into=Target
type SumMissing struct{ Other int }

// +state:contribution=sum,into=Target
type SumTypeMismatch struct{ N int64 }

// +state:contribution=sum,into=string
type SumMany struct{ A, B int }

// +state:contribution=sum
type SumBlank struct {
	N int
	_ int
}

// +state:contribution=value,into=string
type ValueMismatch struct{ N int }

// +state:contribution=keyed,into=map[string]int
type KeyedMissing struct {
	Key   string
	Value int
}

// +state:contribution=keyed,into=map[string]int
type KeyedExtra struct {
	Key   string
	Value int
	Set   bool
	Other int
}

// +state:contribution=keyed,into=map[string]int
type KeyedSetNotBool struct {
	Key   string
	Value int
	Set   int
}

// +state:contribution=keyed,into=map[int]int
type KeyedMap struct {
	Key   string
	Value int
	Set   bool
}

// +state:contribution=keyed,into=Target
type KeyedNotMap struct {
	Key   string
	Value int
	Set   bool
}

// +state:contribution=keyed,into=map[string]func()
type KeyedValueNoEqual struct {
	Key   string
	Value func()
	Set   bool
}

// +state:contribution=keyed
type KeyedNoInto struct {
	Key   string
	Value int
	Set   bool
}

// Sample is what a latest samples into.
type Sample struct {
	Name string
	At   int64
	Tags []string
	N    int
}

// +state:contribution=latest,into=Sample,by=at
type LatestNoTiebreak struct {
	name string
	at   int64
}

// +state:contribution=latest,into=Sample,by=nope,tiebreak=name
type LatestNoBy struct {
	name string
	at   int64
}

// +state:contribution=latest,into=Sample,by=tags,tiebreak=name
type LatestUnordered struct {
	name string
	tags []string
}

// +state:contribution=latest,into=Sample,by=at,tiebreak=tags
type LatestTiebreak struct {
	at   int64
	tags []string
}

// +state:contribution=latest,into=Sample,by=at,tiebreak=name
type LatestMissing struct {
	name  string
	at    int64
	extra string
}

// +state:contribution=latest,into=Sample,by=at,tiebreak=name
type LatestTypeMismatch struct {
	name string
	at   int32
}

// +state:contribution=latest,into=Sample,by=at,tiebreak=name,count=Name
type LatestCount struct {
	name string
	at   int64
}

// Ambiguous has two fields a field named name matches, ignoring case.
type Ambiguous struct {
	Name string
	NAME string
	At   int64
}

// +state:contribution=latest,into=Ambiguous,by=at,tiebreak=name
type LatestAmbiguous struct {
	name string
	at   int64
}

// +state:contribution=sum,into=Ambiguous
type SumAmbiguous struct {
	at   int64
	name int
}

// +state:contribution=latest,into=int,by=at,tiebreak=name
type LatestNotStruct struct {
	name string
	at   int64
}

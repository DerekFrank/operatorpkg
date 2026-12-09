// Package contribution covers each kind of +state:contribution, shaped as Karpenter's hand-written contributions.
package contribution

import (
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"

	"github.com/awslabs/operatorpkg/state/gen/testdata/stub/state"
)

// NodeCounts are a NodePool's node counts, shaped as Karpenter's.
type NodeCounts struct {
	Nodes     int
	Unhealthy int
}

// nodeCount is a Node's contribution to its counts, shaped as Karpenter's: a sum into a struct of fields of its
// fields' names, converting each state.Count to the int it adds to.
//
// +state:contribution=sum,into=NodeCounts
type nodeCount struct {
	nodes     state.Count
	unhealthy state.Count
}

// Cost is a price per hour in millionths.
type Cost int64

// costSum is a NodeClaim's cost, shaped as Karpenter's: a count of one field, into a scalar.
//
// +state:contribution=count,into=Cost
type costSum struct {
	cost Cost
}

// Usage is a sum into itself, of a number of each kind, a Quantity and a ResourceList.
//
// +state:contribution=sum
type Usage struct {
	Pods     int
	Cost     float64
	Storage  resource.Quantity
	Requests corev1.ResourceList
}

// Pods is a count into itself.
//
// +state:contribution=count
type Pods struct {
	N int32
}

// linked sets a NodeClaim's Node, shaped as Karpenter's state.Value of a join: a value into its field's type.
//
// +state:contribution=value,into=*corev1.Node
type linked struct {
	node *corev1.Node
}

// Quota is a value into itself.
//
// +state:contribution=value
type Quota struct {
	UID        types.UID
	Generation int64
	Limits     corev1.ResourceList
}

// LaunchOption is an instance type's launch option.
//
// +state:equal
type LaunchOption struct {
	Capacity corev1.ResourceList
}

// instanceType is an instance type's launch option, keyed by its name, into a persistent map, shaped as Karpenter's
// state.Keyed.
//
// +state:contribution=keyed,into=state.Map[string, LaunchOption]
type instanceType struct {
	key   string
	value LaunchOption
	set   bool
}

// offering is keyed into a Go map.
//
// +state:contribution=keyed,into=map[string]int64
type offering struct {
	Key   string
	Value int64
	Set   bool
}

// Latest is a DaemonSet's newest pod, shaped as Karpenter's daemonset.Latest.
type Latest struct {
	Pod       types.NamespacedName
	CreatedAt time.Time
	Requests  corev1.ResourceList
	N         int
}

// latestContribution is one pod's contribution to its DaemonSet's Latest, shaped as Karpenter's.
//
// +state:contribution=latest,into=Latest,by=createdAt,tiebreak=pod,count=N
type latestContribution struct {
	pod       types.NamespacedName
	createdAt time.Time
	requests  corev1.ResourceList
}

// Newest is a sample without a count, ordered by an integer and broken by a string.
type Newest struct {
	Name     string
	Revision int64
}

// Revision is a sample whose fields are initialisms, ID, which a field id samples into.
type Revision struct {
	ID       string
	Revision int64
}

// revisionByID samples into Revision's ID, matching its field id case-insensitively.
//
// +state:contribution=latest,into=Revision,by=revision,tiebreak=id
type revisionByID struct {
	id       string
	revision int64
}

// IDCounts is a sum's target whose field is an initialism.
type IDCounts struct {
	IDs int
}

// idCount adds its field ids to IDCounts' IDs.
//
// +state:contribution=sum,into=IDCounts
type idCount struct {
	ids int
}

// newestRevision samples the highest revision, without a count.
//
// +state:contribution=latest,into=Newest,by=revision,tiebreak=name
type newestRevision struct {
	name     string
	revision int64
}

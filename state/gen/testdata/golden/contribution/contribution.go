// Package contribution covers each kind of +state:contribution, shaped as Karpenter's contributions.
package contribution

import (
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
)

// NodeCounts are a NodePool's node counts, shaped as Karpenter's.
type NodeCounts struct {
	Nodes     int
	Unhealthy int
	Cost      int64
}

// Cost is a price per hour in millionths.
type Cost int64

// nodeCount is a Node's contribution to its counts, shaped as Karpenter's: a sum into a struct of fields of its
// fields' names, converting a Cost to the int64 it adds to.
//
// +state:contribution=sum,into=NodeCounts
type nodeCount struct {
	nodes     int
	unhealthy int
	cost      Cost
}

// Usage is a sum into itself, of a number of each kind.
//
// +state:contribution=sum
type Usage struct {
	Pods int
	Cost float64
	CPU  int32
}

// Disruption is a sum into itself with its own Covers, shaped as Karpenter's NodePool disruption counts.
//
// +state:contribution=sum
type Disruption struct {
	Nodes      int
	Disrupting int
}

// Covers returns whether the node counts as disrupting, or counts toward no budget at all.
func (d Disruption) Covers(Disruption) bool { return d.Disrupting != 0 || d.Nodes == 0 }

// Quota is a value into itself.
//
// +state:contribution=value
type Quota struct {
	UID        types.UID
	Generation int64
	Limits     corev1.ResourceList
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

// LatestRevision is a sample without a count, ordered by an integer and broken by a string.
type LatestRevision struct {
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

// revisionSample samples the highest revision, without a count.
//
// +state:contribution=latest,into=LatestRevision,by=revision,tiebreak=name
type revisionSample struct {
	name     string
	revision int64
}

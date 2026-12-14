package stores

import (
	"context"

	"github.com/awslabs/operatorpkg/state"
	"sigs.k8s.io/controller-runtime/pkg/manager"
)

// New builds the stores once, where the operator is wired.
//
//statelint:wiring
func New() *state.Store[string, int, struct{}, struct{}] {
	return state.NewStore[string, int, struct{}, struct{}](state.WithIndex(byPolicy(nil)))
}

// IndexByPolicy builds an index by a controller's policy, which it calls from its Register.
//
//statelint:builder
func IndexByPolicy(policy func(int) string) *state.Index[string, int, struct{}, struct{}, string] { // want IndexByPolicy:"builds"
	return byPolicy(policy)
}

// byPolicy builds the index, unexported, so it's its package's to call.
func byPolicy(func(int) string) *state.Index[string, int, struct{}, struct{}, string] {
	return state.IndexOn(func(string, state.Entry[int, struct{}, struct{}]) []string { return nil })
}

// Unmarked builds a store, exported, but isn't marked.
func Unmarked() *state.Store[string, int, struct{}, struct{}] { // want `Unmarked builds a store, a Deriver or an index: mark it //statelint:builder, or //statelint:wiring`
	return state.NewStore[string, int, struct{}, struct{}]()
}

// Indexes calls the package's own builder, exported, but isn't marked.
func Indexes() { // want `Indexes builds a store, a Deriver or an index: mark it //statelint:builder, or //statelint:wiring`
	_ = IndexByPolicy(nil)
}

// indexes calls the package's own builder, unexported, so it's its package's to call.
func indexes() { _ = IndexByPolicy(nil) }

// Reindexer builds its index in its Register, which is no builder to mark.
type Reindexer struct{}

func (Reindexer) Register(context.Context, manager.Manager) error {
	_ = state.NewStore[string, int, struct{}, struct{}]()
	return nil
}

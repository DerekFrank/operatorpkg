package gated

import (
	"context"

	"github.com/awslabs/operatorpkg/state"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"stores"
)

// Indexer builds its index by its policy, in its Register.
type Indexer struct{}

func (Indexer) Register(context.Context, manager.Manager) error {
	_ = stores.IndexByPolicy(func(int) string { return "" })
	return nil
}

// wireStores adds a store to the manager itself, and builds an index outside a Register.
func wireStores(m manager.Manager) {
	s := stores.New()
	_ = m.Add(s)                                             // want `s is a store: a Gate's RegisterHydrators adds it to the manager`
	_ = stores.IndexByPolicy(func(int) string { return "" }) // want `stores.IndexByPolicy is a builder of a store, a DerivedField or an index: call it from a controller's Register`
}

// NewIndexer builds its index outside its Register, and a store besides: it's told to call the builder from its
// Register, not to mark itself a builder.
func NewIndexer() Indexer {
	_ = stores.IndexByPolicy(func(int) string { return "" }) // want `stores.IndexByPolicy is a builder of a store, a DerivedField or an index: call it from a controller's Register`
	_ = state.NewStore[string, int, struct{}]()
	return Indexer{}
}

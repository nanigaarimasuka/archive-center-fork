package httpapi

import (
	"context"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// referenceEntityAliasReader returns a reader for the aliases of a work's
// entities. It reads them all at once when the store can, else one by one.
func referenceEntityAliasReader(ctx context.Context, ref store.ReferenceLibraryStore, workID, continuityID string) (func(entityID string) ([]store.ReferenceEntityAlias, error), error) {
	reader, ok := ref.(store.ReferenceWorkAliasReader)
	if !ok {
		return func(entityID string) ([]store.ReferenceEntityAlias, error) {
			return ref.ListReferenceEntityAliases(ctx, entityID)
		}, nil
	}
	aliases, err := reader.ListReferenceWorkEntityAliases(ctx, workID, continuityID)
	if err != nil {
		return nil, err
	}
	return func(entityID string) ([]store.ReferenceEntityAlias, error) {
		return aliases[entityID], nil
	}, nil
}

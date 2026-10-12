package httpapi

import (
	"context"
	"errors"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// prepareTurnSurfaceIdentities resolves each entity surface once, a few at a
// time: relationships repeat the same few names on both sides.
func prepareTurnSurfaceIdentities(ctx context.Context, resolver store.UniqueActiveEntitySurfaceIdentityResolver, sid string, surfaces []string) func(string) (store.ResolvedEntityIdentity, error) {
	type resolution struct {
		identity store.ResolvedEntityIdentity
		err      error
	}
	index := map[string]int{}
	distinct := []string{}
	for _, surface := range surfaces {
		if _, ok := index[surface]; !ok {
			index[surface] = len(distinct)
			distinct = append(distinct, surface)
		}
	}
	resolved := make([]resolution, len(distinct))
	prepareTurnParallelFor(len(distinct), func(i int) {
		resolved[i].identity, resolved[i].err = resolver.ResolveUniqueActiveEntityIdentityBySurface(ctx, sid, distinct[i])
	})
	return func(surface string) (store.ResolvedEntityIdentity, error) {
		if i, ok := index[surface]; ok && (resolved[i].err == nil || errors.Is(resolved[i].err, store.ErrNotFound)) {
			return resolved[i].identity, resolved[i].err
		}
		return resolver.ResolveUniqueActiveEntityIdentityBySurface(ctx, sid, surface)
	}
}

package httpapi

import (
	"context"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// characterIdentityRoots is characterIdentityRoot for many identities. Only
// an identity with a reviewed link has another root, and a session has few
// of those: the rest need no query of their own.
func (s *Server) characterIdentityRoots(ctx context.Context, sid string, ids []string) map[string]string {
	reader, ok := s.Store.(store.EntityIdentityCatalogReader)
	if !ok {
		return s.lookupCharacterIdentityRoots(ctx, sid, ids)
	}
	links, err := reader.ListReviewedEntityIdentityLinks(ctx, sid)
	if err != nil {
		return s.lookupCharacterIdentityRoots(ctx, sid, ids)
	}
	linked := map[string]bool{}
	for _, link := range links {
		linked[strings.ToLower(strings.TrimSpace(link.SourceEntityID))] = true
	}
	roots := make(map[string]string, len(ids))
	unknown := []string{}
	for _, id := range ids {
		if trimmed := strings.TrimSpace(id); linked[strings.ToLower(trimmed)] {
			unknown = append(unknown, id)
		} else {
			roots[id] = trimmed
		}
	}
	for id, root := range s.lookupCharacterIdentityRoots(ctx, sid, unknown) {
		roots[id] = root
	}
	return roots
}

func (s *Server) lookupCharacterIdentityRoots(ctx context.Context, sid string, ids []string) map[string]string {
	return lookupConcurrently(ids, identityLookupConcurrency, func(id string) string {
		return s.characterIdentityRoot(ctx, sid, id)
	})
}

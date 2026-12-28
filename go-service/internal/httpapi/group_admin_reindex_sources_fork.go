package httpapi

import (
	"context"
	"fmt"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// withFullSources reads the turns to replay again with their text, which the
// check of all turns left out. A turn that cannot be read is reported instead.
func (s *Server) withFullSources(ctx context.Context, sid string, candidates []adminCanonicalMemoryReplayCandidate) (full []adminCanonicalMemoryReplayCandidate, failedTurns []int64, errorsOut []string) {
	sources, ok := s.Store.(store.SourceRevisionStore)
	if !ok {
		return candidates, nil, nil
	}
	full = make([]adminCanonicalMemoryReplayCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		revision := candidate.Source.SourceRevision
		source, err := sources.GetSourceRevision(ctx, sid, revision)
		if err == nil && source == nil {
			err = store.ErrNotFound
		}
		if err != nil {
			failedTurns = append(failedTurns, int64(candidate.Source.TurnIndex))
			errorsOut = append(errorsOut, fmt.Sprintf("source_revision:%s read: %v", revision, err))
			continue
		}
		candidate.Source = source
		full = append(full, candidate)
	}
	return full, failedTurns, errorsOut
}

type sourceRead struct {
	source *store.MemorySourceRevision
	err    error
}

// readSourceRevisions reads the given turns' sources, many per query when the
// store can. If that fails they are read one by one, so that a turn that
// cannot be read is the only one reported.
func readSourceRevisions(ctx context.Context, sources store.SourceRevisionStore, sid string, revisions []string) map[string]sourceRead {
	if batch, ok := sources.(store.SourceRevisionBatchReader); ok {
		if found, err := batch.GetSourceRevisions(ctx, sid, revisions); err == nil {
			reads := make(map[string]sourceRead, len(revisions))
			for _, revision := range revisions {
				read := sourceRead{source: found[revision]}
				if read.source == nil {
					read.err = store.ErrNotFound
				}
				reads[revision] = read
			}
			return reads
		}
	}
	return lookupConcurrently(revisions, identityLookupConcurrency, func(revision string) sourceRead {
		source, err := sources.GetSourceRevision(ctx, sid, revision)
		return sourceRead{source, err}
	})
}

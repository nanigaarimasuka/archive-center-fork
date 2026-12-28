package httpapi

import "github.com/risulongmemory/archive-center-go/internal/store"

// worldlineSourceIndex finds a session's stored turns by their message or
// logical turn. It is built once and shared by every message of a branch.
type worldlineSourceIndex struct {
	byMessage map[string][]store.MemorySourceRevision
	byLogical map[string][]store.MemorySourceRevision
}

func newWorldlineSourceIndex(sources []store.MemorySourceRevision) worldlineSourceIndex {
	index := worldlineSourceIndex{byMessage: map[string][]store.MemorySourceRevision{}, byLogical: map[string][]store.MemorySourceRevision{}}
	for _, source := range sources {
		index.byMessage[source.SourceMessageID] = append(index.byMessage[source.SourceMessageID], source)
		index.byLogical[source.LogicalTurnID] = append(index.byLogical[source.LogicalTurnID], source)
	}
	return index
}

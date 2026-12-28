package httpapi

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// episodeRows is what the summary of one range of turns is made from.
type episodeRows struct {
	logs     []store.ChatLog
	memories []store.Memory
	evidence []store.DirectEvidence
}

// readEpisodeRows reads the rows of one range. The messages of the other turns
// are listed without their text: which turns there are decides which ranges
// are complete.
func (s *Server) readEpisodeRows(ctx context.Context, sid string, fromTurn, toTurn int) (episodeRows, error) {
	var rows episodeRows
	unread := func(err error) bool {
		return err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrNotEnabled)
	}
	outline, err := s.Store.ListChatLogs(store.WithRowOutline(ctx), sid, 0, 0)
	if unread(err) {
		return rows, fmt.Errorf("list_chat_logs: %w", err)
	}
	inRange, err := s.Store.ListChatLogs(ctx, sid, fromTurn, toTurn)
	if unread(err) {
		return rows, fmt.Errorf("list_chat_logs: %w", err)
	}
	rows.logs = append(slices.DeleteFunc(outline, func(log store.ChatLog) bool {
		return log.TurnIndex >= fromTurn && log.TurnIndex <= toTurn
	}), inRange...)

	rows.memories, err = s.Store.ListMemories(store.WithoutEmbeddings(ctx), sid, fromTurn, toTurn)
	if err == nil && len(rows.memories) == 0 {
		// A session without any memory gets its summary from the messages; one
		// that only lacks those of the range waits for them.
		rows.memories, err = s.Store.ListMemories(store.WithRowOutline(ctx), sid, 0, 0)
	}
	if unread(err) {
		return rows, fmt.Errorf("list_memories: %w", err)
	}
	if lister, ok := s.Store.(store.EvidenceSpanLister); ok {
		rows.evidence, err = lister.ListEvidenceOfTurns(ctx, sid, fromTurn, toTurn)
	} else {
		rows.evidence, err = s.Store.ListEvidence(ctx, sid)
	}
	if unread(err) {
		return rows, fmt.Errorf("list_evidence: %w", err)
	}
	// Nothing listed is an answer; nil would make the summary read them all.
	rows.memories = append([]store.Memory{}, rows.memories...)
	rows.evidence = append([]store.DirectEvidence{}, rows.evidence...)
	return rows, nil
}

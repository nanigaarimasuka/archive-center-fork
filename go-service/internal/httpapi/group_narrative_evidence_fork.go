package httpapi

import (
	"context"
	"errors"
	"slices"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// narrativePart names what a caller of collectNarrativeEvidence reads. In a
// long session the lists together are over 100 MB, so callers that use one or
// two of them name those.
type narrativePart int

const (
	// narrativeEverything is every list; the audit rows come without details.
	narrativeEverything narrativePart = iota
	// narrativeAuditDetails is everything, with the details of the audit rows.
	narrativeAuditDetails
	narrativeChatLogs
	narrativeMemories
	narrativeDirectEvidence
	narrativeEpisodes
	narrativeResumePack
)

// collectNarrativeEvidence reads the named parts of a session, or everything
// when none is named. A list that cannot be read stays empty.
func (s *Server) collectNarrativeEvidence(ctx context.Context, chatSessionID string, parts ...narrativePart) narrativeEvidence {
	var ev narrativeEvidence
	if s.Store == nil {
		ev.Disabled = true
		return ev
	}
	auditCtx := store.WithRowOutline(ctx)
	if slices.Contains(parts, narrativeAuditDetails) {
		parts, auditCtx = nil, ctx
	}
	wants := func(part narrativePart) bool { return len(parts) == 0 || slices.Contains(parts, part) }
	ev.ChatLogs = readNarrativePart(wants(narrativeChatLogs), &ev.Disabled, func() ([]store.ChatLog, error) { return s.Store.ListChatLogs(ctx, chatSessionID, 0, 0) })
	ev.Memories = readNarrativePart(wants(narrativeMemories), &ev.Disabled, func() ([]store.Memory, error) {
		return s.Store.ListMemories(store.WithoutEmbeddings(ctx), chatSessionID, 0, 0)
	})
	ev.Evidence = readNarrativePart(wants(narrativeDirectEvidence), &ev.Disabled, func() ([]store.DirectEvidence, error) { return s.Store.ListEvidence(ctx, chatSessionID) })
	ev.KGTriples = readNarrativePart(wants(narrativeEverything), &ev.Disabled, func() ([]store.KGTriple, error) { return s.Store.ListKGTriples(ctx, chatSessionID) })
	ev.Storylines = readNarrativePart(wants(narrativeEverything), &ev.Disabled, func() ([]store.Storyline, error) { return s.Store.ListStorylines(ctx, chatSessionID) })
	ev.WorldRules = readNarrativePart(wants(narrativeEverything), &ev.Disabled, func() ([]store.WorldRule, error) { return s.Store.ListWorldRules(ctx, chatSessionID) })
	ev.CharacterStates = readNarrativePart(wants(narrativeEverything), &ev.Disabled, func() ([]store.CharacterState, error) { return s.Store.ListCharacterStates(ctx, chatSessionID) })
	ev.PendingThreads = readNarrativePart(wants(narrativeEverything), &ev.Disabled, func() ([]store.PendingThread, error) { return s.Store.ListPendingThreads(ctx, chatSessionID, "") })
	ev.ActiveStates = readNarrativePart(wants(narrativeEverything), &ev.Disabled, func() ([]store.ActiveState, error) { return s.Store.ListActiveStates(ctx, chatSessionID, "") })
	ev.CanonicalStateLayers = readNarrativePart(wants(narrativeEverything), &ev.Disabled, func() ([]store.CanonicalStateLayer, error) {
		return s.Store.ListCanonicalStateLayers(ctx, chatSessionID, "")
	})
	ev.EpisodeSummaries = readNarrativePart(wants(narrativeEpisodes), &ev.Disabled, func() ([]store.EpisodeSummary, error) {
		return s.Store.ListEpisodeSummaries(ctx, chatSessionID, 0, 0, 0)
	})
	ev.ResumePack = readNarrativePart(wants(narrativeResumePack), &ev.Disabled, func() (*store.ResumePack, error) { return s.Store.GetResumePack(ctx, chatSessionID, "") })
	ev.AuditLogs = readNarrativePart(wants(narrativeEverything), &ev.Disabled, func() ([]store.AuditLog, error) { return s.Store.ListAuditLogs(auditCtx, chatSessionID, "", 0) })
	ev.CriticFeedback = readNarrativePart(wants(narrativeEverything), &ev.Disabled, func() ([]store.CriticFeedback, error) { return s.Store.ListCriticFeedback(ctx, chatSessionID, "", 0) })
	return ev
}

// readNarrativePart reads one part if it is wanted. disabled is set when the
// store is off; other errors leave the part empty.
func readNarrativePart[T any](wanted bool, disabled *bool, read func() (T, error)) T {
	var empty T
	if !wanted {
		return empty
	}
	value, err := read()
	if err != nil {
		*disabled = *disabled || errors.Is(err, store.ErrNotEnabled)
		return empty
	}
	return value
}

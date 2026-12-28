package httpapi

import (
	"github.com/risulongmemory/archive-center-go/internal/store"
)

// narrativeEvidence aggregates store-backed read evidence for a single session.
type narrativeEvidence struct {
	ChatLogs             []store.ChatLog
	Memories             []store.Memory
	Evidence             []store.DirectEvidence
	KGTriples            []store.KGTriple
	Storylines           []store.Storyline
	WorldRules           []store.WorldRule
	CharacterStates      []store.CharacterState
	PendingThreads       []store.PendingThread
	ActiveStates         []store.ActiveState
	CanonicalStateLayers []store.CanonicalStateLayer
	EpisodeSummaries     []store.EpisodeSummary
	ResumePack           *store.ResumePack
	AuditLogs            []store.AuditLog
	CriticFeedback       []store.CriticFeedback
	Disabled             bool
}

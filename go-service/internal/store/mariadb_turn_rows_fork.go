package store

import "context"

// TurnRowsLister lists what storing the result of one turn compares it with,
// without reading the rest of the session.
type TurnRowsLister interface {
	ListEvidenceAbout(ctx context.Context, chatSessionID string, turnIndex int) ([]DirectEvidence, error)
	ListTurnKGTriples(ctx context.Context, chatSessionID string, turnIndex int) ([]KGTriple, error)
}

// ListEvidenceAbout returns, in ListEvidence's order, every row that any rule
// can place at the turn: by its start, its anchor or the turns it spans. Rows
// without a positive start turn are included for the caller to judge, and so
// are rows that a row of the turn replaced. The session's newest row is always
// included: provisional ids are counted on from it.
func (m *mariadbStore) ListEvidenceAbout(ctx context.Context, chatSessionID string, turnIndex int) ([]DirectEvidence, error) {
	return m.queryEvidence(ctx, `chat_session_id = ? AND (
			source_turn_start <= 0 OR source_turn_start = ?
			OR (source_turn_start < ? AND source_turn_end >= ?)
			OR turn_anchor = ? OR turn_anchor < 0
			OR superseded_by_id IN (SELECT id FROM (
				SELECT id FROM direct_evidence_records WHERE chat_session_id = ? AND source_turn_start = ?
			) own)
			OR id = (SELECT MAX(id) FROM direct_evidence_records WHERE chat_session_id = ?)
		)`, chatSessionID, turnIndex, turnIndex, turnIndex, turnIndex, chatSessionID, turnIndex, chatSessionID)
}

// ListTurnKGTriples returns the relations that were read from the turn.
func (m *mariadbStore) ListTurnKGTriples(ctx context.Context, chatSessionID string, turnIndex int) ([]KGTriple, error) {
	return m.queryKGTriples(ctx, "chat_session_id = ? AND source_turn = ?", chatSessionID, turnIndex)
}

// EvidenceSpanLister lists the evidence of a range of turns.
type EvidenceSpanLister interface {
	ListEvidenceOfTurns(ctx context.Context, chatSessionID string, fromTurn, toTurn int) ([]DirectEvidence, error)
}

// ListEvidenceOfTurns returns, in ListEvidence's order, every row that can
// touch the range, replaced and deleted ones included. Rows without a positive
// start turn are included for the caller to judge.
func (m *mariadbStore) ListEvidenceOfTurns(ctx context.Context, chatSessionID string, fromTurn, toTurn int) ([]DirectEvidence, error) {
	return m.queryEvidence(ctx, `chat_session_id = ? AND (source_turn_start <= 0
		OR (source_turn_start <= ? AND (source_turn_end >= ? OR source_turn_end <= 0)))`, chatSessionID, toTurn, fromTurn)
}

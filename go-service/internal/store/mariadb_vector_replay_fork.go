package store

import "context"

// TurnEvidenceLister lists the evidence of one turn without reading the rest
// of the session.
type TurnEvidenceLister interface {
	ListTurnEvidence(ctx context.Context, chatSessionID string, turnIndex int) ([]DirectEvidence, error)
}

// ListTurnEvidence returns, in ListEvidence's order, every row that can belong
// to the turn. Rows without a positive start turn are placed by their anchor,
// so they are included for the caller to judge.
func (m *mariadbStore) ListTurnEvidence(ctx context.Context, chatSessionID string, turnIndex int) ([]DirectEvidence, error) {
	return m.queryEvidence(ctx, "chat_session_id = ? AND (source_turn_start = ? OR source_turn_start <= 0)", chatSessionID, turnIndex)
}

// WaitingVectorDocumentLister lists the documents of a session that still
// have a vector operation to run.
type WaitingVectorDocumentLister interface {
	ListWaitingVectorDocuments(ctx context.Context, chatSessionID string) (map[string]bool, error)
}

func (m *mariadbStore) ListWaitingVectorDocuments(ctx context.Context, chatSessionID string) (map[string]bool, error) {
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	rows, err := m.db.QueryContext(ctx, `
		SELECT DISTINCT document_id
		FROM memory_vector_outbox
		WHERE chat_session_id = ? AND status IN ('pending', 'leased', 'retryable', 'needs_embedding')
	`, chatSessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	waiting := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		waiting[id] = true
	}
	return waiting, rows.Err()
}

type settledVectorContextKey struct{}

// WithSettledVectors lets a vector replay under ctx skip the operations that
// would change nothing: an upsert of a document that is stored just so, or a
// delete of one that is not stored.
func WithSettledVectors(ctx context.Context, settled func(*MemoryVectorOutboxItem) bool) context.Context {
	return context.WithValue(ctx, settledVectorContextKey{}, settled)
}

// VectorSettled reports whether a replay under ctx may skip this operation.
func VectorSettled(ctx context.Context, item *MemoryVectorOutboxItem) bool {
	settled, _ := ctx.Value(settledVectorContextKey{}).(func(*MemoryVectorOutboxItem) bool)
	return settled != nil && item != nil && settled(item)
}

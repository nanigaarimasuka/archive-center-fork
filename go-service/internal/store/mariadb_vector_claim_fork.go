package store

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"
)

// Finding the oldest waiting vector operation reads and sorts the whole
// queue, which took longer than the operation itself once thousands were
// waiting. The queue is therefore listed once and worked off from that list.
// Every operation is still checked by the full claim condition when it is
// leased, so an outdated list only means an id is passed over.
const memoryVectorClaimListSize = 512

type vectorGroupsAcrossTurnsContextKey struct{}

// WithVectorGroupsAcrossTurns lets a claim under ctx lease upserts of several
// turns together.
func WithVectorGroupsAcrossTurns(ctx context.Context) context.Context {
	return context.WithValue(ctx, vectorGroupsAcrossTurnsContextKey{}, true)
}

// listClaimableMemoryVectorOperations lists the next operations of a lane for
// the claims that follow. Failing to only leaves them to look for themselves.
func (m *mariadbStore) listClaimableMemoryVectorOperations(ctx context.Context, now time.Time, operation string) {
	query := "SELECT o.id" + memoryVectorOperationClaimable
	args := []any{now, now, now}
	if operation != "" {
		query += " AND o.operation = ?"
		args = append(args, operation)
	}
	rows, err := m.db.QueryContext(ctx, query+" ORDER BY o.created_at, o.id LIMIT ?", append(args, memoryVectorClaimListSize)...)
	if err != nil {
		return
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if rows.Scan(&id) != nil {
			return
		}
		ids = append(ids, id)
	}
	if rows.Err() != nil {
		return
	}
	if m.claimableVectorOperations == nil {
		m.claimableVectorOperations = map[string][]int64{}
	}
	m.claimableVectorOperations[operation] = ids
}

// claimListedMemoryVectorOperations leases the oldest listed operation that is
// still waiting, with the listed ones that can be done together with it. It
// returns none when the list has no more.
func (m *mariadbStore) claimListedMemoryVectorOperations(ctx context.Context, tx *sql.Tx, leaseOwner string, now time.Time, leaseDuration time.Duration, operation string) ([]*MemoryVectorOutboxItem, error) {
	for listed := m.claimableVectorOperations[operation]; len(listed) > 0; listed = m.claimableVectorOperations[operation] {
		size := memoryVectorUpsertClaimBatchSize
		if operation == "delete" {
			size = memoryVectorDeleteClaimBatchSize
		}
		ids := listed[:min(size, len(listed))]
		found, err := selectListedMemoryVectorOperations(ctx, tx, now, ids)
		if err != nil {
			return nil, err
		}
		claimed, later := []*MemoryVectorOutboxItem{}, []int64{}
		for _, item := range found {
			if len(claimed) == 0 || sameMemoryVectorGroup(ctx, claimed[0], item) {
				claimed = append(claimed, item)
			} else {
				later = append(later, item.ID)
			}
		}
		if len(claimed) > 0 && claimed[0].Operation == "upsert" && !claimed[0].EmbeddingReady && len(claimed) < memoryVectorUpsertClaimBatchSize {
			// The rest of the turn may be further down, or not listed at all.
			siblings, err := selectMemoryVectorOperationSiblingsForLease(ctx, tx, claimed[0], now)
			if err != nil {
				return nil, err
			}
			for _, sibling := range siblings {
				known := slices.ContainsFunc(claimed, func(item *MemoryVectorOutboxItem) bool { return item.ID == sibling.ID })
				if !known && len(claimed) < memoryVectorUpsertClaimBatchSize {
					claimed = append(claimed, sibling)
				}
			}
		}
		if err := leaseMemoryVectorOperations(ctx, tx, claimed, leaseOwner, now, leaseDuration); err != nil {
			return nil, err
		}
		m.claimableVectorOperations[operation] = append(later, listed[len(ids):]...)
		if len(claimed) > 0 {
			return claimed, nil
		}
	}
	return nil, nil
}

func selectListedMemoryVectorOperations(ctx context.Context, tx *sql.Tx, now time.Time, ids []int64) ([]*MemoryVectorOutboxItem, error) {
	args := []any{now, now, now}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := tx.QueryContext(ctx, memoryVectorOperationSelect+memoryVectorOperationClaimable+
		" AND o.id IN (?"+strings.Repeat(",?", len(ids)-1)+") ORDER BY o.created_at, o.id FOR UPDATE", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []*MemoryVectorOutboxItem{}
	for rows.Next() {
		item, err := scanMemoryVectorOutboxItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func sameMemoryVectorGroup(ctx context.Context, first, item *MemoryVectorOutboxItem) bool {
	acrossTurns, _ := ctx.Value(vectorGroupsAcrossTurnsContextKey{}).(bool)
	return item.ChatSessionID == first.ChatSessionID && item.Operation == first.Operation &&
		item.EmbeddingReady == first.EmbeddingReady && item.RequiredSourceState == first.RequiredSourceState &&
		(item.Operation == "delete" || acrossTurns || item.SourceRevision == first.SourceRevision)
}

// firstWaitingVectorDelete returns the id of a session's first deletion that
// is not finished yet, or 0. Finished rows stay in the queue for good, and the
// clean-up of duplicates reads it by id: from the first row on, that was
// 330,000 rows to find nothing.
func (m *mariadbStore) firstWaitingVectorDelete(ctx context.Context, chatSessionID string) (int64, error) {
	var id sql.NullInt64
	err := m.db.QueryRowContext(ctx, `
		SELECT MIN(id) FROM memory_vector_outbox
		WHERE status IN ('pending', 'retryable', 'leased', 'needs_embedding')
		  AND chat_session_id = ? AND operation = 'delete'
	`, chatSessionID).Scan(&id)
	return id.Int64, err
}

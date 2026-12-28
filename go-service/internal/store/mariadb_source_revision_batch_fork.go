package store

import (
	"context"
	"database/sql"
	"strings"
)

// SourceRevisionBatchReader reads many source revisions of a session at once.
type SourceRevisionBatchReader interface {
	// GetSourceRevisions returns the revisions it finds, by revision. One that
	// is missing from the result does not exist.
	GetSourceRevisions(ctx context.Context, chatSessionID string, sourceRevisions []string) (map[string]*MemorySourceRevision, error)
}

// sourceRevisionBatch keeps one query's rows, some 60 KB each in full, small.
const sourceRevisionBatch = 100

// sourceRevisionColumns lists the columns scanSourceRevision reads, in order.
func sourceRevisionColumns(ctx context.Context) string {
	selection := rowSelectionFromContext(ctx)
	return `id, contract_version, source_revision, chat_session_id,
		       logical_turn_id, turn_index, source_message_id,
		       source_generation_id, branch_id, branch_state,
		       ` + selection.columns("raw_user_content, raw_assistant_content", "raw_user_content", "raw_assistant_content") + `, combined_content_hash,
		       user_observed_content_hash, assistant_observed_content_hash,
		       hash_algorithm, host_observed_at_ms, lifecycle_state,
		       superseded_by_revision, invalidation_reason,
		       derived_admission_state, derived_admission_version,
		       derived_extractor_version, derived_index_version,
		       derived_result_hash, derived_result_json, derived_admitted_at,
		       ` + selection.columns("critic_input_snapshot_json", "critic_input_snapshot_json") + `, critic_input_snapshot_hash,
		       created_at, updated_at`
}

// scanSourceRevision reads one row of sourceRevisionColumns.
func scanSourceRevision(row interface{ Scan(...any) error }) (*MemorySourceRevision, error) {
	source := &MemorySourceRevision{}
	var sourceMessageID, sourceGenerationID, branchID sql.NullString
	var supersededByRevision, invalidationReason sql.NullString
	var userObservedContentHash, assistantObservedContentHash sql.NullString
	var derivedResultHash sql.NullString
	var derivedResultJSON sql.NullString
	var criticInputSnapshotJSON sql.NullString
	var criticInputSnapshotHash sql.NullString
	var derivedAdmittedAt sql.NullTime
	if err := row.Scan(
		&source.ID, &source.ContractVersion, &source.SourceRevision,
		&source.ChatSessionID, &source.LogicalTurnID, &source.TurnIndex,
		&sourceMessageID, &sourceGenerationID, &branchID, &source.BranchState,
		&source.UserContent, &source.AssistantContent,
		&source.CombinedContentHash, &userObservedContentHash,
		&assistantObservedContentHash, &source.HashAlgorithm,
		&source.HostObservedAtMS, &source.LifecycleState,
		&supersededByRevision, &invalidationReason,
		&source.DerivedAdmissionState, &source.DerivedAdmissionVersion,
		&source.DerivedExtractorVersion, &source.DerivedIndexVersion,
		&derivedResultHash, &derivedResultJSON, &derivedAdmittedAt,
		&criticInputSnapshotJSON, &criticInputSnapshotHash,
		&source.CreatedAt, &source.UpdatedAt,
	); err != nil {
		return nil, err
	}
	source.SourceMessageID = sourceMessageID.String
	source.SourceGenerationID = sourceGenerationID.String
	source.BranchID = branchID.String
	source.UserObservedContentHash = userObservedContentHash.String
	source.AssistantObservedContentHash = assistantObservedContentHash.String
	source.SupersededByRevision = supersededByRevision.String
	source.InvalidationReason = invalidationReason.String
	source.DerivedResultHash = derivedResultHash.String
	source.DerivedResultJSON = derivedResultJSON.String
	source.DerivedAdmittedAt = derivedAdmittedAt.Time
	source.CriticInputSnapshotJSON = criticInputSnapshotJSON.String
	source.CriticInputSnapshotHash = criticInputSnapshotHash.String
	return source, nil
}

func (m *mariadbStore) GetSourceRevisions(ctx context.Context, chatSessionID string, sourceRevisions []string) (map[string]*MemorySourceRevision, error) {
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	found := make(map[string]*MemorySourceRevision, len(sourceRevisions))
	for start := 0; start < len(sourceRevisions); start += sourceRevisionBatch {
		batch := sourceRevisions[start:min(start+sourceRevisionBatch, len(sourceRevisions))]
		args := []any{strings.TrimSpace(chatSessionID)}
		for _, revision := range batch {
			args = append(args, strings.TrimSpace(revision))
		}
		rows, err := m.db.QueryContext(ctx, `
			SELECT `+sourceRevisionColumns(ctx)+`
			FROM memory_source_revisions
			WHERE chat_session_id = ? AND source_revision IN (?`+strings.Repeat(",?", len(batch)-1)+`)
		`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			source, err := scanSourceRevision(rows)
			if err != nil {
				_ = rows.Close()
				return nil, err
			}
			found[source.SourceRevision] = source
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return found, nil
}

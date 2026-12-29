package store

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
)

// reconcileAdmissionEvidenceTx makes the saved evidence of a turn what the
// admission says: known texts are kept or brought up to date, new ones added,
// and the others retired. It returns the row of each text.
func reconcileAdmissionEvidenceTx(ctx context.Context, tx *sql.Tx, admission *MemoryAdmission) (map[string]int64, admissionReconcileResult, error) {
	result := admissionReconcileResult{}
	saved, err := admissionEvidenceRowsTx(ctx, tx, admission)
	if err != nil {
		return nil, result, err
	}
	first := make(map[string]admissionEvidenceRow, len(saved))
	for _, row := range saved {
		if _, seen := first[strings.TrimSpace(row.text)]; !seen {
			first[strings.TrimSpace(row.text)] = row
		}
	}
	idsByText := map[string]int64{}
	for _, evidence := range admission.Evidence {
		if evidence == nil {
			continue
		}
		key := strings.TrimSpace(evidence.EvidenceText)
		if _, done := idsByText[key]; done || key == "" {
			continue
		}
		prior, known := first[key]
		switch {
		case !known:
			err = insertAdmissionEvidenceTx(ctx, tx, evidence)
			result.inserted++
		default:
			evidence.ID = prior.id
			if prior.tombstoned || prior.saved != admissionEvidenceValuesOf(evidence) {
				err = updateAdmissionEvidenceTx(ctx, tx, admission.ChatSessionID, evidence)
			}
			if prior.tombstoned {
				result.reactivated++
			}
		}
		if err != nil {
			return nil, result, err
		}
		idsByText[key] = evidence.ID
	}
	for _, row := range saved {
		key := strings.TrimSpace(row.text)
		_, wanted := idsByText[key]
		if row.tombstoned || wanted && first[key].id == row.id {
			continue
		}
		reason := "retired_evidence"
		if first[key].id != row.id {
			reason = "duplicate_evidence"
		}
		queued, err := retireAdmissionEvidenceTx(ctx, tx, admission, row.id, reason)
		if err != nil {
			return nil, result, err
		}
		if queued {
			result.vectorOperations++
		}
		result.retired++
	}
	return idsByText, result, nil
}

// admissionEvidenceRowsTx reads and locks what the critic found in the turn before.
func admissionEvidenceRowsTx(ctx context.Context, tx *sql.Tx, admission *MemoryAdmission) ([]admissionEvidenceRow, error) {
	saved := []admissionEvidenceRow{}
	err := queryRows(ctx, tx, func(row rowScanner) error {
		var item admissionEvidenceRow
		err := row.Scan(
			&item.id, &item.text, &item.tombstoned, &item.saved.kind,
			&item.saved.messageIDs, &item.saved.hash,
			&item.saved.archiveState, &item.saved.verification, &item.saved.gate,
			&item.saved.lineage, &item.saved.setAside,
		)
		saved = append(saved, item)
		return err
	}, `
		SELECT id, evidence_text, tombstoned, COALESCE(evidence_kind, ''),
		       COALESCE(source_message_ids_json, ''), COALESCE(source_hash, ''),
		       COALESCE(archive_state, ''), COALESCE(capture_verification, ''), COALESCE(committed_gate, ''),
		       COALESCE(lineage_json, ''), COALESCE(repair_needed, FALSE) OR COALESCE(superseded_by_id, 0) <> 0
		FROM direct_evidence_records
		WHERE chat_session_id = ?
		  AND source_turn_start = ? AND source_turn_end = ?
		  AND capture_stage = 'critic_extract'
		ORDER BY id
		FOR UPDATE
	`, admission.ChatSessionID, admission.TurnIndex, admission.TurnIndex)
	return saved, err
}

func updateAdmissionEvidenceTx(ctx context.Context, tx *sql.Tx, chatSessionID string, evidence *DirectEvidence) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE direct_evidence_records
		SET evidence_kind = ?, source_message_ids_json = ?, source_hash = ?,
		    archive_state = ?, capture_verification = ?, committed_gate = ?,
		    lineage_json = ?, repair_needed = FALSE, tombstoned = FALSE,
		    superseded_by_id = NULL
		WHERE id = ? AND chat_session_id = ?
	`, evidence.EvidenceKind, nullableString(evidence.SourceMessageIDsJSON),
		nullableString(evidence.SourceHash), evidence.ArchiveState,
		evidence.CaptureVerification, nullableString(evidence.CommittedGate),
		nullableString(evidence.LineageJSON), evidence.ID,
		chatSessionID)
	return err
}

func insertAdmissionEvidenceTx(ctx context.Context, tx *sql.Tx, evidence *DirectEvidence) error {
	res, err := tx.ExecContext(ctx, `
		INSERT INTO direct_evidence_records (
			chat_session_id, evidence_kind, evidence_text, source_turn_start,
			source_turn_end, turn_anchor, source_message_ids_json, source_hash,
			archive_state, capture_stage, capture_verification, committed_gate,
			lineage_json, repair_needed, tombstoned, superseded_by_id, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, evidence.ChatSessionID, evidence.EvidenceKind, evidence.EvidenceText,
		evidence.SourceTurnStart, evidence.SourceTurnEnd, evidence.TurnAnchor,
		nullableString(evidence.SourceMessageIDsJSON), nullableString(evidence.SourceHash),
		evidence.ArchiveState, evidence.CaptureStage,
		evidence.CaptureVerification, nullableString(evidence.CommittedGate),
		nullableString(evidence.LineageJSON), evidence.RepairNeeded,
		evidence.Tombstoned, evidence.SupersededByID,
		nonZeroTime(evidence.CreatedAt))
	if err != nil {
		return err
	}
	evidence.ID, err = res.LastInsertId()
	return err
}

// retireAdmissionEvidenceTx takes an evidence out of use, with its vector. It
// says whether the removal of the vector was queued.
func retireAdmissionEvidenceTx(ctx context.Context, tx *sql.Tx, admission *MemoryAdmission, id int64, reason string) (bool, error) {
	if _, err := tx.ExecContext(ctx, `
		UPDATE direct_evidence_records
		SET tombstoned = TRUE, repair_needed = FALSE
		WHERE id = ? AND chat_session_id = ?
	`, id, admission.ChatSessionID); err != nil {
		return false, err
	}
	documentID := "evidence:" + admission.ChatSessionID + ":" + strconv.FormatInt(id, 10)
	if err := cancelAdmissionPendingVectorUpsertsTx(ctx, tx, documentID, reason, admission.CreatedAt); err != nil {
		return false, err
	}
	return enqueueAdmissionVectorDeleteTx(ctx, tx, admission, documentID, "active", reason)
}

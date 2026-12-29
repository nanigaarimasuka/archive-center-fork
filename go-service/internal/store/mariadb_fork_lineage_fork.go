package store

import "database/sql"

// forkLineageColumns are the columns scanForkLineage reads.
const forkLineageColumns = `id, contract_version, lineage_state, chat_session_id,
		       scope_id, parent_scope_id, copied_from_scope_id, copied_from_session_id,
		       fork_turn, fork_source_message_id, fork_source_role, idempotency_key,
		       imported_at, divergence_marker, provenance_source,
		       inheritance_mode, inherited_items_json, created_at, updated_at`

func scanForkLineage(row rowScanner) (ForkLineageRecord, error) {
	var item ForkLineageRecord
	var scopeID, parentScopeID, copiedFromScopeID, copiedFromSessionID sql.NullString
	var forkTurn sql.NullInt64
	var forkSourceMessageID, forkSourceRole, idempotencyKey sql.NullString
	var divergenceMarker, inheritedItemsJSON sql.NullString
	if err := row.Scan(
		&item.ID, &item.ContractVersion, &item.LineageState, &item.ChatSessionID,
		&scopeID, &parentScopeID, &copiedFromScopeID, &copiedFromSessionID,
		&forkTurn, &forkSourceMessageID, &forkSourceRole, &idempotencyKey,
		&item.ImportedAt, &divergenceMarker, &item.ProvenanceSource,
		&item.InheritanceMode, &inheritedItemsJSON, &item.CreatedAt, &item.UpdatedAt,
	); err != nil {
		return item, err
	}
	item.ScopeID = stringFromNull(scopeID)
	item.ParentScopeID = stringFromNull(parentScopeID)
	item.CopiedFromScopeID = stringFromNull(copiedFromScopeID)
	item.CopiedFromSessionID = stringFromNull(copiedFromSessionID)
	item.ForkTurn = int(forkTurn.Int64)
	item.ForkSourceMessageID = stringFromNull(forkSourceMessageID)
	item.ForkSourceRole = stringFromNull(forkSourceRole)
	item.IdempotencyKey = stringFromNull(idempotencyKey)
	item.DivergenceMarker = stringFromNull(divergenceMarker)
	item.InheritedItemsJSON = stringFromNull(inheritedItemsJSON)
	return item, nil
}

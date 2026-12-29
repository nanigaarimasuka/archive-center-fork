package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// lorebookSnapshotSave writes one observation of the host's lorebook.
type lorebookSnapshotSave struct {
	ctx        context.Context
	tx         *sql.Tx
	item       *LorebookReferenceSnapshot
	scopeID    int64
	observedAt time.Time
	lifecycle  string // the state its entries are stored in
	current    bool   // whether its entries become the current ones
	signature  string // of its entries
	result     *LorebookReferenceSnapshotResult
}

// ApplyLorebookReferenceSnapshot records an observation. A complete one from
// a chat with consent replaces the current entries, unless a later one is
// already stored; a revoked consent takes them away. What was replaced stays
// as an earlier lorebook of the session, each different one once.
func (m *mariadbStore) ApplyLorebookReferenceSnapshot(ctx context.Context, item *LorebookReferenceSnapshot) (*LorebookReferenceSnapshotResult, error) {
	if err := ValidateLorebookReferenceSnapshot(item); err != nil {
		return nil, err
	}
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	entries, err := storedLorebookEntries(item.Entries)
	if err != nil {
		return nil, err
	}
	signature, origins := lorebookSignature(entries), lorebookOrigins(entries)
	provenanceJSON, err := lorebookProvenance(item.ProvenanceJSON, signature, origins)
	if err != nil {
		return nil, err
	}
	observedAt := item.ObservedAt.UTC()
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	save := &lorebookSnapshotSave{ctx: ctx, tx: tx, item: item, observedAt: observedAt, lifecycle: LorebookLifecyclePartial, signature: signature}
	outOfOrder, err := save.findScope()
	if err != nil {
		return nil, err
	}
	save.result = &LorebookReferenceSnapshotResult{
		ScopeID: save.scopeID, SnapshotID: strings.TrimSpace(item.SnapshotID),
		ObservationState: item.ObservationState, ObservedEntryCount: len(entries),
		LifecycleAction: "observation_recorded",
	}
	stored, err := listLorebookSnapshots(ctx, tx, strings.TrimSpace(item.Scope.ChatSessionID))
	if err != nil {
		return nil, err
	}
	if same := save.sameAsCurrent(stored, origins, outOfOrder); same != nil {
		if err := save.confirmCurrent(same); err != nil {
			return nil, err
		}
	} else {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO lorebook_reference_snapshots
				(snapshot_id, scope_id, contract_version, consent_state, observation_state,
				 complete_snapshot, entry_count, provenance_json, observed_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, save.result.SnapshotID, save.scopeID, item.ContractVersion, item.ConsentState,
			item.ObservationState, item.CompleteSnapshot, len(entries), provenanceJSON, observedAt); err != nil {
			return nil, err
		}
		if err := save.retirePrevious(outOfOrder); err != nil {
			return nil, err
		}
		if save.current || outOfOrder && !slices.ContainsFunc(stored, save.sameContent) {
			if err := save.insertEntries(entries); err != nil {
				return nil, err
			}
		}
		if err := save.dropRepeated(stored); err != nil {
			return nil, err
		}
	}
	if save.current {
		save.result.CurrentEntryCount = len(entries)
	} else if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM lorebook_reference_entries WHERE scope_id = ? AND is_current = TRUE`, save.scopeID).Scan(&save.result.CurrentEntryCount); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return save.result, nil
}

func lorebookJSONOrEmpty(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "{}", nil
	}
	if !json.Valid([]byte(raw)) {
		return "", ErrInvalidLorebookReference
	}
	return raw, nil
}

// findScope finds or creates the scope of the observation. It also says
// whether an observation with authority is stored already that is later.
func (s *lorebookSnapshotSave) findScope() (outOfOrder bool, err error) {
	scope := s.item.Scope
	modulesJSON, identityJSON, err := lorebookScopeJSON(scope)
	if err != nil {
		return false, err
	}
	if err := lockLorebookReferenceSession(s.ctx, s.tx, scope.ChatSessionID); err != nil {
		return false, err
	}
	row, err := findLorebookReferenceScope(s.ctx, s.tx, scope, true)
	if err == ErrNotFound {
		created, err := s.tx.ExecContext(s.ctx, `
			INSERT INTO lorebook_reference_scopes
				(chat_session_id, character_index, chat_index, enabled_modules_json, scope_identity_json)
			VALUES (?, ?, ?, ?, ?)
		`, strings.TrimSpace(scope.ChatSessionID), nullableInt64Pointer(scope.CharacterIndex), nullableInt64Pointer(scope.ChatIndex), modulesJSON, identityJSON)
		if err != nil {
			return false, err
		}
		s.scopeID, err = created.LastInsertId()
		return false, err
	}
	if err != nil {
		return false, err
	}
	s.scopeID = row.ScopeID
	if s.item.ConsentState != LorebookConsentRevoked && !(s.item.ConsentState == LorebookConsentActive && s.replacesCurrent()) {
		return false, nil
	}
	latest, found, err := latestLorebookReferenceAuthorityObservation(s.ctx, s.tx, s.scopeID)
	return err == nil && found && s.observedAt.Before(latest), err
}

func (s *lorebookSnapshotSave) replacesCurrent() bool {
	return s.item.ObservationState == LorebookObservationObserved && s.item.CompleteSnapshot
}

// retirePrevious ends the current entries when the observation replaces or
// revokes them, and settles the state of its own entries.
func (s *lorebookSnapshotSave) retirePrevious(outOfOrder bool) error {
	var retired string
	switch {
	case outOfOrder:
		s.lifecycle = LorebookLifecycleStale
		s.result.LifecycleAction = "out_of_order_observation_recorded"
		return nil
	case s.item.ConsentState == LorebookConsentRevoked:
		retired = LorebookLifecycleConsentRevoked
		s.result.LifecycleAction = "consent_revoked"
	case s.replacesCurrent():
		retired = LorebookLifecycleStale
		s.lifecycle, s.current = LorebookLifecycleCurrent, true
		s.result.LifecycleAction = "current_projection_replaced"
	default:
		return nil
	}
	changed, err := s.tx.ExecContext(s.ctx, `
		UPDATE lorebook_reference_entries
		SET is_current = FALSE, lifecycle_state = ?, last_seen_at = ?
		WHERE scope_id = ? AND is_current = TRUE
	`, retired, s.observedAt, s.scopeID)
	if err != nil {
		return err
	}
	s.result.PreviousCurrentCount, _ = changed.RowsAffected()
	return nil
}

// lorebookInsertBytes is how much text one INSERT carries, well below the
// packet limit of the database.
const lorebookInsertBytes = 1 << 20

// insertEntries stores the entries, many with one statement.
func (s *lorebookSnapshotSave) insertEntries(entries []LorebookReferenceEntryObservation) error {
	batch := sessionMigrationRowBatch{insert: `
		INSERT INTO lorebook_reference_entries
			(scope_id, snapshot_id, host_entry_id, entry_ordinal, source_kind, source_identity,
			 entry_key, second_key, entry_comment, content, normalized_search_text, entry_mode,
			 always_active, selective, use_regex, insert_order, activation_percent, book_version,
			 folder, extensions_json, content_hash, lifecycle_state, is_current, first_seen_at, last_seen_at)
		VALUES`, row: placeholders(25)}
	size := 0
	for _, entry := range entries {
		if err := batch.add(s.ctx, s.tx, s.scopeID, s.item.SnapshotID, referenceNullable(entry.HostEntryID), entry.EntryOrdinal,
			entry.SourceKind, referenceNullable(entry.SourceIdentity), entry.Key, entry.SecondKey,
			entry.Comment, entry.Content, entry.NormalizedSearch, referenceNullable(entry.Mode),
			nullableBoolPointer(entry.AlwaysActive), nullableBoolPointer(entry.Selective), nullableBoolPointer(entry.UseRegex),
			nullableIntPointer(entry.InsertOrder), nullableFloatPointer(entry.ActivationPct), nullableInt64Pointer(entry.BookVersion),
			referenceNullable(entry.Folder), entry.ExtensionsJSON, entry.ContentHash,
			s.lifecycle, s.current, s.observedAt, s.observedAt); err != nil {
			return err
		}
		if size += len(entry.Content) + len(entry.NormalizedSearch) + len(entry.ExtensionsJSON); size > lorebookInsertBytes {
			if err := batch.flush(s.ctx, s.tx); err != nil {
				return err
			}
			size = 0
		}
	}
	return batch.flush(s.ctx, s.tx)
}

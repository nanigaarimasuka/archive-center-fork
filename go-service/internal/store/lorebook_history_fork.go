package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// storedLorebookEntries are the entries as the rows will hold them.
func storedLorebookEntries(observed []LorebookReferenceEntryObservation) ([]LorebookReferenceEntryObservation, error) {
	entries := slices.Clone(observed)
	for ordinal := range entries {
		entry := &entries[ordinal]
		entry.EntryOrdinal = ordinal
		if strings.TrimSpace(entry.SourceKind) == "" {
			entry.SourceKind = "current_host_aggregate"
		}
		extensionsJSON, err := lorebookJSONOrEmpty(entry.ExtensionsJSON)
		if err != nil {
			return nil, err
		}
		entry.ExtensionsJSON = extensionsJSON
		for _, field := range []*string{&entry.HostEntryID, &entry.SourceIdentity, &entry.Mode, &entry.Folder} {
			*field = strings.TrimSpace(*field)
		}
		entry.NormalizedSearch = normalizeLorebookSearchText(*entry)
		entry.ContentHash = lorebookDiagnosticContentHash(entry.Content)
	}
	return entries, nil
}

// lorebookEntryHash covers everything the host said about an entry, but not
// where it is from or its place in the list.
func lorebookEntryHash(entry LorebookReferenceEntryObservation) string {
	entry.SourceKind, entry.SourceIdentity, entry.NormalizedSearch, entry.ContentHash, entry.EntryOrdinal = "", "", "", "", 0
	encoded, _ := json.Marshal(entry)
	return lorebookDiagnosticContentHash(string(encoded))
}

// lorebookSignature is the same for lorebooks with the same entries in the
// same order.
func lorebookSignature(entries []LorebookReferenceEntryObservation) string {
	hashes := make([]string, len(entries))
	for i, entry := range entries {
		hashes[i] = lorebookEntryHash(entry)
	}
	return lorebookDiagnosticContentHash(strings.Join(hashes, "\n"))
}

// lorebookOrigins says where in the host the entries are from.
func lorebookOrigins(entries []LorebookReferenceEntryObservation) string {
	origins := make([]string, len(entries))
	for i, entry := range entries {
		origins[i] = entry.SourceIdentity
	}
	return lorebookDiagnosticContentHash(strings.Join(origins, "\n"))
}

// The snapshot's provenance also holds these, to compare it without its rows.
const (
	lorebookSignatureKey = "content_signature"
	lorebookOriginsKey   = "origin_signature"
)

func lorebookProvenance(raw, signature, origins string) (string, error) {
	raw, err := lorebookJSONOrEmpty(raw)
	if err != nil {
		return "", err
	}
	provenance := map[string]any{}
	if json.Unmarshal([]byte(raw), &provenance) != nil {
		return "", ErrInvalidLorebookReference
	}
	if provenance == nil { // It was null.
		provenance = map[string]any{}
	}
	provenance[lorebookSignatureKey], provenance[lorebookOriginsKey] = signature, origins
	encoded, err := json.Marshal(provenance)
	return string(encoded), err
}

// storedLorebook is a snapshot of a session with what is known of its rows.
type storedLorebook struct {
	LorebookReferencePast
	scopeID            int64
	observedAt         time.Time
	authority          bool // it said what the lorebook was
	revoked            bool // it took the consent back
	current            bool // its rows are the current ones of its scope
	signature, origins string
}

// listLorebookSnapshots lists the snapshots of a session, the latest first.
func listLorebookSnapshots(ctx context.Context, queryer mariaQueryer, chatSessionID string) ([]storedLorebook, error) {
	rows, err := queryer.QueryContext(ctx, `
		SELECT snapshot.snapshot_id, snapshot.scope_id, scope.character_index, scope.chat_index, snapshot.observed_at,
		       snapshot.provenance_json, snapshot.consent_state = 'revoked', snapshot.consent_state = 'revoked' OR (snapshot.observation_state = 'observed' AND snapshot.complete_snapshot),
		       COUNT(entry.entry_record_id), COALESCE(MAX(entry.is_current), FALSE), MIN(entry.first_seen_at), MAX(entry.last_seen_at)
		FROM lorebook_reference_scopes AS scope
		JOIN lorebook_reference_snapshots AS snapshot ON snapshot.scope_id = scope.scope_id
		LEFT JOIN lorebook_reference_entries AS entry ON entry.snapshot_id = snapshot.snapshot_id
		WHERE scope.chat_session_id = ?
		GROUP BY snapshot.snapshot_id
		ORDER BY snapshot.observed_at DESC, snapshot.created_at DESC, snapshot.snapshot_id DESC
	`, chatSessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []storedLorebook{}
	for rows.Next() {
		var item storedLorebook
		var characterIndex, chatIndex sql.NullInt64
		var firstSeenAt, lastSeenAt sql.NullTime
		var provenanceJSON string
		if err := rows.Scan(&item.SnapshotID, &item.scopeID, &characterIndex, &chatIndex, &item.observedAt,
			&provenanceJSON, &item.revoked, &item.authority, &item.EntryCount, &item.current, &firstSeenAt, &lastSeenAt); err != nil {
			return nil, err
		}
		if characterIndex.Valid {
			item.CharacterIndex = &characterIndex.Int64
		}
		if chatIndex.Valid {
			item.ChatIndex = &chatIndex.Int64
		}
		item.FirstSeenAt, item.LastSeenAt = item.observedAt, item.observedAt
		if firstSeenAt.Valid && lastSeenAt.Valid {
			item.FirstSeenAt, item.LastSeenAt = firstSeenAt.Time, lastSeenAt.Time
		}
		var provenance map[string]any
		_ = json.Unmarshal([]byte(provenanceJSON), &provenance)
		item.signature, _ = provenance[lorebookSignatureKey].(string)
		item.origins, _ = provenance[lorebookOriginsKey].(string)
		list = append(list, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	// Snapshots from before there were signatures.
	for i := range list {
		if list[i].signature != "" || !list[i].authority {
			continue
		}
		entries, err := readLorebookSnapshotEntries(ctx, queryer, list[i].SnapshotID)
		if err != nil {
			return nil, err
		}
		list[i].signature, list[i].origins = lorebookSignature(entries), lorebookOrigins(entries)
	}
	return list, nil
}

const lorebookEntrySelect = `
		SELECT host_entry_id, entry_ordinal, source_kind, source_identity, entry_key, second_key,
		       entry_comment, content, normalized_search_text, entry_mode, always_active, selective,
		       use_regex, insert_order, activation_percent, book_version, folder, extensions_json, content_hash
		FROM lorebook_reference_entries`

func readLorebookSnapshotEntries(ctx context.Context, queryer mariaQueryer, snapshotID string) ([]LorebookReferenceEntryObservation, error) {
	return readLorebookEntries(ctx, queryer, lorebookEntrySelect+`
		WHERE snapshot_id = ? ORDER BY entry_ordinal ASC, entry_record_id ASC`, snapshotID)
}

// readLorebookEntries runs a query that starts with lorebookEntrySelect.
func readLorebookEntries(ctx context.Context, queryer mariaQueryer, query string, args ...any) ([]LorebookReferenceEntryObservation, error) {
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []LorebookReferenceEntryObservation{}
	for rows.Next() {
		var entry LorebookReferenceEntryObservation
		var hostID, sourceIdentity, mode, folder sql.NullString
		if err := rows.Scan(&hostID, &entry.EntryOrdinal, &entry.SourceKind, &sourceIdentity, &entry.Key, &entry.SecondKey,
			&entry.Comment, &entry.Content, &entry.NormalizedSearch, &mode, &entry.AlwaysActive, &entry.Selective,
			&entry.UseRegex, &entry.InsertOrder, &entry.ActivationPct, &entry.BookVersion, &folder, &entry.ExtensionsJSON, &entry.ContentHash); err != nil {
			return nil, err
		}
		entry.HostEntryID, entry.SourceIdentity = hostID.String, sourceIdentity.String
		entry.Mode, entry.Folder = mode.String, folder.String
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

func (s *lorebookSnapshotSave) sameContent(stored storedLorebook) bool {
	return stored.EntryCount > 0 && stored.signature == s.signature
}

// sameAsCurrent finds the current lorebook of the scope when the observation
// only confirms it.
func (s *lorebookSnapshotSave) sameAsCurrent(stored []storedLorebook, origins string, outOfOrder bool) *storedLorebook {
	if outOfOrder || s.item.ConsentState != LorebookConsentActive || !s.replacesCurrent() {
		return nil
	}
	for i, item := range stored {
		if item.scopeID != s.scopeID || !item.authority {
			continue
		}
		// The latest that said what the lorebook was: an empty one has no rows.
		if (item.current || item.EntryCount == 0 && !item.revoked && len(s.item.Entries) == 0) && item.signature == s.signature && item.origins == origins {
			return &stored[i]
		}
		return nil
	}
	return nil
}

func (s *lorebookSnapshotSave) confirmCurrent(same *storedLorebook) error {
	s.current = true
	s.result.SnapshotID, s.result.LifecycleAction = same.SnapshotID, "current_projection_confirmed"
	s.result.PreviousCurrentCount = int64(same.EntryCount)
	_, err := s.tx.ExecContext(s.ctx, "UPDATE lorebook_reference_snapshots SET observed_at = ? WHERE snapshot_id = ?", s.observedAt, same.SnapshotID)
	return err
}

// dropRepeated deletes the snapshots the new one leaves without a use: the
// same lorebook seen before, and in its scope those that hold no entries.
func (s *lorebookSnapshotSave) dropRepeated(stored []storedLorebook) error {
	ids := []any{}
	for _, item := range stored {
		repeated := s.current && s.sameContent(item)
		empty := item.EntryCount == 0 && item.scopeID == s.scopeID && (!item.authority || s.current)
		if repeated || empty {
			ids = append(ids, item.SnapshotID)
		}
	}
	return deleteLorebookSnapshots(s.ctx, s.tx, ids)
}

// deleteLorebookSnapshots deletes them with their entries, which the database
// deletes along.
func deleteLorebookSnapshots(ctx context.Context, tx *sql.Tx, ids []any) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM lorebook_reference_snapshots WHERE snapshot_id IN "+placeholders(len(ids)), ids...)
	return err
}

// pastLorebooks parts the lorebooks of a session into the current one, which
// may be missing, and the earlier ones. The current one is that of the scope
// the host was last seen in.
func pastLorebooks(stored []storedLorebook) (current *storedLorebook, past []storedLorebook) {
	for i, item := range stored {
		if item.scopeID == stored[0].scopeID && item.current {
			current = &stored[i]
			break
		}
	}
	for _, item := range stored {
		if item.EntryCount > 0 && (current == nil || item.SnapshotID != current.SnapshotID) {
			past = append(past, item)
		}
	}
	return current, past
}

func (m *mariadbStore) ListLorebookReferencePast(ctx context.Context, chatSessionID string) ([]LorebookReferencePast, error) {
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	stored, err := listLorebookSnapshots(ctx, m.db, strings.TrimSpace(chatSessionID))
	if err != nil {
		return nil, err
	}
	current, past := pastLorebooks(stored)
	list := make([]LorebookReferencePast, len(past))
	if len(past) == 0 {
		return list, nil
	}
	now := []LorebookReferenceEntryObservation{}
	if current != nil {
		if now, err = readLorebookSnapshotEntries(ctx, m.db, current.SnapshotID); err != nil {
			return nil, err
		}
	}
	for i, item := range past {
		before, err := readLorebookSnapshotEntries(ctx, m.db, item.SnapshotID)
		if err != nil {
			return nil, err
		}
		list[i] = item.LorebookReferencePast
		list[i].Added, list[i].Changed, list[i].Removed = compareLorebooks(before, now)
	}
	return list, nil
}

// compareLorebooks counts what happened to the entries from one lorebook to
// another. An entry is the same one by its host id, else by its name and keys.
func compareLorebooks(before, after []LorebookReferenceEntryObservation) (added, changed, removed int) {
	left := map[string]int{}
	for _, entry := range before {
		left[lorebookEntryHash(entry)]++
	}
	name := func(entry LorebookReferenceEntryObservation) string {
		if entry.HostEntryID != "" {
			return "id\n" + entry.HostEntryID
		}
		return "name\n" + entry.Comment + "\n" + entry.Key
	}
	fresh := map[string]int{}
	for _, entry := range after {
		if hash := lorebookEntryHash(entry); left[hash] > 0 {
			left[hash]--
		} else {
			fresh[name(entry)]++
			added++
		}
	}
	for _, entry := range before {
		hash := lorebookEntryHash(entry)
		if left[hash] == 0 {
			continue
		}
		left[hash]--
		if key := name(entry); fresh[key] > 0 {
			fresh[key]--
			added--
			changed++
		} else {
			removed++
		}
	}
	return added, changed, removed
}

func (m *mariadbStore) GetLorebookReferencePastEntries(ctx context.Context, chatSessionID, snapshotID string) ([]LorebookReferenceEntryObservation, error) {
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	var found int
	if err := m.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM lorebook_reference_snapshots AS snapshot
		JOIN lorebook_reference_scopes AS scope ON scope.scope_id = snapshot.scope_id
		WHERE snapshot.snapshot_id = ? AND scope.chat_session_id = ?
	`, strings.TrimSpace(snapshotID), strings.TrimSpace(chatSessionID)).Scan(&found); err != nil {
		return nil, err
	}
	if found == 0 {
		return nil, ErrNotFound
	}
	return readLorebookSnapshotEntries(ctx, m.db, strings.TrimSpace(snapshotID))
}

func (m *mariadbStore) DeleteLorebookReferencePast(ctx context.Context, chatSessionID, snapshotID string) (int, error) {
	if err := m.ensureDB(); err != nil {
		return 0, err
	}
	chatSessionID, snapshotID = strings.TrimSpace(chatSessionID), strings.TrimSpace(snapshotID)
	if chatSessionID == "" {
		return 0, ErrInvalidLorebookReference
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err := lockLorebookReferenceSession(ctx, tx, chatSessionID); err != nil {
		return 0, err
	}
	stored, err := listLorebookSnapshots(ctx, tx, chatSessionID)
	if err != nil {
		return 0, err
	}
	current, past := pastLorebooks(stored)
	if snapshotID != "" && current != nil && current.SnapshotID == snapshotID {
		return 0, ErrLorebookReferenceInUse
	}
	ids := []any{}
	for _, item := range past {
		if snapshotID == "" || item.SnapshotID == snapshotID {
			ids = append(ids, item.SnapshotID)
		}
	}
	if snapshotID != "" && len(ids) == 0 {
		return 0, ErrNotFound
	}
	if err := deleteLorebookSnapshots(ctx, tx, ids); err != nil {
		return 0, err
	}
	return len(ids), tx.Commit()
}

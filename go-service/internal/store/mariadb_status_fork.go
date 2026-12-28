package store

import (
	"context"
	"slices"
	"strings"
)

// evidenceSourceRevisionSQL matches a row's evidence to the source revision it
// names. JSON text compares as binary, which cannot use the index on
// source_revision, so every row read all of the session's revisions. The
// first condition finds the revision by that index; the second is the exact
// comparison.
func evidenceSourceRevisionSQL(alias, revisionAlias string) string {
	named := "JSON_UNQUOTE(JSON_EXTRACT(" + alias + ".evidence_json, '$.source_revision'))"
	return revisionAlias + ".chat_session_id = " + alias + ".chat_session_id" +
		" AND " + revisionAlias + ".source_revision = CONVERT(" + named + " USING utf8mb4) COLLATE utf8mb4_unicode_ci" +
		" AND " + revisionAlias + ".source_revision = " + named +
		" AND " + revisionAlias + ".lifecycle_state = 'active'"
}

// latestStatusProjectionSQL lists the last projected event of every status
// value in one session (its only argument), with that event's action. It
// reads the session's events once; comparing each event with every other one
// took a minute per edited turn in a long session. More conditions on an event
// may follow; their arguments come after the session's.
func latestStatusProjectionSQL(conditions ...string) string {
	more := ""
	for _, condition := range conditions {
		more += "\n\t\t\t  AND " + condition
	}
	return `
		SELECT ranked.id, ranked.projection_action
		FROM (
			SELECT event.id,
			       JSON_UNQUOTE(JSON_EXTRACT(event.evidence_json, '$.projection_action')) AS projection_action,
			       ROW_NUMBER() OVER (
			         PARTITION BY event.status_key, event.owner_scope, event.owner_id
			         ORDER BY ` + statusObservationTurnSQL("event") + ` DESC, event.id DESC
			       ) AS recency
			FROM status_change_events event
			LEFT JOIN memory_source_revisions source_revision
			  ON ` + evidenceSourceRevisionSQL("event", "source_revision") + `
			WHERE event.chat_session_id = ?
			  AND ` + statusProjectionSourceSQL("event", "source_revision") + `
			  AND JSON_UNQUOTE(JSON_EXTRACT(event.evidence_json, '$.current_projection')) = 'true'` + more + `
		) ranked
		WHERE ranked.recency = 1`
}

// restoreStatusCurrentValuesSQL writes each status value from its last event,
// unless that event removed it.
func restoreStatusCurrentValuesSQL() string {
	return `
		INSERT INTO status_current_values (
			chat_session_id, registry_id, status_key, owner_scope, owner_id,
			owner_label, value_kind, value_json, evidence_json, source_turn,
			write_state, created_at, updated_at
		)
		SELECT event.chat_session_id, event.registry_id, event.status_key,
		       event.owner_scope, event.owner_id,
		       COALESCE(NULLIF(JSON_UNQUOTE(JSON_EXTRACT(event.new_value_json, '$.subject_label')), ''), registry.label),
		       registry.value_kind, event.new_value_json, event.evidence_json,
		       event.source_turn, 'current', event.created_at, CURRENT_TIMESTAMP(3)
		FROM (` + latestStatusProjectionSQL() + `
		) latest
		JOIN status_change_events event ON event.id = latest.id
		JOIN status_schema_registry registry ON registry.id = event.registry_id
		WHERE event.new_value_json IS NOT NULL
		  AND COALESCE(latest.projection_action, '') <> 'remove'
		ORDER BY event.id
		ON DUPLICATE KEY UPDATE
			owner_label = VALUES(owner_label), value_kind = VALUES(value_kind),
			value_json = VALUES(value_json), evidence_json = VALUES(evidence_json),
			source_turn = VALUES(source_turn), write_state = 'current',
			updated_at = CURRENT_TIMESTAMP(3)`
}

// deleteRemovedStatusCurrentValuesSQL drops the values whose last event
// removed them.
func deleteRemovedStatusCurrentValuesSQL() string {
	return `
		DELETE current_value FROM status_current_values current_value
		JOIN status_change_events event
		  ON event.chat_session_id = current_value.chat_session_id
		 AND event.status_key = current_value.status_key
		 AND event.owner_scope = current_value.owner_scope
		 AND event.owner_id = current_value.owner_id
		JOIN (` + latestStatusProjectionSQL() + `
		) latest ON latest.id = event.id
		WHERE latest.projection_action = 'remove'`
}

// narrativePendingSnapshotsSQL lists the pending threads that the current
// narrative states carry, then those of the states removed last. Its two
// arguments are both the session.
func narrativePendingSnapshotsSQL() string {
	return `
		SELECT current_value.value_json, 0 AS removed, current_value.id AS row_id
		FROM status_current_values current_value
		LEFT JOIN memory_source_revisions source_revision
		  ON ` + evidenceSourceRevisionSQL("current_value", "source_revision") + `
		WHERE current_value.chat_session_id = ?
		  AND ` + statusProjectionSourceSQL("current_value", "source_revision") + `
		  AND current_value.status_key = 'narrative_state'
		  AND current_value.write_state = 'current'
		  AND JSON_EXTRACT(current_value.value_json, '$.pending_thread') IS NOT NULL
		UNION ALL
		SELECT event.new_value_json, 1, event.id
		FROM (` + latestStatusProjectionSQL() + `
		) latest
		JOIN status_change_events event ON event.id = latest.id
		WHERE event.status_key = 'narrative_state'
		  AND latest.projection_action = 'remove'
		  AND JSON_EXTRACT(event.new_value_json, '$.pending_thread') IS NOT NULL
		ORDER BY removed, row_id`
}

// StatusCurrentValueBatchSaver saves many current values with a few statements
// instead of one each. The rows are the same as SaveStatusCurrentValue writes.
type StatusCurrentValueBatchSaver interface {
	SaveStatusCurrentValues(ctx context.Context, values []StatusCurrentValue) error
}

const statusCurrentValueRowBatch = 100

func (m *mariadbStore) SaveStatusCurrentValues(ctx context.Context, values []StatusCurrentValue) error {
	if err := m.ensureDB(); err != nil {
		return err
	}
	for rows := range slices.Chunk(values, statusCurrentValueRowBatch) {
		args := make([]any, 0, len(rows)*12)
		for _, value := range rows {
			args = append(args, value.ChatSessionID, value.RegistryID, value.StatusKey, value.OwnerScope, value.OwnerID,
				nullableString(value.OwnerLabel), value.ValueKind, value.ValueJSON, value.EvidenceJSON, value.SourceTurn,
				firstNonEmptyString(value.WriteState, "current"), nonZeroTime(value.CreatedAt))
		}
		if _, err := m.db.ExecContext(ctx, saveStatusCurrentValuesSQL(len(rows)), args...); err != nil {
			return err
		}
	}
	return nil
}

func saveStatusCurrentValuesSQL(rows int) string {
	return `
		INSERT INTO status_current_values (
			chat_session_id, registry_id, status_key, owner_scope, owner_id, owner_label,
			value_kind, value_json, evidence_json, source_turn, write_state, created_at
		) VALUES ` + strings.TrimSuffix(strings.Repeat("(?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, 0), ?, ?), ", rows), ", ") + `
		ON DUPLICATE KEY UPDATE
			id = LAST_INSERT_ID(id),
			status_key = VALUES(status_key),
			owner_label = VALUES(owner_label),
			value_kind = VALUES(value_kind),
			value_json = VALUES(value_json),
			evidence_json = VALUES(evidence_json),
			source_turn = VALUES(source_turn),
			write_state = VALUES(write_state),
			updated_at = CURRENT_TIMESTAMP(3)
	`
}

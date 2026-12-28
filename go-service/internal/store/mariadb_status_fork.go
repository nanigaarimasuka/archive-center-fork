package store

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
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

// latestStatusEvents holds the ids, in order, of the last event of every
// status value of a session: those that say what the value is, and those that
// removed it.
type latestStatusEvents struct{ kept, removed []int64 }

func readLatestStatusEventsTx(ctx context.Context, tx *sql.Tx, chatSessionID string) (latestStatusEvents, error) {
	var latest latestStatusEvents
	rows, err := tx.QueryContext(ctx, `
		SELECT latest.id, COALESCE(latest.projection_action = 'remove', 0)
		FROM (`+latestStatusProjectionSQL()+`
		) latest
		ORDER BY latest.id`, chatSessionID)
	if err != nil {
		return latest, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var removed bool
		if err := rows.Scan(&id, &removed); err != nil {
			return latest, err
		}
		if removed {
			latest.removed = append(latest.removed, id)
		} else {
			latest.kept = append(latest.kept, id)
		}
	}
	return latest, rows.Err()
}

// idListSQL writes ids into a statement. They are numbers read from the
// database, and one statement can name more of them than it may have arguments.
func idListSQL(ids []int64) string {
	if len(ids) == 0 {
		return "(NULL)"
	}
	list := make([]byte, 0, len(ids)*8)
	for _, id := range ids {
		list = strconv.AppendInt(append(list, ','), id, 10)
	}
	return "(" + string(list[1:]) + ")"
}

// restoreStatusCurrentValuesSQL writes each status value from its last event.
// One statement writes them all, so that they carry one time.
func restoreStatusCurrentValuesSQL(kept []int64) string {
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
		FROM status_change_events event
		JOIN status_schema_registry registry ON registry.id = event.registry_id
		WHERE event.id IN ` + idListSQL(kept) + `
		  AND event.new_value_json IS NOT NULL
		ORDER BY event.id
		ON DUPLICATE KEY UPDATE
			owner_label = VALUES(owner_label), value_kind = VALUES(value_kind),
			value_json = VALUES(value_json), evidence_json = VALUES(evidence_json),
			source_turn = VALUES(source_turn), write_state = 'current',
			updated_at = CURRENT_TIMESTAMP(3)`
}

// deleteRemovedStatusCurrentValuesSQL drops the values whose last event
// removed them.
func deleteRemovedStatusCurrentValuesSQL(removed []int64) string {
	return `
		DELETE current_value FROM status_current_values current_value
		JOIN status_change_events event
		  ON event.chat_session_id = current_value.chat_session_id
		 AND event.status_key = current_value.status_key
		 AND event.owner_scope = current_value.owner_scope
		 AND event.owner_id = current_value.owner_id
		WHERE event.id IN ` + idListSQL(removed)
}

// narrativePendingSnapshotsSQL lists the pending threads that the current
// narrative states carry, then those of the states removed last. Its argument
// is the session.
func narrativePendingSnapshotsSQL(removed []int64) string {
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
		FROM status_change_events event
		WHERE event.id IN ` + idListSQL(removed) + `
		  AND event.status_key = 'narrative_state'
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

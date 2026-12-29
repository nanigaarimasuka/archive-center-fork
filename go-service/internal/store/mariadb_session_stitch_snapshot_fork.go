package store

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

// sessionStitchSnapshot joins the rows of several chats, in their order, into
// those of one session: the turns of each follow the turns before it, and of
// rows that hold a current value only the latest stays. currentImportedThrough
// is the last turn that the last chat got from an earlier join.
func sessionStitchSnapshot(ids []string, snapshots []map[string][]sessionMigrationRow, current string, rebuild func(string, string) string, currentImportedThrough ...int) (map[string][]sessionMigrationRow, []SessionStitchSegment, error) {
	out := sessionStitchRows{rows: map[string][]sessionMigrationRow{}, aliases: map[string]map[string]string{}}
	segments := []SessionStitchSegment{}
	offset := 0
	for i, rows := range snapshots {
		source := &sessionStitchSource{id: ids[i], current: current, rows: rows, later: i > 0}
		if source.later && source.hasGreeting() {
			offset++
		}
		source.offset = offset
		lastTurn := source.lastTurn()
		segments = append(segments, SessionStitchSegment{SessionID: ids[i], Ordinal: i + 1, Offset: offset, ThroughTurn: offset + lastTurn})
		if err := source.projectMemories(rebuild); err != nil {
			return nil, nil, err
		}
		source.renameLogicalTurns(func(turn int) bool {
			return i < len(snapshots)-1 || len(currentImportedThrough) > 0 && turn <= currentImportedThrough[0]
		})
		if err := source.appendTo(out.rows); err != nil {
			return nil, nil, err
		}
		offset += lastTurn
	}
	out.keepLatestValues()
	// The migration owner regenerates reference coverage rather than copying it.
	for _, row := range out.rows["memory_source_revisions"] {
		if err := sessionStitchRehashResult(row); err != nil {
			return nil, nil, err
		}
	}
	return out.rows, segments, nil
}

// sessionStitchSource is one of the joined chats.
type sessionStitchSource struct {
	id, current string // its session, and the one it becomes a part of
	rows        map[string][]sessionMigrationRow
	later       bool // not the first
	offset      int  // added to its turns
	// logicalTurns are the new ids of its logical turns.
	logicalTurns map[string]string
}

func sessionStitchText(text string) sessionMigrationCell {
	return sessionMigrationCell{Valid: true, Text: text}
}

func (source *sessionStitchSource) hasGreeting() bool {
	return slices.ContainsFunc(source.rows["chat_logs"], func(row sessionMigrationRow) bool {
		return sessionMigrationCellInt(row.Values["turn_index"]) == 0
	})
}

func (source *sessionStitchSource) lastTurn() int {
	last := 0
	for table, rows := range source.rows {
		plan, _ := SessionMigrationExecutionPlanFor(table)
		for _, column := range plan.Columns {
			if !sessionStitchTurnColumn(column) {
				continue
			}
			for _, row := range rows {
				last = max(last, sessionMigrationCellInt(row.Values[column]))
			}
		}
	}
	return last
}

// projectMemories replaces the outbox by one completed operation for each
// memory with a public text. Decisions of an old copy are retained, without
// repairing originals; a memory without one gets its text from rebuild.
func (source *sessionStitchSource) projectMemories(rebuild func(string, string) string) error {
	revisions := source.rows["memory_source_revisions"]
	operations, err := sessionMigrationMemoryProjectionOperations(source.rows["memory_vector_outbox"], revisions, source.id)
	if err != nil {
		return err
	}
	active := sessionMigrationActiveSourceRevisions(revisions)
	byTurn := map[int]sessionMigrationRow{}
	for _, row := range revisions {
		if _, ok := active[row.Values["source_revision"].Text]; ok {
			byTurn[sessionMigrationCellInt(row.Values["turn_index"])] = row
		}
	}
	var outbox []sessionMigrationRow
	for _, memory := range source.rows["memories"] {
		operation, known := operations["memory:"+source.id+":"+memory.Values["id"].Text]
		if !known {
			revision, ok := byTurn[sessionMigrationCellInt(memory.Values["turn_index"])]
			if !ok || rebuild == nil {
				continue
			}
			if err := sessionMigrationValidateAdmissionResult(revision); err != nil {
				return err
			}
			operation = sessionMigrationMemoryProjectionOperation{
				Operation: "upsert", SourceRevision: revision.Values["source_revision"].Text,
				DocumentText: rebuild(revision.Values["derived_result_json"].Text, memory.Values["evidence"].Text),
			}
			if strings.TrimSpace(operation.DocumentText) == "" {
				operation.Operation = "delete"
			}
		}
		outbox = append(outbox, source.outboxRow(memory.Values["id"].Text, operation))
	}
	source.rows["memory_vector_outbox"] = outbox
	return nil
}

func (source *sessionStitchSource) outboxRow(memoryID string, operation sessionMigrationMemoryProjectionOperation) sessionMigrationRow {
	documentID := "memory:" + source.current + ":" + memoryID
	document, _ := json.Marshal(map[string]any{
		"ID": documentID, "Tier": "memory", "ChatSessionID": source.current,
		"SourceTable": "memories", "SourceRowID": memoryID, "SchemaVersion": "memory.v2", "DocumentText": operation.DocumentText,
		"Metadata": memoryVectorVerificationMetadata(operation.SourceRevision, MemorySourceRevisionContract, MemoryPublicProjectionIndex, operation.DocumentText),
	})
	return sessionMigrationRow{Values: map[string]sessionMigrationCell{
		"id":               sessionStitchText(memoryID),
		"contract_version": sessionStitchText(MemoryVectorOutboxContract),
		"document_id":      sessionStitchText(documentID),
		"document_json":    sessionStitchText(string(document)),
		"operation":        sessionStitchText(operation.Operation),
		"source_revision":  sessionStitchText(operation.SourceRevision),
		"status":           sessionStitchText("completed"),
	}}
}

// renameLogicalTurns gives new ids to the logical turns that are not the
// current chat's own.
func (source *sessionStitchSource) renameLogicalTurns(imported func(turn int) bool) {
	source.logicalTurns = map[string]string{}
	for _, row := range source.rows["memory_source_revisions"] {
		if id := row.Values["logical_turn_id"].Text; id != "" && imported(sessionMigrationCellInt(row.Values["turn_index"])) {
			source.logicalTurns[id] = "stitch-" + sessionMigrationStringHash(source.id, id)
		}
	}
}

// appendTo adds the chat's rows with their new turns, ids and session.
func (source *sessionStitchSource) appendTo(out map[string][]sessionMigrationRow) error {
	for _, entry := range SessionMigrationManifest() {
		for _, original := range source.rows[entry.Table] {
			row, err := source.moved(entry, original)
			if err != nil {
				return err
			}
			out[entry.Table] = append(out[entry.Table], row)
		}
	}
	return nil
}

func (source *sessionStitchSource) moved(entry SessionMigrationManifestEntry, original sessionMigrationRow) (sessionMigrationRow, error) {
	if entry.Table == "memory_source_revisions" {
		if err := sessionMigrationValidateAdmissionResult(original); err != nil {
			return sessionMigrationRow{}, err
		}
	}
	row := sessionMigrationRow{Values: make(map[string]sessionMigrationCell, len(original.Values))}
	for column, cell := range original.Values {
		row.Values[column] = source.movedCell(column, cell)
	}
	if entry.Direct {
		row.Values[entry.SessionColumn] = sessionStitchText(source.current)
	}
	switch entry.Table {
	case "memory_vector_outbox":
		id := row.Values["document_id"]
		id.Text = strings.Replace(id.Text, "memory:"+source.id+":", "memory:"+source.current+":", 1)
		row.Values["document_id"] = id
	case "memory_source_revisions":
		if err := sessionStitchRehashResult(row); err != nil {
			return sessionMigrationRow{}, err
		}
	case "chat_logs":
		// A later chat's greeting is still source text, at its own boundary.
		if source.later && sessionMigrationCellInt(row.Values["turn_index"]) == 0 {
			row.Values["turn_index"] = sessionStitchText(strconv.Itoa(source.offset))
		}
	}
	return row, nil
}

func (source *sessionStitchSource) movedCell(column string, cell sessionMigrationCell) sessionMigrationCell {
	if cell.Valid {
		switch {
		// Only relations have these two, which may name a turn yet to come.
		case sessionStitchTurnColumn(column), column == "valid_from", column == "valid_to":
			if turn, err := strconv.Atoi(cell.Text); err == nil && turn > 0 {
				cell.Text = strconv.Itoa(turn + source.offset)
			}
		case strings.HasSuffix(column, "_json") && column != "critic_input_snapshot_json":
			cell.Text = sessionStitchJSON(cell.Text, source.offset, source.logicalTurns)
		case column == "idempotency_key" && cell.Text != "":
			cell.Text = sessionMigrationStringHash(source.id, cell.Text)
		}
	}
	if column == "logical_turn_id" || column == "source_logical_turn_id" {
		if renamed, ok := source.logicalTurns[cell.Text]; ok {
			cell.Text = renamed
		}
	}
	return cell
}

// sessionStitchRehashResult updates the hash of a revision's stored result,
// which covers the ids and turns in it.
func sessionStitchRehashResult(row sessionMigrationRow) error {
	hash, err := sessionMigrationRemappedAdmissionResult(row)
	if err == nil && hash != "" {
		row.Values["derived_result_hash"] = sessionStitchText(hash)
	}
	return err
}

// sessionStitchRows are the joined rows by table.
type sessionStitchRows struct {
	rows map[string][]sessionMigrationRow
	// aliases tell, by table, which row stands for a row now.
	aliases map[string]map[string]string
}

// keepLatestValues keeps the latest row of the tables that hold current values
// or unique configuration, not event history: later chats replace the same
// named slot, histories remain.
func (out *sessionStitchRows) keepLatestValues() {
	out.keepLatest("guidance_plan_states")
	out.keepLatest("session_active_scopes")
	out.keepLatest("lorebook_reference_session_locks")
	out.keepLatest("persona_capsule_attachments", "capsule_id")
	out.keepLatest("status_schema_registry", "schema_name", "status_key", "owner_scope")
	out.keepLatest("session_reference_bindings", "work_id", "continuity_id")
	out.keepLatest("entities", "entity_type", "name")
	out.keepLatest("trust_states", "target_type", "target_name")
	out.keepLatest("world_rules", "scope", "scope_name", "category", "key")
	out.keepLatest("pending_threads", "thread_key")
	out.keepLatest("storylines", "name")
	// Stable identities remain separate: matching display names are not identity evidence.
	out.followAliases()
	out.rows["session_fork_lineage"] = nil // Continuation order is recorded in the operation, not as a branch.
	out.keepLatest("status_current_values", "registry_id", "owner_scope", "owner_id")
	out.keepLatest("entity_identity_links", "source_entity_id", "target_entity_id", "link_kind")
	out.followAliases()
	// Latest settings for a shared work own its indirect runtime rows.
	out.keepLatest("session_reference_runtime", "binding_id")
	out.keepLatest("session_reference_coverage_snapshots", "binding_id")
}

// keepLatest keeps the last of the rows with the same values in the columns.
func (out *sessionStitchRows) keepLatest(table string, columns ...string) {
	plan, _ := SessionMigrationExecutionPlanFor(table)
	if len(plan.PrimaryKey) != 1 {
		return
	}
	primaryKey, rows := plan.PrimaryKey[0], out.rows[table]
	last := map[string]int{}
	keys := make([]string, len(rows))
	for i, row := range rows {
		values := make([]string, len(columns))
		for c, column := range columns {
			values[c] = row.Values[column].Text
		}
		keys[i] = strings.Join(values, "\x1f")
		last[keys[i]] = i
	}
	kept, aliases := []sessionMigrationRow{}, map[string]string{}
	for i, row := range rows {
		winner := last[keys[i]]
		aliases[row.Values[primaryKey].Text] = rows[winner].Values[primaryKey].Text
		if winner == i {
			kept = append(kept, row)
		}
	}
	out.rows[table], out.aliases[table] = kept, aliases
}

// followAliases points the rows that refer to a replaced row to its successor.
func (out *sessionStitchRows) followAliases() {
	for table, rows := range out.rows {
		plan, _ := SessionMigrationExecutionPlanFor(table)
		for _, row := range rows {
			for _, key := range plan.ForeignKeys {
				cell := row.Values[key.Column]
				if next, ok := out.aliases[key.ReferenceTable][cell.Text]; ok {
					cell.Text = next
					row.Values[key.Column] = cell
				}
			}
			if plan.ParentColumn != "" {
				if next, ok := out.aliases["session_reference_bindings"][row.Values[plan.ParentColumn].Text]; ok {
					row.Values[plan.ParentColumn] = sessionStitchText(next)
				}
			}
		}
	}
}

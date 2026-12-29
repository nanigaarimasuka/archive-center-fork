package store

import (
	"context"
	"strings"
)

// A page of a long list needs the text of its own rows only. Callers list the
// rows once without their text to filter and sort them, then list the rows of
// the page. Both go through the usual list functions, so the same rows match.
// A store that ignores these options returns every row in full, which gives
// the same page.

const memoryColumns = `id, chat_session_id, turn_index, summary_json, embedding, embedding_model,
			importance, emotional_boost, evidence, emotional_intensity,
			narrative_significance, place_wing, place_room, created_at`

const evidenceColumns = `id, chat_session_id, evidence_kind, evidence_text, source_turn_start, source_turn_end,
			turn_anchor, source_message_ids_json, source_hash, archive_state, capture_stage,
			capture_verification, committed_gate, lineage_json, repair_needed, tombstoned,
			superseded_by_id, created_at`

const kgTripleColumns = `id, chat_session_id, subject, predicate, object, valid_from, valid_to, source_turn, created_at`

const episodeColumns = `id, chat_session_id, from_turn, to_turn, summary_text, key_entities, key_events,
			open_loops_json, relationship_changes_json, embedding_vector, embedding_model, created_at`

var (
	memoryLongColumns   = []string{"summary_json", "embedding", "evidence"}
	evidenceLongColumns = []string{"evidence_text", "source_message_ids_json", "lineage_json"}
	kgTripleLongColumns = []string{"subject", "predicate", "object"}
	episodeLongColumns  = []string{"summary_text", "key_entities", "key_events", "open_loops_json", "relationship_changes_json", "embedding_vector"}
)

type rowSelectionContextKey struct{}

type rowSelection struct {
	outline     bool
	noEmbedding bool
	// embeddingMark reads only the first character of an embedding.
	embeddingMark bool
	noReplies     bool
	ids           []int64
	auditTarget   *auditTarget
	// auditDetails names the event types whose details are read; nil reads all.
	auditDetails []string
}

type auditTarget struct {
	kind string
	id   int64
}

// WithoutEmbeddings makes the memory lists under ctx leave out the stored
// embedding. It is by far the largest column, some 50 KB a row, and only
// vector work reads it.
func WithoutEmbeddings(ctx context.Context) context.Context {
	return context.WithValue(ctx, rowSelectionContextKey{}, rowSelection{noEmbedding: true})
}

// WithEmbeddingMark makes the memory lists under ctx return one character in
// place of a stored embedding, enough to tell which rows have one.
func WithEmbeddingMark(ctx context.Context) context.Context {
	return context.WithValue(ctx, rowSelectionContextKey{}, rowSelection{embeddingMark: true})
}

// WithRowOutline makes the lists of memories, evidence, relations, episodes,
// world rules, chat logs, sent inputs, source revisions and audit logs under
// ctx leave out their text. A single
// source revision read under ctx keeps its derived result, which tells whether
// the turn was admitted, and leaves out the turn's text and the critic input.
func WithRowOutline(ctx context.Context) context.Context {
	return context.WithValue(ctx, rowSelectionContextKey{}, rowSelection{outline: true})
}

// WithoutAssistantReplies makes the chat log list under ctx skip the replies.
// The index on turn and role finds the rest without touching their text.
func WithoutAssistantReplies(ctx context.Context) context.Context {
	return context.WithValue(ctx, rowSelectionContextKey{}, rowSelection{noReplies: true})
}

// WithAuditTarget makes the audit log list under ctx return only the entries
// about one target, such as a turn.
func WithAuditTarget(ctx context.Context, kind string, id int64) context.Context {
	return context.WithValue(ctx, rowSelectionContextKey{}, rowSelection{auditTarget: &auditTarget{kind, id}})
}

// WithAuditDetailsOf makes the audit log list under ctx read the details of
// these event types only. Every row is still listed; the others' details, most
// of the table, stay empty.
func WithAuditDetailsOf(ctx context.Context, eventTypes ...string) context.Context {
	return context.WithValue(ctx, rowSelectionContextKey{}, rowSelection{auditDetails: eventTypes})
}

// WithRowIDs makes the same lists return only these rows.
func WithRowIDs(ctx context.Context, ids []int64) context.Context {
	return context.WithValue(ctx, rowSelectionContextKey{}, rowSelection{ids: ids})
}

func rowSelectionFromContext(ctx context.Context) rowSelection {
	selection, _ := ctx.Value(rowSelectionContextKey{}).(rowSelection)
	return selection
}

// columns returns the select list with the long columns emptied in an outline.
func (s rowSelection) columns(list string, long ...string) string {
	replacement := " ''"
	if s.noEmbedding || s.embeddingMark {
		long = []string{"embedding"}
		if s.embeddingMark {
			replacement = " LEFT(LTRIM(embedding), 1)"
		}
	} else if !s.outline {
		return list
	}
	names := strings.Split(list, ",")
	for i, name := range names {
		for _, column := range long {
			if strings.TrimSpace(name) == column {
				names[i] = replacement
			}
		}
	}
	return strings.Join(names, ",")
}

// auditDetailsColumn returns the select expression for an audit row's details
// and its arguments, which come before those of the conditions.
func (s rowSelection) auditDetailsColumn() (string, []any) {
	if s.outline {
		return "''", nil
	}
	if len(s.auditDetails) == 0 {
		return "details_json", nil
	}
	args := make([]any, 0, len(s.auditDetails))
	for _, eventType := range s.auditDetails {
		args = append(args, eventType)
	}
	return "IF(event_type IN (?" + strings.Repeat(", ?", len(args)-1) + "), details_json, '')", args
}

// where returns the condition on the rows, if any, and the arguments with
// its own added. It must be the last condition of the query.
func (s rowSelection) where(args []any) (string, []any) {
	if s.noReplies {
		return " AND role <> 'assistant'", args
	}
	if s.auditTarget != nil {
		return " AND target_type = ? AND target_id = ?", append(args, s.auditTarget.kind, s.auditTarget.id)
	}
	if s.ids == nil {
		return "", args
	}
	if len(s.ids) == 0 {
		return " AND FALSE", args
	}
	for _, id := range s.ids {
		args = append(args, id)
	}
	return " AND id IN (?" + strings.Repeat(",?", len(s.ids)-1) + ")", args
}

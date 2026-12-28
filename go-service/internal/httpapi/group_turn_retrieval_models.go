package httpapi

import (
	"fmt"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func buildUnifiedRetrievalDocuments(
	sid string,
	memories []store.Memory,
	evidence []store.DirectEvidence,
	kgTriples []store.KGTriple,
	episodeSums []store.EpisodeSummary,
	resumePack *store.ResumePack,
	chatLogs []store.ChatLog,
) []map[string]any {
	docs := []map[string]any{}
	for _, m := range memories {
		text := strings.Join(strings.Fields(q1FirstNonEmptyString(m.SummaryJSON, m.PlaceRoom, m.PlaceWing)), " ")
		docs = append(docs, retrievalDocumentQ1("memory", "memory", "memory_summary", m.ID, fmt.Sprintf("%d", m.ID), sid, m.TurnIndex, m.TurnIndex, m.TurnIndex, fmt.Sprintf("Memory #%d", m.ID), text, m.CreatedAt, map[string]any{
			"importance": m.Importance,
			"place_wing": m.PlaceWing,
			"place_room": m.PlaceRoom,
		}))
	}
	for _, e := range evidence {
		text := strings.Join(strings.Fields(e.EvidenceText), " ")
		docs = append(docs, retrievalDocumentQ1("evidence", "direct_evidence", "evidence_verbatim", e.ID, fmt.Sprintf("%d", e.ID), sid, e.TurnAnchor, e.TurnAnchor, e.TurnAnchor, fmt.Sprintf("Evidence #%d", e.ID), text, e.CreatedAt, map[string]any{
			"evidence_kind":        e.EvidenceKind,
			"capture_verification": e.CaptureVerification,
			"source_turn_start":    e.SourceTurnStart,
			"source_turn_end":      e.SourceTurnEnd,
		}))
	}
	for _, cl := range chatLogs {
		content := strings.Join(strings.Fields(cl.Content), " ")
		docs = append(docs, retrievalDocumentQ1("chat_log", "chat_log_fallback", "legacy_keyword_fallback", cl.ID, fmt.Sprintf("%d", cl.ID), sid, cl.TurnIndex, cl.TurnIndex, cl.TurnIndex, fmt.Sprintf("ChatLog #%d", cl.ID), content, cl.CreatedAt, map[string]any{
			"role":       cl.Role,
			"turn_index": cl.TurnIndex,
		}))
	}
	for _, k := range kgTriples {
		text := fmt.Sprintf("%s %s %s", k.Subject, k.Predicate, k.Object)
		docs = append(docs, retrievalDocumentQ1("kg_triple", "kg_triple", "kg_triple", k.ID, fmt.Sprintf("%d", k.ID), sid, 0, 0, 0, fmt.Sprintf("KG #%d", k.ID), text, k.CreatedAt, map[string]any{
			"subject":   k.Subject,
			"predicate": k.Predicate,
			"object":    k.Object,
		}))
	}
	for _, es := range episodeSums {
		summary := strings.Join(strings.Fields(q1FirstNonEmptyString(es.SummaryText, fmt.Sprintf("Episode %d-%d", es.FromTurn, es.ToTurn))), " ")
		if anchors := episodeDenseAnchorPreview(es, summary, 420); anchors != "" {
			summary = strings.Join(strings.Fields(summary+" "+anchors), " ")
		}
		meta := map[string]any{
			"from_turn":                 es.FromTurn,
			"to_turn":                   es.ToTurn,
			"key_events":                es.KeyEvents,
			"open_loops_json":           es.OpenLoopsJSON,
			"relationship_changes_json": es.RelationshipChangesJSON,
		}
		for k, v := range denseSummarySurfaceFields("episode", es.ID, es.FromTurn, es.ToTurn, es.SummaryText, episodeDenseStructuredPayload(es), episodeDensePriorityScores(es), evidence) {
			meta[k] = v
		}
		docs = append(docs, retrievalDocumentQ1("episode", "episode", "episode_summary", es.ID, fmt.Sprintf("%d", es.ID), sid, es.FromTurn, es.ToTurn, es.FromTurn, fmt.Sprintf("Episode #%d", es.ID), summary, es.CreatedAt, meta))
	}
	if resumePack != nil && resumePack.Chapter != nil {
		ch := resumePack.Chapter
		text := strings.Join(strings.Fields(q1FirstNonEmptyString(ch.SummaryText, ch.ResumeText, ch.ChapterTitle)), " ")
		meta := map[string]any{
			"chapter_index": ch.ChapterIndex,
			"chapter_title": ch.ChapterTitle,
		}
		for k, v := range denseSummarySurfaceFields("chapter", ch.ID, ch.FromTurn, ch.ToTurn, q1FirstNonEmptyString(ch.ResumeText, ch.SummaryText, ch.ChapterTitle), chapterDenseStructuredPayload(*ch), chapterDensePriorityScores(*ch), evidence) {
			meta[k] = v
		}
		docs = append(docs, retrievalDocumentQ1("chapter", "chapter", "chapter_summary", ch.ID, fmt.Sprintf("%d", ch.ID), sid, ch.FromTurn, ch.ToTurn, ch.FromTurn, fmt.Sprintf("Chapter #%d", ch.ID), text, *ch.CreatedAt, meta))
	}
	if resumePack != nil && resumePack.Arc != nil {
		arc := resumePack.Arc
		text := strings.Join(strings.Fields(q1FirstNonEmptyString(arc.ArcResumeText, arc.CoreConflict, arc.ArcName)), " ")
		meta := map[string]any{
			"arc_index":  arc.ArcIndex,
			"arc_name":   arc.ArcName,
			"arc_status": arc.ArcStatus,
		}
		for k, v := range denseSummarySurfaceFields("arc", arc.ID, arc.FromTurn, arc.ToTurn, q1FirstNonEmptyString(arc.ArcResumeText, arc.CoreConflict, arc.ArcName), arcDenseStructuredPayload(*arc), nil, evidence) {
			meta[k] = v
		}
		docs = append(docs, retrievalDocumentQ1("arc", "arc", "arc_summary", arc.ID, fmt.Sprintf("%d", arc.ID), sid, arc.FromTurn, arc.ToTurn, arc.FromTurn, fmt.Sprintf("Arc #%d", arc.ID), text, *arc.CreatedAt, meta))
	}
	if resumePack != nil && resumePack.Saga != nil {
		saga := resumePack.Saga
		text := strings.Join(strings.Fields(q1FirstNonEmptyString(saga.ResumePackText, saga.SagaSummary, saga.EraLabel)), " ")
		meta := map[string]any{
			"era_label": saga.EraLabel,
		}
		for k, v := range denseSummarySurfaceFields("saga", saga.ID, saga.FromTurn, saga.ToTurn, q1FirstNonEmptyString(saga.ResumePackText, saga.SagaSummary, saga.EraLabel), sagaDenseStructuredPayload(*saga), nil, evidence) {
			meta[k] = v
		}
		docs = append(docs, retrievalDocumentQ1("saga", "saga", "saga_summary", saga.ID, fmt.Sprintf("%d", saga.ID), sid, saga.FromTurn, saga.ToTurn, saga.FromTurn, fmt.Sprintf("Saga #%d", saga.ID), text, *saga.CreatedAt, meta))
	}
	return docs
}

func retrievalDocumentQ1(sourceType, sourceSubtype, sourceTable string, id int64, sourceRowID, sid string, fromTurn, toTurn, turnIndex int, title, text string, createdAt time.Time, meta map[string]any) map[string]any {
	doc := map[string]any{
		"document_id":     fmt.Sprintf("%s:%d", sourceType, id),
		"tier":            sourceType,
		"source_type":     sourceType,
		"source_subtype":  sourceSubtype,
		"source_row_id":   sourceRowID,
		"source_table":    sourceTable,
		"chat_session_id": sid,
		"from_turn":       fromTurn,
		"to_turn":         toTurn,
		"turn_index":      turnIndex,
		"title":           title,
		"text":            text,
		"similarity":      nil,
		"created_at":      createdAt,
		"query_matched":   false,
		"metadata":        meta,
	}
	return doc
}

func q3PacketBudgetPolicy() map[string]any {
	return map[string]any{
		"version":        "q3c.v1",
		"profile_source": "runtime_token_profile",
		"budget_mode":    "policy_only",
		"scene_share":    0.34,
		"callback_share": 0.22,
		"resume_share":   0.28,
		"canon_share":    0.16,
		"degrade_policy": "drop_low_score_then_shorten_text",
		"budget_transition": map[string]any{
			"version":          "p75a.v1",
			"from_mode":        "policy_only",
			"to_mode":          "enforced_shadow",
			"transition_ready": true,
			"reason":           "per_intent_shadow_budget_gate",
		},
		"budget_caps": map[string]any{
			"version":          "p76a.v1",
			"layer_cap":        12,
			"char_cap":         3000,
			"canon_hard_floor": 120,
			"per_intent_max":   3,
			"reason":           "layer_char_canon_hard_floor_applied",
		},
	}
}

func canonicalLayerEligibleForCurrentTruth(layer store.CanonicalStateLayer) bool {
	sourceType := strings.ToLower(strings.TrimSpace(layer.SourceStateType))
	for _, blocked := range []string{"pending", "rejected", "unverified", "stale", "repair_queue", "manual_review"} {
		if strings.Contains(sourceType, blocked) {
			return false
		}
	}
	if layer.Confidence > 0 && layer.Confidence < 0.7 {
		return false
	}
	return true
}

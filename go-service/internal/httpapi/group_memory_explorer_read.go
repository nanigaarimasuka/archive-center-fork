package httpapi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// Explorer read: Store-backed

func explorerHistoryScope(ctx context.Context, st store.Store, sessionID string, fromTurn, toTurn int) prepareTurnHistoryScope {
	scope := resolvePrepareTurnHistoryScope(ctx, st, sessionID, 0)
	filtered := make([]prepareTurnHistorySegment, 0, len(scope.Segments))
	for _, segment := range scope.Segments {
		filtered = appendPrepareTurnHistorySegment(filtered, segment.limited(fromTurn, toTurn))
	}
	scope.Segments = filtered
	return scope
}

// limited is the part of the segment between the two turns; as in the segment
// itself, an end of 0 is none.
func (segment prepareTurnHistorySegment) limited(fromTurn, toTurn int) prepareTurnHistorySegment {
	segment.FromTurn = max(segment.FromTurn, fromTurn)
	if toTurn > 0 {
		segment.ToTurn = min(cmp.Or(segment.ToTurn, toTurn), toTurn)
	}
	return segment
}

func explorerHistoryItem(item map[string]any, selectedSessionID, sourceSessionID string) map[string]any {
	selectedSessionID = strings.TrimSpace(selectedSessionID)
	sourceSessionID = strings.TrimSpace(sourceSessionID)
	inherited := selectedSessionID != "" && sourceSessionID != "" && sourceSessionID != selectedSessionID
	item["history_ownership"] = "current_branch"
	if inherited {
		item["history_ownership"] = "inherited"
	}
	item["inherited"] = inherited
	item["mutation_allowed"] = !inherited
	item["source_session_id"] = sourceSessionID
	return item
}

func listExplorerHistoryMemories(ctx context.Context, st store.Store, segments []prepareTurnHistorySegment) ([]store.Memory, error) {
	if reader, ok := st.(store.PrepareTurnRangeStore); ok {
		rows, err := listPrepareTurnHistoryMemories(ctx, reader, segments, nil)
		if !errors.Is(err, store.ErrNotEnabled) {
			return rows, err
		}
	}
	items := []store.Memory{}
	for _, segment := range segments {
		rows, err := st.ListMemories(ctx, segment.SessionID, 0, segment.ToTurn)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if prepareTurnHistorySegmentContains(segment, row.TurnIndex) {
				items = append(items, row)
			}
		}
	}
	return items, nil
}

func listExplorerHistoryEvidence(ctx context.Context, st store.Store, segments []prepareTurnHistorySegment) ([]store.DirectEvidence, error) {
	if reader, ok := st.(store.PrepareTurnRangeStore); ok {
		rows, err := listPrepareTurnHistoryEvidence(ctx, reader, segments, nil)
		if !errors.Is(err, store.ErrNotEnabled) {
			return rows, err
		}
	}
	items := []store.DirectEvidence{}
	for _, segment := range segments {
		rows, err := st.ListEvidence(ctx, segment.SessionID)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			turn := row.TurnAnchor
			if turn <= 0 {
				turn = row.SourceTurnEnd
			}
			if turn <= 0 {
				turn = row.SourceTurnStart
			}
			if prepareTurnHistorySegmentContains(segment, turn) {
				items = append(items, row)
			}
		}
	}
	return items, nil
}

func listExplorerHistoryKGTriples(ctx context.Context, st store.Store, segments []prepareTurnHistorySegment) ([]store.KGTriple, error) {
	if reader, ok := st.(store.PrepareTurnRangeStore); ok {
		rows, err := listPrepareTurnHistoryKGTriples(ctx, reader, segments)
		if !errors.Is(err, store.ErrNotEnabled) {
			return rows, err
		}
	}
	items := []store.KGTriple{}
	for _, segment := range segments {
		rows, err := st.ListKGTriples(ctx, segment.SessionID)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if prepareTurnHistorySegmentContains(segment, row.SourceTurn) {
				items = append(items, row)
			}
		}
	}
	return items, nil
}

func pythonTextPreview(value string, limit int) string {
	// Counts characters only up to the limit; most texts are far longer.
	count := 0
	for at := range value {
		if count == limit {
			return value[:at] + "..."
		}
		count++
	}
	return value
}

// explorerPage is the part of a list that is asked for.
func explorerPage(r *http.Request) (limit, offset int) {
	limit, _ = strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ = strconv.Atoi(r.URL.Query().Get("offset"))
	if limit <= 0 {
		limit = 30
	}
	return limit, max(offset, 0)
}

func pageRows[T any](rows []T, limit, offset int) []T {
	start := min(offset, len(rows))
	return rows[start : start+min(limit, len(rows)-start)]
}

// newestFirst compares two rows of a list that shows the newest at the top.
func newestFirst(aCreated, bCreated time.Time, aID, bID int64) int {
	return cmp.Or(bCreated.Compare(aCreated), cmp.Compare(bID, aID))
}

// notKept drops the error of a store that does not keep such rows: it has none.
func notKept(err error) error {
	if errors.Is(err, store.ErrNotEnabled) {
		return nil
	}
	return err
}

func (s *Server) handleExplorerMemories(w http.ResponseWriter, r *http.Request) {
	sid := r.URL.Query().Get("chat_session_id")
	fromTurn, _ := strconv.Atoi(r.URL.Query().Get("from_turn"))
	toTurn, _ := strconv.Atoi(r.URL.Query().Get("to_turn"))
	limit, offset := explorerPage(r)
	scope := explorerHistoryScope(r.Context(), s.Store, sid, fromTurn, toTurn)
	list := func(ctx context.Context) ([]store.Memory, error) {
		return listExplorerHistoryMemories(ctx, s.Store, scope.Segments)
	}
	importedOnly := r.URL.Query().Get("source") == "hypamemory"
	ctx := r.Context()
	if !importedOnly {
		ctx = store.WithRowOutline(ctx)
	}
	memories, err := list(ctx)
	if err = notKept(err); err != nil {
		writeInternalError(w, err.Error())
		return
	}
	if importedOnly {
		memories = slices.DeleteFunc(memories, func(memory store.Memory) bool {
			summary := parseJSONMap(memory.SummaryJSON)
			return summary["hypamemory_import"] == nil && summary["hypamemory_import_score"] == nil
		})
	}
	slices.SortStableFunc(memories, func(a, b store.Memory) int {
		return cmp.Or(cmp.Compare(b.TurnIndex, a.TurnIndex), newestFirst(a.CreatedAt, b.CreatedAt, a.ID, b.ID))
	})
	page := pageRows(memories, limit, offset)
	if !importedOnly {
		if page, err = loadPageRows(r.Context(), page, func(m store.Memory) int64 { return m.ID }, list); err != nil {
			writeInternalError(w, err.Error())
			return
		}
	}
	items := []any{}
	for _, m := range page {
		items = append(items, explorerHistoryItem(memoryExplorerItem(m), sid, m.ChatSessionID))
	}
	writeExplorerPage(w, items, len(memories), limit, offset, map[string]any{"history_scope": prepareTurnHistoryScopeTrace(scope)})
}

func memoryExplorerItem(m store.Memory) map[string]any {
	embeddingModel := strings.TrimSpace(m.EmbeddingModel)
	switch strings.ToLower(embeddingModel) {
	case "perspective_scoped_typed_delivery", "not_configured":
		embeddingModel = ""
	}
	if !hasEmbeddingValues(m.Embedding) {
		embeddingModel = ""
	}
	return map[string]any{
		"id":                     m.ID,
		"chat_session_id":        m.ChatSessionID,
		"source_turn":            m.TurnIndex,
		"summary_json":           m.SummaryJSON,
		"summary_preview":        memorySummaryPreview(m.SummaryJSON),
		"hypamemory_import":      mapFromAny(parseJSONMap(m.SummaryJSON)["hypamemory_import"]),
		"importance":             m.Importance,
		"emotional_intensity":    nullableFloatZero(m.EmotionalIntensity),
		"narrative_significance": nullableFloatZero(m.NarrativeSignificance),
		"emotional_boost":        nullableFloatZero(m.EmotionalBoost),
		"evidence":               m.Evidence,
		"archive_wing":           m.PlaceWing,
		"archive_room":           m.PlaceRoom,
		"embedding_model":        embeddingModel,
		"created_at":             formatKSTTime(m.CreatedAt),
	}
}

// writeExplorerPage answers with a page of a list that has total rows.
func writeExplorerPage(w http.ResponseWriter, items []any, total, limit, offset int, more map[string]any) {
	answer := map[string]any{
		"status":   "ok",
		"items":    items,
		"total":    total,
		"has_more": offset+len(items) < total,
		"limit":    limit,
		"offset":   offset,
	}
	maps.Copy(answer, more)
	writeJSON(w, http.StatusOK, answer)
}

func (s *Server) handleExplorerDirectEvidence(w http.ResponseWriter, r *http.Request) {
	sid := r.URL.Query().Get("chat_session_id")
	limit, offset := explorerPage(r)
	scope := explorerHistoryScope(r.Context(), s.Store, sid, 0, 0)
	list := func(ctx context.Context) ([]store.DirectEvidence, error) {
		return listExplorerHistoryEvidence(ctx, s.Store, scope.Segments)
	}
	evidence, err := list(store.WithRowOutline(r.Context()))
	if err = notKept(err); err != nil {
		writeInternalError(w, err.Error())
		return
	}
	slices.SortStableFunc(evidence, func(a, b store.DirectEvidence) int {
		return newestFirst(a.CreatedAt, b.CreatedAt, a.ID, b.ID)
	})
	page, err := loadPageRows(r.Context(), pageRows(evidence, limit, offset), func(e store.DirectEvidence) int64 { return e.ID }, list)
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	stateCounts := map[string]int{}
	items := []any{}
	for _, e := range page {
		item := directEvidenceExplorerItem(e)
		stateCounts[item["archive_bucket"].(string)]++
		items = append(items, explorerHistoryItem(item, sid, e.ChatSessionID))
	}
	var latestTurn any
	audits := []store.AuditLog{}
	if sid != "" {
		logs, err := listPrepareTurnHistoryChatLogs(store.WithRowOutline(r.Context()), s.Store, scope.Segments)
		if err = notKept(err); err != nil {
			writeInternalError(w, err.Error())
			return
		}
		latest := 0
		for _, log := range logs {
			latest = max(latest, log.TurnIndex)
		}
		latestTurn = nullablePositiveInt(latest)
		audits, err = s.Store.ListAuditLogs(store.WithAuditDetailsOf(r.Context(), directEvidenceCostEvents...), sid, "", 0)
		if err = notKept(err); err != nil {
			writeInternalError(w, err.Error())
			return
		}
	}
	writeExplorerPage(w, items, len(evidence), limit, offset, map[string]any{
		"latest_turn_index": latestTurn,
		"state_contract":    directEvidenceStateContract(),
		"state_counts":      directEvidenceStateCounts(stateCounts),
		"cost_measurement":  directEvidenceCostMeasurement(stateCounts, audits),
		"history_scope":     prepareTurnHistoryScopeTrace(scope),
	})
}

func directEvidenceStateContract() map[string]any {
	return map[string]any{
		"archive_states":                     []string{"pending_capture", "verified_direct", "previous_archive", "repair_queue"},
		"capture_verifications":              []string{"pending", "verified", "rejected", "needs_review"},
		"committed_gates":                    []string{"finalize", "recovery", "manual"},
		"conflict_resolution_policy_version": "ea1h.v1",
		"conflict_confidence_policy_version": "ea1i.v1",
		"conflict_classes":                   []string{"state_transition", "hard_contradiction", "parallel_context", "low_confidence_noise"},
		"conflict_routes":                    []string{"superseded", "tombstone", "hold", "manual_review"},
		"conflict_confidence_thresholds": map[string]any{
			"auto_promote_min":                  0.82,
			"hold_below":                        0.55,
			"high_impact_manual_review_below":   0.9,
			"user_confirmation_candidate_below": 0.9,
		},
		"conflict_high_impact_field_classes": []string{"identity", "relationship", "trust", "world_rule", "canonical_fact"},
		"cost_measurement_policy_version":    "lc1a.v1",
		"retention_importance_tiers":         []string{"critical", "high", "medium", "low"},
		"retention_policy_version":           "ea1l.v1",
		"retention_basis":                    "lifecycle_lineage_no_turn_expiry",
		"retention_windows_turns":            nil,
	}
}

func directEvidenceStateCounts(counts map[string]int) map[string]any {
	out := map[string]any{
		"pending_capture":  0,
		"verified_direct":  0,
		"previous_archive": 0,
		"repair_queue":     0,
	}
	for key, value := range counts {
		if _, ok := out[key]; ok {
			out[key] = value
		}
	}
	return out
}

// directEvidenceCostEvents are the audit events whose details
// directEvidenceCostMeasurement reads; of the others it only counts the rows.
var directEvidenceCostEvents = []string{"critic_ingest_trace", "direct_evidence_review", "direct_evidence_revalidate"}

func directEvidenceCostMeasurement(stateCounts map[string]int, auditRows []store.AuditLog) map[string]any {
	measurement := map[string]any{
		"policy_version":    "lc1a.v1",
		"audit_window_size": len(auditRows),
		"direct_evidence_write": map[string]any{
			"sample_count":    0,
			"avg_latency_ms":  0.0,
			"p95_latency_ms":  0.0,
			"last_latency_ms": 0.0,
			"avg_inserted":    0.0,
			"avg_skipped":     0.0,
			"avg_write_chars": 0.0,
		},
		"repair_queue": map[string]any{
			"queue_count":                stateCounts["repair_queue"],
			"review_sample_count":        0,
			"revalidate_sample_count":    0,
			"avg_review_latency_ms":      0.0,
			"avg_revalidate_latency_ms":  0.0,
			"last_revalidate_latency_ms": 0.0,
		},
	}

	slices.SortStableFunc(auditRows, func(a, b store.AuditLog) int { return cmp.Compare(b.ID, a.ID) })
	writeLatencies := []float64{}
	writeInserted := []float64{}
	writeSkipped := []float64{}
	writeChars := []float64{}
	reviewLatencies := []float64{}
	revalidateLatencies := []float64{}

	for _, row := range auditRows {
		switch row.EventType {
		case "critic_ingest_trace":
			// Most traces are of other surfaces and long; skip them unparsed.
			if !strings.Contains(row.DetailsJSON, "direct_evidence") {
				continue
			}
			details := parseJSONMap(row.DetailsJSON)
			if strings.TrimSpace(stringFromAny(details["surface"])) != "direct_evidence" {
				continue
			}
			trace := mapFromAny(details["trace"])
			writeLatencies = append(writeLatencies, floatFromAny(trace["elapsed_ms"]))
			writeInserted = append(writeInserted, floatFromAny(trace["inserted"]))
			writeSkipped = append(writeSkipped, floatFromAny(trace["skipped"]))
			writeChars = append(writeChars, floatFromAny(trace["write_chars"]))
		case "direct_evidence_review":
			cost := mapFromAny(parseJSONMap(row.DetailsJSON)["cost_measurement"])
			reviewLatencies = append(reviewLatencies, floatFromAny(cost["latency_ms"]))
		case "direct_evidence_revalidate":
			cost := mapFromAny(parseJSONMap(row.DetailsJSON)["cost_measurement"])
			revalidateLatencies = append(revalidateLatencies, floatFromAny(cost["latency_ms"]))
		}
	}

	if len(writeLatencies) > 0 {
		measurement["direct_evidence_write"] = map[string]any{
			"sample_count":    len(writeLatencies),
			"avg_latency_ms":  safeMeanFloat(writeLatencies),
			"p95_latency_ms":  safeP95Float(writeLatencies),
			"last_latency_ms": safeRoundFloat(writeLatencies[0]),
			"avg_inserted":    safeMeanFloat(writeInserted),
			"avg_skipped":     safeMeanFloat(writeSkipped),
			"avg_write_chars": safeMeanFloat(writeChars),
		}
	}

	repairQueue := mapFromAny(measurement["repair_queue"])
	if len(reviewLatencies) > 0 {
		repairQueue["review_sample_count"] = len(reviewLatencies)
		repairQueue["avg_review_latency_ms"] = safeMeanFloat(reviewLatencies)
	}
	if len(revalidateLatencies) > 0 {
		repairQueue["revalidate_sample_count"] = len(revalidateLatencies)
		repairQueue["avg_revalidate_latency_ms"] = safeMeanFloat(revalidateLatencies)
		repairQueue["last_revalidate_latency_ms"] = safeRoundFloat(revalidateLatencies[0])
	}
	return measurement
}

func stringFromAny(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func floatFromAny(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case int32:
		return float64(n)
	case json.Number:
		out, err := n.Float64()
		if err == nil {
			return out
		}
	case string:
		out, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		if err == nil {
			return out
		}
	}
	return 0
}

func safeRoundFloat(v float64) float64 {
	return math.Round(v*1000) / 1000
}

// safeMeanFloat is the mean of values, of which there is at least one.
func safeMeanFloat(values []float64) float64 {
	total := 0.0
	for _, v := range values {
		total += v
	}
	return safeRoundFloat(total / float64(len(values)))
}

// safeP95Float is what 95 % of the values, of which there is at least one, do
// not exceed.
func safeP95Float(values []float64) float64 {
	sorted := slices.Sorted(slices.Values(values))
	return safeRoundFloat(sorted[int(float64(len(sorted)-1)*0.95)])
}

// directEvidenceExplorerItem shows one evidence. It is kept by lifecycle and
// lineage: its age never deletes it or takes it out of use, so nothing expires.
func directEvidenceExplorerItem(e store.DirectEvidence) map[string]any {
	sourceIDs := parseJSONList(e.SourceMessageIDsJSON)
	lineage := parseJSONMap(e.LineageJSON)
	normalizedArchiveState := normalizeDirectEvidenceArchiveState(e.ArchiveState)
	normalizedCaptureVerification := normalizeDirectEvidenceCaptureVerification(e.CaptureVerification)
	normalizedCommittedGate := resolveDirectEvidenceCommittedGate(normalizedCaptureVerification, e.RepairNeeded, e.CommittedGate)
	retentionTier := directEvidenceRetentionTier(normalizedArchiveState, normalizedCaptureVerification, e.RepairNeeded, e.CommittedGate, e.Tombstoned, lineage)
	conflictResolution := directEvidenceConflictResolution(e, lineage, normalizedArchiveState, normalizedCaptureVerification, normalizedCommittedGate, retentionTier)
	return map[string]any{
		"id":                                 e.ID,
		"chat_session_id":                    e.ChatSessionID,
		"evidence_kind":                      e.EvidenceKind,
		"evidence_text":                      e.EvidenceText,
		"evidence_preview":                   truncateForPreview(e.EvidenceText, 120),
		"source_turn_start":                  e.SourceTurnStart,
		"source_turn_end":                    e.SourceTurnEnd,
		"turn_anchor":                        nullablePositiveInt(e.TurnAnchor),
		"source_message_ids_json":            nullableString(e.SourceMessageIDsJSON),
		"source_message_ids":                 sourceIDs,
		"source_hash":                        nullableString(e.SourceHash),
		"archive_state":                      e.ArchiveState,
		"normalized_archive_state":           normalizedArchiveState,
		"archive_bucket":                     directEvidenceArchiveBucket(normalizedArchiveState, normalizedCaptureVerification, e.RepairNeeded),
		"capture_stage":                      e.CaptureStage,
		"capture_verification":               e.CaptureVerification,
		"normalized_capture_verification":    normalizedCaptureVerification,
		"committed_gate":                     nullableString(e.CommittedGate),
		"normalized_committed_gate":          normalizedCommittedGate,
		"lineage_json":                       nullableString(e.LineageJSON),
		"lineage":                            lineage,
		"repair_needed":                      e.RepairNeeded,
		"tombstoned":                         e.Tombstoned,
		"superseded_by_id":                   nullableInt64(e.SupersededByID),
		"excluded_from_current_truth":        e.Tombstoned || e.SupersededByID > 0,
		"tombstone_retained_in_window":       e.Tombstoned,
		"tombstone_retention_expired":        false,
		"retention_policy_version":           "ea1l.v1",
		"retention_importance_tier":          retentionTier,
		"retention_ttl_turns":                0,
		"retention_expired":                  false,
		"retention_blocked_from_consumption": false,
		"conflict_resolution_policy_version": "ea1h.v1",
		"conflict_confidence_policy_version": "ea1i.v1",
		"conflict_resolution":                conflictResolution,
		"created_at":                         formatKSTTime(e.CreatedAt),
	}
}

func parseJSONList(raw string) []any {
	var out []any
	if json.Unmarshal([]byte(raw), &out) != nil || out == nil {
		return []any{}
	}
	return out
}

// parseJSONMap returns a private object the caller may modify (see
// json_map_cache.go for the shared parse cache behind it).
func parseJSONMap(raw string) map[string]any {
	text := strings.TrimSpace(raw)
	if text == "" {
		return map[string]any{}
	}
	cached := parseJSONMapCached(text)
	if cached == nil {
		return map[string]any{}
	}
	return copyJSONValue(cached).(map[string]any)
}

func normalizeDirectEvidenceArchiveState(value string) string {
	switch v := strings.TrimSpace(strings.ToLower(value)); v {
	case "committed", "direct_evidence", "verified":
		return "verified_direct"
	case "":
		return "pending_capture"
	default:
		return v
	}
}

func normalizeDirectEvidenceCaptureVerification(value string) string {
	return cmp.Or(strings.TrimSpace(strings.ToLower(value)), "pending")
}

func resolveDirectEvidenceCommittedGate(captureVerification string, repairNeeded bool, committedGate string) any {
	if strings.TrimSpace(committedGate) != "" {
		return strings.TrimSpace(committedGate)
	}
	if repairNeeded {
		return "recovery"
	}
	if captureVerification == "verified" {
		return "finalize"
	}
	return nil
}

func directEvidenceArchiveBucket(archiveState, captureVerification string, repairNeeded bool) string {
	if repairNeeded || captureVerification == "rejected" || captureVerification == "needs_review" {
		return "repair_queue"
	}
	return archiveState
}

func directEvidenceRetentionTier(archiveState, captureVerification string, repairNeeded bool, committedGate string, tombstoned bool, lineage map[string]any) string {
	for _, key := range []string{"importance_tier", "retention_tier", "importance"} {
		if tier, ok := lineage[key].(string); ok {
			normalized := strings.TrimSpace(strings.ToLower(tier))
			if normalized == "critical" || normalized == "high" || normalized == "medium" || normalized == "low" {
				return normalized
			}
		}
	}
	for _, marker := range []string{"force_retain", "high_impact", "user_confirmation_candidate", "manual_review_required"} {
		if marked, _ := lineage[marker].(bool); marked {
			return "critical"
		}
	}
	if strings.TrimSpace(committedGate) == "manual" {
		return "high"
	}
	if tombstoned {
		return "low"
	}
	if archiveState == "verified_direct" && captureVerification == "verified" && !repairNeeded {
		return "medium"
	}
	if archiveState == "previous_archive" {
		return "medium"
	}
	return "low"
}

func directEvidenceConflictResolution(e store.DirectEvidence, lineage map[string]any, archiveState, captureVerification string, committedGate any, retentionTier string) map[string]any {
	confidence := directEvidenceConflictConfidence(lineage, captureVerification, e.RepairNeeded)
	fieldClass := directEvidenceConflictFieldClass(lineage)
	highImpact := directEvidenceConflictHighImpact(lineage, fieldClass)
	classification := directEvidenceConflictClassification(e, lineage, archiveState, captureVerification, confidence)
	route := directEvidenceConflictRoute(e, captureVerification, classification, confidence, highImpact)
	requiresManualReview := route == "manual_review"
	userConfirmationCandidate := highImpact && confidence < 0.9 && (classification == "hard_contradiction" || classification == "state_transition")
	return map[string]any{
		"policy_version":               "ea1h.v1",
		"confidence_policy_version":    "ea1i.v1",
		"classification":               classification,
		"route":                        route,
		"confidence":                   safeRoundFloat(confidence),
		"field_class":                  fieldClass,
		"high_impact":                  highImpact,
		"requires_manual_review":       requiresManualReview,
		"user_confirmation_candidate":  userConfirmationCandidate,
		"archive_state":                archiveState,
		"capture_verification":         captureVerification,
		"committed_gate":               committedGate,
		"retention_importance_tier":    retentionTier,
		"threshold_auto_promote_min":   0.82,
		"threshold_hold_below":         0.55,
		"threshold_high_impact_review": 0.9,
	}
}

func directEvidenceConflictConfidence(lineage map[string]any, captureVerification string, repairNeeded bool) float64 {
	for _, key := range []string{"conflict_confidence", "confidence", "score"} {
		if value, ok := lineage[key]; ok {
			if n := floatFromAny(value); n > 1 { // in percent
				return min(n/100, 1)
			} else if n > 0 {
				return n
			}
		}
	}
	if repairNeeded || captureVerification == "needs_review" || captureVerification == "rejected" {
		return 0.35
	}
	if captureVerification == "verified" {
		return 0.86
	}
	return 0.45
}

func directEvidenceConflictFieldClass(lineage map[string]any) string {
	for _, key := range []string{"field_class", "conflict_field_class", "target_field"} {
		if value, ok := lineage[key].(string); ok {
			normalized := strings.TrimSpace(strings.ToLower(value))
			if normalized != "" {
				return normalized
			}
		}
	}
	return "canonical_fact"
}

func directEvidenceConflictHighImpact(lineage map[string]any, fieldClass string) bool {
	for _, key := range []string{"high_impact", "manual_review_required", "user_confirmation_candidate"} {
		if marked, _ := lineage[key].(bool); marked {
			return true
		}
	}
	switch fieldClass {
	case "identity", "relationship", "trust", "world_rule", "canonical_fact":
		return true
	default:
		return false
	}
}

func directEvidenceConflictClassification(e store.DirectEvidence, lineage map[string]any, archiveState, captureVerification string, confidence float64) string {
	if raw, ok := lineage["conflict_class"].(string); ok {
		normalized := strings.TrimSpace(strings.ToLower(raw))
		switch normalized {
		case "state_transition", "hard_contradiction", "parallel_context", "low_confidence_noise":
			return normalized
		}
	}
	if e.Tombstoned || e.SupersededByID > 0 || captureVerification == "rejected" {
		return "hard_contradiction"
	}
	if archiveState == "previous_archive" {
		return "parallel_context"
	}
	if e.RepairNeeded || captureVerification == "needs_review" || confidence < 0.55 {
		return "low_confidence_noise"
	}
	return "state_transition"
}

func directEvidenceConflictRoute(e store.DirectEvidence, captureVerification, classification string, confidence float64, highImpact bool) string {
	if e.Tombstoned {
		return "tombstone"
	}
	if e.SupersededByID > 0 {
		return "superseded"
	}
	if e.RepairNeeded || captureVerification == "needs_review" || captureVerification == "rejected" {
		return "manual_review"
	}
	switch classification {
	case "hard_contradiction":
		if highImpact && confidence < 0.9 {
			return "manual_review"
		}
		if confidence >= 0.82 {
			return "superseded"
		}
		return "hold"
	case "low_confidence_noise", "parallel_context":
		return "hold"
	default:
		if confidence < 0.55 {
			return "hold"
		}
		return "superseded"
	}
}

func sortKGTriplesForPython(triples []store.KGTriple) {
	slices.SortStableFunc(triples, func(a, b store.KGTriple) int {
		return newestFirst(a.CreatedAt, b.CreatedAt, a.ID, b.ID)
	})
}

func kgTripleExplorerItem(t store.KGTriple) map[string]any {
	return map[string]any{
		"id":              t.ID,
		"chat_session_id": t.ChatSessionID,
		"subject":         t.Subject,
		"predicate":       t.Predicate,
		"object":          t.Object,
		"valid_from":      nullablePositiveInt(t.ValidFrom),
		"valid_to":        nullablePositiveInt(t.ValidTo),
		"source_turn":     nullablePositiveInt(t.SourceTurn),
		"created_at":      formatKSTTime(t.CreatedAt),
	}
}

func nonEmptyStrings(items []string) []string {
	out := []string{}
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item != "" {
			out = append(out, item)
		}
	}
	return out[:min(len(out), 30)]
}

func (s *Server) handleExplorerKGTriples(w http.ResponseWriter, r *http.Request) {
	sid := r.URL.Query().Get("chat_session_id")
	limit, offset := explorerPage(r)
	scope := explorerHistoryScope(r.Context(), s.Store, sid, 0, 0)
	triples, err := listExplorerHistoryKGTriples(r.Context(), s.Store, scope.Segments)
	if err = notKept(err); err != nil {
		writeInternalError(w, err.Error())
		return
	}
	sortKGTriplesForPython(triples)
	items := []any{}
	for _, t := range s.canonicalizeCharacterKGTriplesForRead(r.Context(), sid, pageRows(triples, limit, offset)) {
		items = append(items, explorerHistoryItem(kgTripleExplorerItem(t), sid, t.ChatSessionID))
	}
	writeExplorerPage(w, items, len(triples), limit, offset, map[string]any{"history_scope": prepareTurnHistoryScopeTrace(scope)})
}

// writeExplorerSummaries answers with a page of a session's summaries. list is
// asked for one more than the page needs, so that it shows if there are more.
func writeExplorerSummaries(w http.ResponseWriter, r *http.Request, list func(sid string, limit int) ([]any, error)) {
	limit, offset := explorerPage(r)
	limit = min(limit, 100)
	items := []any{}
	if sid := r.URL.Query().Get("chat_session_id"); sid != "" {
		var err error
		if items, err = list(sid, offset+limit+1); err != nil {
			writeInternalError(w, err.Error())
			return
		}
	}
	writeExplorerPage(w, pageRows(items, limit, offset), len(items), limit, offset, nil)
}

// explorerItems shows the rows that were read, none if they are not kept.
func explorerItems[T any](rows []T, err error, show func(T) map[string]any) ([]any, error) {
	items := []any{}
	if err != nil {
		return items, notKept(err)
	}
	for _, row := range rows {
		items = append(items, show(row))
	}
	return items, nil
}

func chapterSummaryExplorerItem(ch store.ChapterSummary, source string) map[string]any {
	return map[string]any{
		"id":                        ch.ID,
		"chat_session_id":           ch.ChatSessionID,
		"from_turn":                 ch.FromTurn,
		"to_turn":                   ch.ToTurn,
		"chapter_index":             ch.ChapterIndex,
		"chapter_title":             ch.ChapterTitle,
		"summary_text":              ch.SummaryText,
		"open_loops_json":           ch.OpenLoopsJSON,
		"relationship_changes_json": ch.RelationshipChangesJSON,
		"world_changes_json":        ch.WorldChangesJSON,
		"callback_candidates_json":  ch.CallbackCandidatesJSON,
		"resume_text":               ch.ResumeText,
		"embedding_model":           ch.EmbeddingModel,
		"created_at":                ch.CreatedAt,
		"source":                    source,
	}
}

func arcSummaryExplorerItem(arc store.ArcSummary) map[string]any {
	return map[string]any{
		"id":                            arc.ID,
		"chat_session_id":               arc.ChatSessionID,
		"from_turn":                     arc.FromTurn,
		"to_turn":                       arc.ToTurn,
		"arc_index":                     arc.ArcIndex,
		"arc_name":                      arc.ArcName,
		"arc_status":                    arc.ArcStatus,
		"core_conflict":                 arc.CoreConflict,
		"key_turning_points_json":       arc.KeyTurningPointsJSON,
		"active_promises_json":          arc.ActivePromisesJSON,
		"unresolved_debts_json":         arc.UnresolvedDebtsJSON,
		"resolved_payoffs_json":         arc.ResolvedPayoffsJSON,
		"callback_candidates_json":      arc.CallbackCandidatesJSON,
		"future_payoff_candidates_json": arc.FuturePayoffCandidatesJSON,
		"irreversible_turns_json":       arc.IrreversibleTurnsJSON,
		"callback_debts_json":           arc.CallbackDebtsJSON,
		"relationship_pivots_json":      arc.RelationshipPivotsJSON,
		"arc_resume_text":               arc.ArcResumeText,
		"embedding_model":               arc.EmbeddingModel,
		"created_at":                    arc.CreatedAt,
		"source":                        "arc_summary",
	}
}

func sagaDigestExplorerItem(saga store.SagaDigest) map[string]any {
	return map[string]any{
		"id":                         saga.ID,
		"chat_session_id":            saga.ChatSessionID,
		"from_turn":                  saga.FromTurn,
		"to_turn":                    saga.ToTurn,
		"era_label":                  saga.EraLabel,
		"saga_summary":               saga.SagaSummary,
		"persistent_facts_json":      saga.PersistentFactsJSON,
		"never_drop_candidates_json": saga.NeverDropCandidatesJSON,
		"resume_pack_text":           saga.ResumePackText,
		"embedding_model":            saga.EmbeddingModel,
		"created_at":                 saga.CreatedAt,
		"source":                     "saga_digest",
	}
}

func (s *Server) handleExplorerChapterSummaries(w http.ResponseWriter, r *http.Request) {
	writeExplorerSummaries(w, r, func(sid string, limit int) ([]any, error) {
		if chapters, ok := s.Store.(store.ChapterSummaryStore); ok {
			rows, err := chapters.SearchChapterSummaries(r.Context(), sid, "", 0, 0, limit)
			items, err := explorerItems(rows, err, func(ch store.ChapterSummary) map[string]any {
				return chapterSummaryExplorerItem(ch, "chapter_summary")
			})
			if len(items) > 0 || err != nil {
				return items, err
			}
		}
		pack, err := s.Store.GetResumePack(r.Context(), sid, "resume")
		if err != nil || pack == nil || pack.Chapter == nil {
			return []any{}, notKept(err)
		}
		chapter := *pack.Chapter
		chapter.ChatSessionID = cmp.Or(chapter.ChatSessionID, sid)
		return []any{chapterSummaryExplorerItem(chapter, "resume_pack_chapter")}, nil
	})
}

func (s *Server) handleExplorerArcSummaries(w http.ResponseWriter, r *http.Request) {
	writeExplorerSummaries(w, r, func(sid string, limit int) ([]any, error) {
		arcs, ok := s.Store.(store.ArcSummaryStore)
		if !ok {
			return []any{}, nil
		}
		rows, err := arcs.ListArcSummaries(r.Context(), sid, r.URL.Query().Get("status"), limit)
		return explorerItems(rows, err, arcSummaryExplorerItem)
	})
}

func (s *Server) handleExplorerSagaDigests(w http.ResponseWriter, r *http.Request) {
	writeExplorerSummaries(w, r, func(sid string, limit int) ([]any, error) {
		sagas, ok := s.Store.(store.SagaDigestStore)
		if !ok {
			return []any{}, nil
		}
		rows, err := sagas.ListSagaDigests(r.Context(), sid, limit)
		return explorerItems(rows, err, sagaDigestExplorerItem)
	})
}

func (s *Server) handleExplorerGet404(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusNotFound, map[string]any{
		"detail": "Not Found",
	})
}

func memorySummaryPreview(raw string) string {
	var parsed map[string]any
	if json.Unmarshal([]byte(raw), &parsed) != nil {
		return truncatePlainForPreview(raw, 120)
	}
	parts := []string{}
	for _, key := range []string{"turn_summary", "summary", "scene_summary", "core_meaning", "emotional_shift"} {
		value := strings.TrimSpace(jsonValueString(parsed[key]))
		if key == "turn_summary" {
			value = normalizeCriticTurnSummary(parsed[key])
		} else if looksLikeStructuredCriticPayloadText(value) {
			value = ""
		}
		if value != "" {
			parts = append(parts, truncatePlainForPreview(value, 80))
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, " | ")
	}
	return truncatePlainForPreview(pythonishJSONPreview(strings.TrimSpace(raw)), 120)
}

func nullableFloatZero(v float64) any {
	if v == 0 {
		return nil
	}
	return v
}

func jsonValueString(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return string(mustJSON(value))
}

// pythonishJSONPreview writes valid JSON the way Python prints it, with plain
// letters in place of escapes.
func pythonishJSONPreview(raw string) string {
	const spaces = " \t\r\n"
	var b strings.Builder
	b.Grow(len(raw) + 16)
	for raw != "" {
		first := raw[0]
		if first != '"' {
			b.WriteByte(first)
			raw = raw[1:]
			if first == ':' || first == ',' {
				b.WriteByte(' ')
				raw = strings.TrimLeft(raw, spaces)
			}
			continue
		}
		end := 1
		for raw[end] != '"' {
			if raw[end] == '\\' {
				end++
			}
			end++
		}
		var content string
		_ = json.Unmarshal([]byte(raw[:end+1]), &content)
		raw = raw[end+1:]
		quote := byte('\'')
		if !strings.HasPrefix(strings.TrimLeft(raw, spaces), ":") && strings.Contains(content, "'") && !strings.Contains(content, `"`) {
			quote = '"'
		}
		b.WriteByte(quote)
		b.WriteString(content)
		b.WriteByte(quote)
	}
	return b.String()
}

func truncatePlainForPreview(value string, limit int) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	return string(runes[:min(len(runes), limit)])
}

func truncateForPreview(value string, limit int) string {
	value = strings.TrimSpace(value)
	if cut := truncatePlainForPreview(value, limit); cut != value {
		return cut + "..."
	}
	return value
}

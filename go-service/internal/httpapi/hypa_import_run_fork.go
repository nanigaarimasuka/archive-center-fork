package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/dto"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

// handleImportHypamemory saves the summaries of another memory plugin as
// memories. The Critic, if there is one, scores and enriches them.
func (s *Server) handleImportHypamemory(w http.ResponseWriter, r *http.Request) {
	var req struct {
		dto.HypaImportRequest
		ClientMeta map[string]any `json:"client_meta,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"status": "error", "code": "invalid_json", "detail": err.Error()})
		return
	}
	sid := strings.TrimSpace(req.ChatSessionID)
	if sid == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"status": "error", "code": "missing_chat_session_id", "detail": "chat_session_id is required"})
		return
	}
	if len(req.Summaries) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"status": "error", "code": "empty_summaries", "detail": "summaries must not be empty"})
		return
	}
	if len(req.Summaries) > 500 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"status": "error", "code": "too_many_summaries", "detail": "summaries are limited to 500 items", "total": len(req.Summaries)})
		return
	}
	if s.Store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "error", "code": "store_not_enabled", "detail": "store is not enabled"})
		return
	}
	run := &hypaImport{
		server: s, ctx: r.Context(), sid: sid, now: time.Now().UTC(), total: len(req.Summaries),
		config:    s.completeTurnExtractionConfig(req.ClientMeta),
		usedTurns: map[int]bool{}, nextTurn: -1, savedBefore: map[string][]store.Memory{},
		counts: map[string]int{}, items: []map[string]any{},
		errors: []string{}, warnings: []string{}, criticTraces: []map[string]any{}, scoringTraces: []map[string]any{},
	}
	run.readSaved()
	for i, summary := range req.Summaries {
		summary.ApplyDefaults()
		item := map[string]any{"index": i + 1}
		run.items = append(run.items, item)
		run.importSummary(i, summary, item)
	}
	writeJSON(w, http.StatusOK, run.finish())
}

type hypaImport struct {
	server *Server
	ctx    context.Context
	sid    string
	now    time.Time
	config completeTurnExtractionConfig
	total  int

	// External imports keep their own negative turn namespace. A source number
	// is an import hint, not permission to replace another summary at that number.
	usedTurns   map[int]bool
	nextTurn    int
	savedBefore map[string][]store.Memory // by the original text

	saved, existing, failed, empty                     int
	analysisSucceeded, analysisFailed, analysisSkipped int
	counts                                             map[string]int // what was saved, by kind
	items                                              []map[string]any
	errors, warnings                                   []string
	criticTraces, scoringTraces                        []map[string]any
}

// readSaved finds the turn numbers in use and the summaries imported before.
func (run *hypaImport) readSaved() {
	memories, err := run.server.Store.ListMemories(store.WithoutEmbeddings(run.ctx), run.sid, 0, 0)
	if err != nil {
		run.warnings = append(run.warnings, "hypamemory_inventory_read_failed")
	}
	for _, memory := range memories {
		run.usedTurns[memory.TurnIndex] = true
		run.nextTurn = min(run.nextTurn, memory.TurnIndex-1)
		var stored map[string]any
		if json.Unmarshal([]byte(memory.SummaryJSON), &stored) == nil {
			original, _ := mapFromAny(stored["hypamemory_import"])["original_text"].(string)
			if original != "" {
				run.savedBefore[original] = append(run.savedBefore[original], memory)
			}
		}
	}
}

func (run *hypaImport) importSummary(index int, summary dto.HypaImportSummary, item map[string]any) {
	text := strings.TrimSpace(summary.Text)
	if text == "" {
		run.empty++
		item["status"] = "empty"
		return
	}
	// Consume one saved occurrence per incoming occurrence: two equal source
	// summaries in the same import remain two records, including on reimport.
	if matches := run.savedBefore[summary.Text]; len(matches) > 0 {
		run.savedBefore[summary.Text] = matches[1:]
		run.existing++
		item["status"], item["memory_id"], item["source_turn"] = "existing", matches[0].ID, matches[0].TurnIndex
		return
	}
	turn := run.takeTurn(hypaImportTurnIndex(summary, index))
	item["source_turn"] = turn
	score := run.score(index, summary, turn)
	content := hypaImportHints(summary, score) + "\n" + text
	extraction, analysis := run.analyze(index, turn, content)
	// The imported summary is the memory body. Critic output enriches it;
	// its shorter summary never replaces the source supplied by the Host.
	extraction["hypamemory_import"] = map[string]any{
		"original_text": summary.Text, "source_order": index + 1,
		"source_turn_index": summary.SourceTurnIndex, "tags": summary.Tags,
		"category": summary.Category, "analysis_status": analysis,
		"critic_summary": extraction["turn_summary"],
	}
	extraction["turn_summary"] = summary.Text
	applyHypaMemoryImportScore(extraction, score)
	result := run.server.saveCriticExtractionArtifacts(run.ctx, run.sid, turn, extraction, content, run.config.Embedder, run.now)
	item["analysis_status"] = analysis
	run.count(result)
	if result.Memories == 0 {
		run.failed++
		item["status"] = "save_failed"
		return
	}
	run.saved++
	item["status"] = "saved"
}

// takeTurn returns the wanted turn number, or the next free one below all others.
func (run *hypaImport) takeTurn(turn int) int {
	if run.usedTurns[turn] {
		for run.usedTurns[run.nextTurn] {
			run.nextTurn--
		}
		turn = run.nextTurn
	}
	run.usedTurns[turn] = true
	return turn
}

func (run *hypaImport) score(index int, summary dto.HypaImportSummary, turn int) hypaMemoryImportScore {
	if !run.config.Critic.hasConfig() {
		return fallbackHypaMemoryImportScore(summary)
	}
	critic := run.server.llmConfigWithBackup(run.config.Critic, backupRoleMemoryImport)
	score, trace, err := run.server.scoreHypaMemoryImport(run.ctx, run.sid, summary, index, turn, critic)
	if err != nil {
		run.warnings = append(run.warnings, fmt.Sprintf("hypamemory_import_score_failed[%d]: %v", index, err))
		score = fallbackHypaMemoryImportScore(summary)
	}
	run.scoringTraces = append(run.scoringTraces, map[string]any{"index": index, "turn_index": turn, "trace": trace})
	return score
}

// hypaImportHints is the line above the summary that tells the Critic what the
// other plugin knew about it.
func hypaImportHints(summary dto.HypaImportSummary, score hypaMemoryImportScore) string {
	hints := []string{"source=HypaMemory import"}
	if summary.IsImportant != nil && *summary.IsImportant {
		hints = append(hints, "importance_hint=important")
	}
	if summary.Category != nil && strings.TrimSpace(*summary.Category) != "" {
		hints = append(hints, "category="+strings.TrimSpace(*summary.Category))
	}
	tags := []string{}
	for _, tag := range summary.Tags {
		if tag = strings.TrimSpace(tag); tag != "" {
			tags = append(tags, tag)
		}
	}
	if len(tags) > 0 {
		hints = append(hints, "tags="+strings.Join(tags, ", "))
	}
	return strings.Join(append(hints, "hypamemory_import_score="+mustCompactJSON(score.mapValue())), "; ")
}

// analyze lets the Critic extract from the summary. The extraction is empty
// when there is no Critic or it failed.
func (run *hypaImport) analyze(index, turn int, content string) (extraction map[string]any, status string) {
	if !run.config.Critic.hasConfig() {
		run.analysisSkipped++
		return map[string]any{}, "not_configured"
	}
	extraction, trace, err := run.server.runCompleteTurnCritic(run.ctx, run.sid, turn, "HypaMemory import summary", content, nil, nil, run.config.Critic)
	if trace != nil {
		run.criticTraces = append(run.criticTraces, map[string]any{"index": index, "turn_index": turn, "trace": trace})
	}
	if err != nil {
		run.analysisFailed++
		run.warnings = append(run.warnings, fmt.Sprintf("hypamemory_analysis_failed[%d]: %v", index, err))
		return map[string]any{}, "failed"
	}
	run.analysisSucceeded++
	if extraction == nil {
		extraction = map[string]any{}
	}
	return extraction, "succeeded"
}

func (run *hypaImport) count(result artifactSaveResult) {
	run.counts["memories"] += result.Memories
	run.counts["direct_evidence"] += result.Evidence
	run.counts["kg_triples"] += result.KGTriples
	run.counts["entities"] += result.Entities
	run.counts["trust_states"] += result.TrustStates
	run.counts["character_states"] += result.CharacterStates
	run.counts["character_events"] += result.CharacterEvents
	run.counts["storylines"] += result.Storylines
	run.counts["world_rules"] += result.WorldRules
	run.counts["pending_threads"] += result.PendingThreads
	run.counts["active_states"] += result.ActiveStates
	run.counts["vectors"] += result.VectorsUpserted
	run.warnings = append(run.warnings, result.Warnings...)
	if result.Errors > 0 {
		run.errors = append(run.errors, result.ErrorDetails...)
	}
}

// finish writes the audit entry and returns the answer.
func (run *hypaImport) finish() map[string]any {
	run.count(artifactSaveResult{}) // Names every kind, also those nothing was saved of.
	succeeded := run.saved + run.existing
	status := "ok"
	if run.failed > 0 || run.analysisFailed > 0 || len(run.errors) > 0 {
		status = "partial_error"
	}
	if succeeded == 0 && run.failed > 0 {
		status = "error"
	}
	detail := fmt.Sprintf("HypaMemory import completed: %d read, %d saved, %d existing, %d failed, %d empty", run.total, run.saved, run.existing, run.failed, run.empty)
	answer := map[string]any{
		"total":              run.total,
		"succeeded":          succeeded,
		"saved":              run.saved,
		"existing":           run.existing,
		"failed":             run.failed,
		"skipped":            run.empty,
		"analysis_succeeded": run.analysisSucceeded,
		"analysis_failed":    run.analysisFailed,
		"analysis_skipped":   run.analysisSkipped,
		"artifact_counts":    run.counts,
		"items":              run.items,
	}
	_ = run.server.Store.SaveAuditLog(run.ctx, &store.AuditLog{
		ChatSessionID: run.sid,
		EventType:     "hypamemory_import",
		TargetType:    "session",
		Summary:       detail,
		DetailsJSON:   mustCompactJSON(answer),
		Source:        "import",
		CreatedAt:     run.now,
	})
	answer["status"] = status
	answer["code"] = "hypamemory_import"
	answer["detail"] = detail
	answer["chat_session_id"] = run.sid
	answer["errors"] = run.errors
	answer["warnings"] = run.warnings
	answer["llm_config_trace"] = completeTurnLLMConfigTrace(run.config)
	answer["critic_traces"] = run.criticTraces
	answer["scoring_traces"] = run.scoringTraces
	answer["scoring_policy"] = hypaMemoryImportScoringPolicyVersion
	return answer
}

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

const (
	sessionMigrationPreviewVersion  = "sc-mig-preview.v1"
	sessionMigrationCompleteVersion = "sc-mig-complete.v2"
	sessionMigrationReindexVersion  = "sc-mig-reindex.v2"
	sessionMigrationLockVersion     = "sc-mig-lock.v1"
	sessionMigrationRollbackVersion = "sc-mig-rollback.v1"
	sessionMigrationCleanupVersion  = "sc-mig-cleanup.v2"
	sessionMigrationModeCopyLock    = store.SessionMigrationModeCopyThenLockSource
	sessionMigrationModeCopyKeep    = store.SessionMigrationModeCopyKeepSource
)

type sessionMigrationPreviewRequest struct {
	SourceSessionID string `json:"source_session_id"`
	TargetSessionID string `json:"target_session_id"`
	Mode            string `json:"mode"`
}

type sessionMigrationPreviewCounts struct {
	ChatLogs                    int  `json:"chat_logs"`
	EffectiveInputs             int  `json:"effective_inputs"`
	Memories                    int  `json:"memories"`
	DirectEvidence              int  `json:"direct_evidence"`
	KGTriples                   int  `json:"kg_triples"`
	Episodes                    int  `json:"episodes"`
	SubjectiveEntityMemories    int  `json:"subjective_entity_memories"`
	ReferenceBindings           int  `json:"reference_bindings"`
	ReferenceRuntimes           int  `json:"reference_runtimes"`
	ChromaVectors               int  `json:"chroma_vectors"`
	CanonicalTotal              int  `json:"canonical_total"`
	CanonicalAndSubjectiveTotal int  `json:"canonical_and_subjective_total"`
	ReplaceableStarterOnly      bool `json:"replaceable_starter_only"`
}

type sessionMigrationChromaPreview struct {
	Status              string   `json:"status"`
	SourceVectors       int      `json:"source_vectors"`
	TargetVectors       int      `json:"target_vectors"`
	CountAttempted      bool     `json:"count_attempted"`
	WriteAttempted      bool     `json:"write_attempted"`
	Errors              []string `json:"errors"`
	RequiredForComplete bool     `json:"required_for_complete"`
}

type sessionMigrationPreviewResponse struct {
	Status               string                        `json:"status"`
	ContractVersion      string                        `json:"contract_version"`
	DryRun               bool                          `json:"dry_run"`
	ReadOnly             bool                          `json:"read_only"`
	WriteAttempted       bool                          `json:"write_attempted"`
	VectorWriteAttempted bool                          `json:"vector_write_attempted"`
	LLMCallAttempted     bool                          `json:"llm_call_attempted"`
	SourceSessionID      string                        `json:"source_session_id"`
	TargetSessionID      string                        `json:"target_session_id"`
	Mode                 string                        `json:"mode"`
	SourceExists         bool                          `json:"source_exists"`
	TargetEmpty          bool                          `json:"target_empty"`
	Blocked              bool                          `json:"blocked"`
	BlockedReasons       []string                      `json:"blocked_reasons"`
	Warnings             []string                      `json:"warnings"`
	Counts               sessionMigrationPreviewCounts `json:"counts"`
	TargetCounts         sessionMigrationPreviewCounts `json:"target_counts"`
	TargetTableCounts    map[string]int                `json:"target_table_counts"`
	BlockedArtifacts     map[string]int                `json:"blocked_artifacts"`
	Chroma               sessionMigrationChromaPreview `json:"chroma"`
	GeneratedAt          string                        `json:"generated_at"`
}

func (s *Server) registerSessionMigrationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /sessions/stitch", s.handleSessionStitch)
	mux.HandleFunc("POST /sessions/migrate-preview", s.handleSessionMigratePreview)
	mux.HandleFunc("POST /sessions/migrate-complete", s.handleSessionMigrateComplete)
	mux.HandleFunc("POST /sessions/migrate-reindex", s.handleSessionMigrateReindex)
	mux.HandleFunc("POST /sessions/migrate-lock-source", s.handleSessionMigrateLockSource)
	mux.HandleFunc("POST /sessions/migrate-rollback", s.handleSessionMigrateRollback)
	mux.HandleFunc("POST /sessions/migrate-cleanup-source", s.handleSessionMigrateCleanupSource)
}

func (s *Server) handleSessionStitch(w http.ResponseWriter, r *http.Request) {
	var req store.SessionStitchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBadRequest(w, err.Error())
		return
	}
	st, ok := s.Store.(store.SessionStitchStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "session_stitch_store_unavailable", "MariaDB session stitching is unavailable")
		return
	}
	req.RebuildPublicProjection = func(raw, storedEvidence string) string {
		projection := buildPublicMemoryProjection(parseJSONMap(raw), storedEvidence)
		if !projection.Eligible {
			return ""
		}
		return projection.SearchText.Text
	}
	result, err := st.StitchSessions(r.Context(), req)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "session_stitch_failed", err.Error())
		return
	}
	if err := s.stitchBodyTrackingConfig(result); err != nil {
		writeError(w, http.StatusInternalServerError, "session_stitch_settings_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) stitchBodyTrackingConfig(result *store.SessionStitchResult) error {
	s.RuntimeConfigMu.Lock()
	defer s.RuntimeConfigMu.Unlock()
	settings, err := readBodyTrackingSettings()
	if err != nil {
		return err
	}
	if _, exists := settings.Sessions[result.TargetSessionID]; exists {
		return nil
	}
	var combined bodyTrackingConfig
	found := false
	characters := map[string]int{}
	for _, segment := range result.Segments {
		config, exists := settings.Sessions[segment.SessionID]
		if !exists {
			continue
		}
		found = true
		combined.SimulationSeed = config.SimulationSeed
		for _, character := range config.Characters {
			character.OriginEntityID = extractionFirstNonEmpty(character.OriginEntityID, character.EntityID)
			if id := result.EntityIDMap[character.EntityID]; id != "" {
				character.EntityID = id
			}
			if index, exists := characters[character.EntityID]; exists {
				combined.Characters[index] = character
			} else {
				characters[character.EntityID] = len(combined.Characters)
				combined.Characters = append(combined.Characters, character)
			}
		}
	}
	if !found {
		return nil
	}
	settings.Sessions[result.TargetSessionID] = combined
	return writeBodyTrackingSettings(settings)
}

func (s *Server) handleSessionMigratePreview(w http.ResponseWriter, r *http.Request) {
	var req sessionMigrationPreviewRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, CodeBadRequest, err.Error())
		return
	}

	sourceID := strings.TrimSpace(req.SourceSessionID)
	targetID := strings.TrimSpace(req.TargetSessionID)
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = sessionMigrationModeCopyLock
	}

	blockedReasons, warnings, sourceCounts, targetCounts, chroma, targetOccupancy, err := s.sessionMigrationValidate(r.Context(), sourceID, targetID, mode)
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	sourceExists := sourceCounts.CanonicalAndSubjectiveTotal > 0
	targetEmpty := len(targetOccupancy.BlockingTables) == 0 && chroma.TargetVectors == 0

	writeJSON(w, http.StatusOK, sessionMigrationPreviewResponse{
		Status:               "ok",
		ContractVersion:      sessionMigrationPreviewVersion,
		DryRun:               true,
		ReadOnly:             true,
		WriteAttempted:       false,
		VectorWriteAttempted: false,
		LLMCallAttempted:     false,
		SourceSessionID:      sourceID,
		TargetSessionID:      targetID,
		Mode:                 mode,
		SourceExists:         sourceExists,
		TargetEmpty:          targetEmpty,
		Blocked:              len(blockedReasons) > 0,
		BlockedReasons:       blockedReasons,
		Warnings:             warnings,
		Counts:               sourceCounts,
		TargetCounts:         targetCounts,
		TargetTableCounts:    targetOccupancy.DirectTableCounts,
		BlockedArtifacts:     targetOccupancy.BlockingTables,
		Chroma:               chroma,
		GeneratedAt:          time.Now().UTC().Format(time.RFC3339),
	})
}

type sessionMigrationCompleteRequest struct {
	SourceSessionID string `json:"source_session_id"`
	TargetSessionID string `json:"target_session_id"`
	Mode            string `json:"mode"`
	OperatorNote    string `json:"operator_note"`
}

type sessionMigrationCompleteResponse struct {
	Status                   string                        `json:"status"`
	ContractVersion          string                        `json:"contract_version"`
	WriteAttempted           bool                          `json:"write_attempted"`
	VectorWriteAttempted     bool                          `json:"vector_write_attempted"`
	LLMCallAttempted         bool                          `json:"llm_call_attempted"`
	MigrationID              int64                         `json:"migration_id"`
	MigrationStatus          string                        `json:"migration_status"`
	SourceSessionID          string                        `json:"source_session_id"`
	TargetSessionID          string                        `json:"target_session_id"`
	Mode                     string                        `json:"mode"`
	Counts                   sessionMigrationPreviewCounts `json:"counts"`
	TargetCounts             sessionMigrationPreviewCounts `json:"target_counts"`
	TargetTableCounts        map[string]int                `json:"target_table_counts"`
	BlockedArtifacts         map[string]int                `json:"blocked_artifacts"`
	RowMapCount              int                           `json:"row_map_count"`
	SourceLocked             bool                          `json:"source_locked"`
	ChromaReindexRequired    bool                          `json:"chroma_reindex_required"`
	ReadyForLive             bool                          `json:"ready_for_live"`
	TargetStarterReplaced    bool                          `json:"target_starter_replaced"`
	ManifestVersion          string                        `json:"manifest_version"`
	ManifestDirectTables     int                           `json:"manifest_direct_tables"`
	ManifestIndirectTables   int                           `json:"manifest_indirect_tables"`
	ManifestExecutorComplete bool                          `json:"manifest_executor_complete"`
	ManifestParityVerified   bool                          `json:"manifest_parity_verified"`
	ReleaseBlocked           bool                          `json:"release_blocked"`
	ReleaseBlockers          []string                      `json:"release_blockers"`
	Blocked                  bool                          `json:"blocked"`
	BlockedReasons           []string                      `json:"blocked_reasons"`
	Warnings                 []string                      `json:"warnings"`
	GeneratedAt              string                        `json:"generated_at"`
}

type sessionMigrationReindexRequest struct {
	MigrationID int64 `json:"migration_id"`
}

type sessionMigrationReindexResponse struct {
	Status                  string   `json:"status"`
	ContractVersion         string   `json:"contract_version"`
	MigrationID             int64    `json:"migration_id"`
	WriteAttempted          bool     `json:"write_attempted"`
	VectorWriteAttempted    bool     `json:"vector_write_attempted"`
	LLMCallAttempted        bool     `json:"llm_call_attempted"`
	EmbeddingCallAttempted  bool     `json:"embedding_call_attempted"`
	Candidates              int      `json:"candidates"`
	Upserted                int      `json:"upserted"`
	Skipped                 int      `json:"skipped"`
	SkippedIDs              []string `json:"skipped_ids"`
	TargetSessionID         string   `json:"target_session_id"`
	TargetVectorCountBefore int      `json:"target_vector_count_before"`
	TargetVectorCountAfter  int      `json:"target_vector_count_after"`
	VerificationStatus      string   `json:"verification_status"`
	ReadyForSourceLock      bool     `json:"ready_for_source_lock"`
	ReadyForLive            bool     `json:"ready_for_live"`
	ManifestVersion         string   `json:"manifest_version"`
	ManifestParityVerified  bool     `json:"manifest_parity_verified"`
	ExpectedVectorIDs       int      `json:"expected_vector_ids"`
	ActualVectorIDs         int      `json:"actual_vector_ids"`
	MissingVectorIDs        []string `json:"missing_vector_ids"`
	UnexpectedVectorIDs     []string `json:"unexpected_vector_ids"`
	Blocked                 bool     `json:"blocked"`
	BlockedReasons          []string `json:"blocked_reasons"`
	Warnings                []string `json:"warnings"`
	Errors                  []string `json:"errors"`
	GeneratedAt             string   `json:"generated_at"`
}

func (s *Server) handleSessionMigrateReindex(w http.ResponseWriter, r *http.Request) {
	var req sessionMigrationReindexRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, CodeBadRequest, err.Error())
		return
	}
	if req.MigrationID <= 0 {
		writeError(w, http.StatusBadRequest, CodeBadRequest, "migration_id must be positive")
		return
	}
	resp := sessionMigrationReindexResponse{
		Status:                 "ok",
		ContractVersion:        sessionMigrationReindexVersion,
		MigrationID:            req.MigrationID,
		WriteAttempted:         false,
		VectorWriteAttempted:   false,
		LLMCallAttempted:       false,
		VerificationStatus:     "not_run",
		ManifestVersion:        store.SessionMigrationManifestVersion,
		ManifestParityVerified: false,
		GeneratedAt:            time.Now().UTC().Format(time.RFC3339),
	}

	reindex := &sessionMigrationReindex{Server: s, ctx: r.Context(), resp: &resp}
	for _, step := range []func() (bool, error){
		reindex.prepare, reindex.checkCandidates, reindex.projectMemories, reindex.checkEmbedder,
		reindex.embedContextualized, reindex.write, reindex.verify,
	} {
		goOn, err := step()
		if err != nil {
			writeInternalError(w, err.Error())
			return
		}
		if !goOn {
			break
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// sessionMigrationReindex writes the search vectors of a migrated session. Each
// step tells whether to go on with the next; when not, resp says why.
type sessionMigrationReindex struct {
	*Server
	ctx             context.Context
	resp            *sessionMigrationReindexResponse
	vectors         store.SessionMigrationVectorStore
	parity          store.SessionMigrationVectorParityStore
	targetSessionID string
	candidates      []store.SessionMigrationVectorDocument
	embedder        completeTurnEmbeddingConfig
	contextualized  map[string][]float32
}

// appendErrorTexts adds the texts of the errors there are.
func appendErrorTexts(texts []string, errs ...error) []string {
	for _, err := range errs {
		if err != nil {
			texts = append(texts, err.Error())
		}
	}
	return texts
}

// recordStatus notes at the migration how far its vectors came. The request may
// be gone by then.
func (reindex *sessionMigrationReindex) recordStatus(status string) {
	resp := reindex.resp
	err := reindex.vectors.UpdateSessionMigrationVectorStatus(context.WithoutCancel(reindex.ctx), resp.MigrationID, status, resp.Upserted, mustCompactJSON(resp.Errors))
	resp.Errors = appendErrorTexts(resp.Errors, err)
}

// stop records why the reindex cannot go on; an empty status leaves the one there is.
func (resp *sessionMigrationReindexResponse) stop(status, reason string, errs ...error) (bool, error) {
	resp.Blocked = true
	resp.BlockedReasons = append(resp.BlockedReasons, reason)
	resp.Errors = appendErrorTexts(resp.Errors, errs...)
	if status != "" {
		resp.VerificationStatus = status
	}
	return false, nil
}

func (reindex *sessionMigrationReindex) prepare() (bool, error) {
	vectors, ok := reindex.Store.(store.SessionMigrationVectorStore)
	if !ok {
		return reindex.resp.stop("", "session_migration_vector_store_unavailable")
	}
	parity, ok := reindex.Store.(store.SessionMigrationVectorParityStore)
	if !ok {
		return reindex.resp.stop("", "session_migration_vector_parity_store_unavailable")
	}
	if reason, err := reindex.vectorsUnavailable(); reason != "" {
		return reindex.resp.stop("", reason, err)
	}
	reindex.vectors, reindex.parity = vectors, parity
	return true, nil
}

// checkCandidates makes sure that the documents to write are exactly those the
// migration recorded.
func (reindex *sessionMigrationReindex) checkCandidates() (bool, error) {
	parityContext, err := reindex.parity.GetSessionMigrationVectorParityContext(reindex.ctx, reindex.resp.MigrationID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return reindex.resp.stop("", "migration_not_found")
		}
		return false, err
	}
	reindex.resp.TargetSessionID = parityContext.TargetSessionID
	reindex.resp.ExpectedVectorIDs = len(parityContext.ExpectedIDs)

	var listErr error
	reindex.candidates, listErr = reindex.vectors.ListSessionMigrationVectorDocuments(reindex.ctx, reindex.resp.MigrationID)
	if listErr != nil {
		return false, listErr
	}
	reindex.resp.Candidates = len(reindex.candidates)
	expectedSet := make(map[string]bool, len(parityContext.ExpectedIDs))
	for _, id := range parityContext.ExpectedIDs {
		expectedSet[strings.TrimSpace(id)] = true
	}
	candidateSet := make(map[string]bool, len(reindex.candidates))
	reindex.targetSessionID = strings.TrimSpace(parityContext.TargetSessionID)
	for _, candidate := range reindex.candidates {
		candidateID := strings.TrimSpace(candidate.ID)
		if candidateID == "" || candidateSet[candidateID] {
			reindex.resp.Blocked = true
			reindex.resp.BlockedReasons = append(reindex.resp.BlockedReasons, "duplicate_or_empty_vector_candidate_id")
			continue
		}
		candidateSet[candidateID] = true
		if !expectedSet[candidateID] {
			reindex.resp.UnexpectedVectorIDs = append(reindex.resp.UnexpectedVectorIDs, candidateID)
		}
		if strings.TrimSpace(candidate.ChatSessionID) != reindex.targetSessionID {
			reindex.resp.Blocked = true
			reindex.resp.BlockedReasons = append(reindex.resp.BlockedReasons, "vector_candidate_target_session_mismatch")
		}
		if strings.TrimSpace(candidate.DocumentText) == "" {
			reindex.resp.Skipped++
			reindex.resp.SkippedIDs = append(reindex.resp.SkippedIDs, candidate.ID)
		}
	}
	for _, expectedID := range parityContext.ExpectedIDs {
		if !candidateSet[strings.TrimSpace(expectedID)] {
			reindex.resp.MissingVectorIDs = append(reindex.resp.MissingVectorIDs, expectedID)
		}
	}
	if reindex.resp.Blocked || reindex.resp.Skipped > 0 || len(reindex.resp.MissingVectorIDs) > 0 || len(reindex.resp.UnexpectedVectorIDs) > 0 || len(reindex.candidates) != len(parityContext.ExpectedIDs) {
		return reindex.resp.stop("candidate_parity_failed", "vector_candidate_expected_id_mismatch")
	}
	return true, nil
}

// projectMemories replaces the text of memories by the one that is searched.
func (reindex *sessionMigrationReindex) projectMemories() (bool, error) {
	if !slices.ContainsFunc(reindex.candidates, func(candidate store.SessionMigrationVectorDocument) bool {
		return candidate.Tier == "memory" && candidate.SourceTable == "memories"
	}) {
		return true, nil
	}
	memories, err := reindex.Store.ListMemories(store.WithoutEmbeddings(reindex.ctx), reindex.targetSessionID, 0, 0)
	if err != nil {
		return false, err
	}
	memoryByID := make(map[int64]store.Memory, len(memories))
	for _, memory := range memories {
		memoryByID[memory.ID] = memory
	}
	for index := range reindex.candidates {
		candidate := &reindex.candidates[index]
		if candidate.Tier != "memory" || candidate.SourceTable != "memories" {
			continue
		}
		memoryID, err := strconv.ParseInt(strings.TrimSpace(candidate.SourceRowID), 10, 64)
		memory, found := memoryByID[memoryID]
		if err != nil || !found || strings.TrimSpace(memory.ChatSessionID) != reindex.targetSessionID {
			return reindex.resp.stop("candidate_parity_failed", "vector_candidate_expected_id_mismatch")
		}
		projection := buildPublicMemoryProjection(parseJSONMap(memory.SummaryJSON), memory.Evidence)
		if !projection.Eligible || strings.TrimSpace(projection.SearchText.Text) == "" {
			return reindex.resp.stop("candidate_parity_failed", "vector_candidate_expected_id_mismatch")
		}
		candidate.DocumentText = projection.SearchText.Text
		// The copied canonical embedding may predate the public projection.
		// Re-embed the exact projected text instead of reusing that vector.
		candidate.EmbeddingJSON = ""
	}
	return true, nil
}

func (reindex *sessionMigrationReindex) checkEmbedder() (bool, error) {
	reindex.embedder = reindex.completeTurnExtractionConfig(map[string]any{}).Embedder
	needsEmbedding := usesVoyageContextualizedEmbedding(reindex.embedder)
	for _, candidate := range reindex.candidates {
		if len(parseFloat32JSONList(candidate.EmbeddingJSON)) == 0 {
			needsEmbedding = true
			break
		}
	}
	if needsEmbedding && !reindex.embedder.hasConfig() {
		return reindex.resp.stop("embedding_preflight_failed", "embedding_config_unavailable")
	}
	return true, nil
}

// embedContextualized embeds the documents of a turn together, for the provider
// that can use what stands around each.
func (reindex *sessionMigrationReindex) embedContextualized() (bool, error) {
	reindex.contextualized = map[string][]float32{}
	if !usesVoyageContextualizedEmbedding(reindex.embedder) || len(reindex.candidates) == 0 {
		return true, nil
	}
	items := make([]contextualizedEmbeddingItem, len(reindex.candidates))
	for i, candidate := range reindex.candidates {
		items[i] = contextualizedEmbeddingItem{
			Key: candidate.ID, Text: candidate.DocumentText,
			TurnIndex: candidate.ContextTurnIndex, ContextTurnKnown: candidate.ContextTurnKnown, NeedsEmbedding: true,
		}
	}
	reindex.resp.EmbeddingCallAttempted = true
	embedded, _, err := callContextualizedEmbeddingItems(reindex.ctx, reindex.embedder, nil, items)
	if err != nil {
		return reindex.resp.stop("embedding_failed", "embedding_failed", err)
	}
	for key, embedding := range embedded {
		reindex.contextualized[key] = parseFloat32JSONList(embedding)
	}
	return true, nil
}

func (reindex *sessionMigrationReindex) write() (bool, error) {
	before, err := reindex.Vector.Count(reindex.ctx, reindex.targetSessionID)
	if err != nil {
		return reindex.resp.stop("", "target_chroma_count_unavailable", err)
	}
	reindex.resp.TargetVectorCountBefore = before
	// The documents are embedded and written in groups, so a failure keeps the
	// groups before it. Running this step again writes the same documents.
	return reindex.writeSessionMigrationVectors(), nil
}

// verify reads the written vectors back and compares their ids with the recorded ones.
func (reindex *sessionMigrationReindex) verify() (bool, error) {
	after, err := reindex.Vector.Count(reindex.ctx, reindex.targetSessionID)
	if err != nil {
		reindex.resp.Errors = append(reindex.resp.Errors, err.Error())
		reindex.resp.VerificationStatus = "verification_count_failed"
		reindex.recordStatus("vector_reindex_unverified")
		return false, nil
	}
	reindex.resp.TargetVectorCountAfter = after
	lister, ok := reindex.Vector.(vector.DocumentLister)
	if !ok {
		return reindex.resp.stop("exact_id_readback_unavailable", "vector_document_list_unavailable")
	}
	actualIDs, err := listSessionVectorIDs(reindex.ctx, lister, reindex.targetSessionID)
	if err != nil {
		reindex.resp.Errors = append(reindex.resp.Errors, err.Error())
		reindex.resp.VerificationStatus = "exact_id_readback_failed"
		return false, nil
	}
	parity, err := reindex.parity.VerifySessionMigrationVectorParity(
		reindex.ctx, reindex.resp.MigrationID, store.SessionMigrationProofOperationSourceLock, actualIDs,
	)
	if err != nil {
		var blocker *store.SessionMigrationBlockerError
		if errors.As(err, &blocker) {
			reindex.resp.Blocked = true
			reindex.resp.VerificationStatus = blocker.Code
			reindex.resp.BlockedReasons = append(reindex.resp.BlockedReasons, blocker.Code)
			if parity != nil {
				reindex.resp.ActualVectorIDs = len(parity.ActualIDs)
				reindex.resp.MissingVectorIDs = append([]string(nil), parity.MissingIDs...)
				reindex.resp.UnexpectedVectorIDs = append([]string(nil), parity.UnexpectedIDs...)
			}
			return false, nil
		}
		return false, err
	}
	reindex.resp.WriteAttempted = true
	reindex.resp.ActualVectorIDs = len(parity.ActualIDs)
	reindex.resp.MissingVectorIDs = append([]string(nil), parity.MissingIDs...)
	reindex.resp.UnexpectedVectorIDs = append([]string(nil), parity.UnexpectedIDs...)
	reindex.resp.ManifestParityVerified = parity.Verified
	if parity.Verified {
		reindex.resp.VerificationStatus = "exact_id_parity_verified"
		reindex.resp.ReadyForSourceLock = true
		reindex.resp.ReadyForLive = false
	} else {
		reindex.resp.Blocked = true
		reindex.resp.VerificationStatus = "exact_id_parity_mismatch"
		reindex.resp.BlockedReasons = append(reindex.resp.BlockedReasons, "vector_expected_id_parity_mismatch")
	}
	return true, nil
}

type sessionMigrationLockSourceRequest struct {
	MigrationID int64  `json:"migration_id"`
	Reason      string `json:"reason"`
}

type sessionMigrationLockSourceResponse struct {
	Status               string         `json:"status"`
	ContractVersion      string         `json:"contract_version"`
	MigrationID          int64          `json:"migration_id"`
	SourceSessionID      string         `json:"source_session_id"`
	TargetSessionID      string         `json:"target_session_id"`
	WriteAttempted       bool           `json:"write_attempted"`
	VectorWriteAttempted bool           `json:"vector_write_attempted"`
	LLMCallAttempted     bool           `json:"llm_call_attempted"`
	SourceLocked         bool           `json:"source_locked"`
	ReadyForLive         bool           `json:"ready_for_live"`
	Blocked              bool           `json:"blocked"`
	BlockedReasons       []string       `json:"blocked_reasons"`
	Warnings             []string       `json:"warnings"`
	Errors               []string       `json:"errors"`
	Lock                 map[string]any `json:"lock"`
	GeneratedAt          string         `json:"generated_at"`
}

func (s *Server) sessionMigrationRevalidateCurrentTargetWithVector(
	ctx context.Context,
	migrationID int64,
	operation string,
	vectorStore vector.VectorStore,
) (*store.SessionMigrationVectorParityResult, error) {
	parityStore, ok := s.Store.(store.SessionMigrationVectorParityStore)
	if !ok {
		return nil, &store.SessionMigrationBlockerError{Code: "current_vector_parity_store_unavailable", Phase: "current_revalidation"}
	}
	if vectorStore == nil {
		return nil, &store.SessionMigrationBlockerError{Code: "current_vector_store_unavailable", Phase: "current_revalidation"}
	}
	lister, ok := vectorStore.(vector.DocumentLister)
	if !ok {
		return nil, &store.SessionMigrationBlockerError{Code: "current_vector_document_list_unavailable", Phase: "current_revalidation"}
	}
	parityContext, err := parityStore.GetSessionMigrationVectorParityContext(ctx, migrationID)
	if err != nil {
		return nil, err
	}
	actualIDs, err := listSessionVectorIDs(ctx, lister, parityContext.TargetSessionID)
	if err != nil {
		return nil, err
	}
	return parityStore.VerifySessionMigrationVectorParity(ctx, migrationID, operation, actualIDs)
}

func (s *Server) sessionMigrationWithExclusiveVectorFence(
	ctx context.Context,
	fn func(vector.VectorStore) error,
) error {
	if s.Vector == nil {
		return &store.SessionMigrationBlockerError{Code: "current_vector_store_unavailable", Phase: "current_revalidation"}
	}
	fencer, ok := s.Vector.(vector.MutationFencer)
	if !ok {
		return &store.SessionMigrationBlockerError{Code: "current_vector_mutation_fence_unavailable", Phase: "current_revalidation"}
	}
	return fencer.WithExclusiveMutationFence(ctx, fn)
}

// sessionMigrationBlockerCode is the code of a typed refusal of the store.
func sessionMigrationBlockerCode(err error) string {
	var blocker *store.SessionMigrationBlockerError
	if errors.As(err, &blocker) {
		return blocker.Code
	}
	return ""
}

// sessionMigrationRefusal is the reason why the store refuses a step, or empty
// for an error that is no refusal.
func sessionMigrationRefusal(err error) string {
	if errors.Is(err, store.ErrNotFound) {
		return "migration_not_found"
	}
	if code := sessionMigrationBlockerCode(err); code != "" {
		return code
	}
	if strings.Contains(err.Error(), "blocked:") {
		return err.Error()
	}
	return ""
}

func (s *Server) handleSessionMigrateLockSource(w http.ResponseWriter, r *http.Request) {
	var req sessionMigrationLockSourceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, CodeBadRequest, err.Error())
		return
	}
	if req.MigrationID <= 0 {
		writeError(w, http.StatusBadRequest, CodeBadRequest, "migration_id must be positive")
		return
	}
	resp := sessionMigrationLockSourceResponse{
		Status:               "ok",
		ContractVersion:      sessionMigrationLockVersion,
		MigrationID:          req.MigrationID,
		WriteAttempted:       false,
		VectorWriteAttempted: false,
		LLMCallAttempted:     false,
		SourceLocked:         false,
		ReadyForLive:         false,
		GeneratedAt:          time.Now().UTC().Format(time.RFC3339),
	}
	stop := func(reason string, errs ...error) {
		resp.Blocked = true
		resp.BlockedReasons = append(resp.BlockedReasons, reason)
		resp.Errors = appendErrorTexts(resp.Errors, errs...)
		writeJSON(w, http.StatusOK, resp)
	}
	lockStore, ok := s.Store.(store.SessionMigrationSourceLockStore)
	if !ok {
		stop("session_migration_source_lock_store_unavailable")
		return
	}
	fenceStore, ok := s.Store.(store.SessionMigrationSourceLockFenceStore)
	if !ok {
		stop("session_migration_source_lock_fence_store_unavailable")
		return
	}
	provisional, err := fenceStore.PrepareSessionMigrationSourceLock(r.Context(), req.MigrationID, req.Reason)
	if err != nil {
		if code := sessionMigrationBlockerCode(err); code != "" {
			stop(code)
			return
		}
		writeInternalError(w, err.Error())
		return
	}
	resp.WriteAttempted = true
	pendingFence := provisional != nil && provisional.LockStatus == "lock_pending_verification"
	// The source must not stay locked by a migration that did not go on, also
	// when the request is gone.
	releasePendingFence := func(reason error) error {
		if !pendingFence {
			return nil
		}
		err := fenceStore.ReleaseSessionMigrationSourceLockFence(context.WithoutCancel(r.Context()), req.MigrationID, reason.Error())
		if err != nil {
			resp.BlockedReasons = append(resp.BlockedReasons, "source_lock_fence_release_failed")
		}
		return err
	}
	if pendingFence && strings.TrimSpace(provisional.SourceSessionID) != "" {
		if drainErr := s.cancelCompleteTurnSourceWorkers(provisional.SourceSessionID, 1); drainErr != nil {
			releaseErr := releasePendingFence(drainErr)
			stop("source_worker_drain_failed", drainErr, releaseErr)
			return
		}
	}
	var result *store.SessionMigrationSourceLockResult
	err = s.sessionMigrationWithExclusiveVectorFence(r.Context(), func(rawVector vector.VectorStore) error {
		parity, verifyErr := s.sessionMigrationRevalidateCurrentTargetWithVector(
			r.Context(), req.MigrationID, store.SessionMigrationProofOperationSourceLock, rawVector,
		)
		if verifyErr != nil {
			return verifyErr
		}
		if parity == nil || !parity.Verified {
			return &store.SessionMigrationBlockerError{
				Code: "current_vector_id_drift", Phase: "source_lock",
			}
		}
		var lockErr error
		result, lockErr = lockStore.LockSessionMigrationSource(r.Context(), req.MigrationID, req.Reason)
		return lockErr
	})
	if err != nil {
		releaseErr := releasePendingFence(err)
		if reason := sessionMigrationRefusal(err); reason != "" {
			stop(reason, releaseErr)
			return
		}
		writeInternalError(w, errors.Join(err, releaseErr).Error())
		return
	}
	resp.MigrationID = result.MigrationID
	resp.SourceSessionID = result.SourceSessionID
	resp.TargetSessionID = result.TargetSessionID
	resp.SourceLocked = result.Lock.Locked
	resp.ReadyForLive = result.ReadyForLive
	resp.Lock = sessionMigrationLockPayload(&result.Lock)
	writeJSON(w, http.StatusOK, resp)
}

type sessionMigrationRollbackRequest struct {
	MigrationID int64  `json:"migration_id"`
	Reason      string `json:"reason"`
}

type sessionMigrationRollbackResponse struct {
	Status                       string                        `json:"status"`
	ContractVersion              string                        `json:"contract_version"`
	MigrationID                  int64                         `json:"migration_id"`
	MigrationStatus              string                        `json:"migration_status"`
	SourceSessionID              string                        `json:"source_session_id"`
	TargetSessionID              string                        `json:"target_session_id"`
	WriteAttempted               bool                          `json:"write_attempted"`
	VectorWriteAttempted         bool                          `json:"vector_write_attempted"`
	LLMCallAttempted             bool                          `json:"llm_call_attempted"`
	RolledBack                   bool                          `json:"rolled_back"`
	SourceUnlocked               bool                          `json:"source_unlocked"`
	ReadyForLive                 bool                          `json:"ready_for_live"`
	RowsDeleted                  sessionMigrationPreviewCounts `json:"rows_deleted"`
	RowMapCount                  int                           `json:"row_map_count"`
	TargetVectorDocumentsDeleted int                           `json:"target_vector_documents_deleted"`
	Blocked                      bool                          `json:"blocked"`
	BlockedReasons               []string                      `json:"blocked_reasons"`
	Warnings                     []string                      `json:"warnings"`
	Errors                       []string                      `json:"errors"`
	GeneratedAt                  string                        `json:"generated_at"`
}

func (s *Server) handleSessionMigrateRollback(w http.ResponseWriter, r *http.Request) {
	var req sessionMigrationRollbackRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, CodeBadRequest, err.Error())
		return
	}
	if req.MigrationID <= 0 {
		writeError(w, http.StatusBadRequest, CodeBadRequest, "migration_id must be positive")
		return
	}
	resp := sessionMigrationRollbackResponse{
		Status:               "ok",
		ContractVersion:      sessionMigrationRollbackVersion,
		MigrationID:          req.MigrationID,
		WriteAttempted:       false,
		VectorWriteAttempted: false,
		LLMCallAttempted:     false,
		GeneratedAt:          time.Now().UTC().Format(time.RFC3339),
	}
	stop := func(reason string, errs ...error) {
		resp.Blocked = true
		resp.BlockedReasons = append(resp.BlockedReasons, reason)
		resp.Errors = appendErrorTexts(resp.Errors, errs...)
		writeJSON(w, http.StatusOK, resp)
	}
	refused := func(err error) {
		if reason := sessionMigrationRefusal(err); reason != "" {
			stop(reason)
			return
		}
		writeInternalError(w, err.Error())
	}
	recoveryStore, ok := s.Store.(store.SessionMigrationRecoveryStore)
	if !ok {
		stop("session_migration_recovery_store_unavailable")
		return
	}
	migrationVectorStore, ok := s.Store.(store.SessionMigrationVectorStore)
	if !ok {
		stop("session_migration_vector_store_unavailable")
		return
	}
	// The store refuses this too, but only after the vectors of what is by then
	// the only copy would be gone.
	preview, err := recoveryStore.PreviewSessionMigrationSourceCleanup(r.Context(), req.MigrationID)
	if err != nil {
		refused(err)
		return
	}
	if preview.Status == "source_cleaned" || preview.Status == "cleanup_completed" {
		resp.MigrationStatus = preview.Status
		resp.SourceSessionID, resp.TargetSessionID = preview.SourceSessionID, preview.TargetSessionID
		stop("migration_source_already_cleaned")
		return
	}
	vectorDocs, err := migrationVectorStore.ListSessionMigrationVectorDocuments(r.Context(), req.MigrationID)
	if err != nil {
		refused(err)
		return
	}
	if vectorIDs := sessionMigrationUniqueVectorIDs(vectorDocs); len(vectorIDs) > 0 {
		if reason, err := s.vectorsUnavailable(); reason != "" {
			stop(reason, err)
			return
		}
		documentDeleter, ok := s.Vector.(vector.DocumentDeleter)
		if !ok {
			stop("vector_document_delete_unavailable")
			return
		}
		resp.VectorWriteAttempted = true
		if err := documentDeleter.DeleteDocuments(r.Context(), vectorIDs); err != nil {
			resp.Errors = append(resp.Errors, err.Error())
			writeJSON(w, http.StatusOK, resp)
			return
		}
		resp.TargetVectorDocumentsDeleted = len(vectorIDs)
	}

	result, err := recoveryStore.RollbackSessionMigration(r.Context(), req.MigrationID, strings.TrimSpace(req.Reason))
	if err != nil {
		refused(err)
		return
	}
	resp.WriteAttempted = true
	resp.RolledBack = result.Status == "rolled_back"
	resp.MigrationStatus = result.Status
	resp.SourceSessionID = result.SourceSessionID
	resp.TargetSessionID = result.TargetSessionID
	resp.SourceUnlocked = result.SourceUnlocked
	resp.ReadyForLive = result.ReadyForLive
	resp.RowsDeleted = sessionMigrationCountsFromStore(result.Counts)
	resp.RowMapCount = result.RowMapCount
	writeJSON(w, http.StatusOK, resp)
}

type sessionMigrationCleanupSourceRequest struct {
	MigrationID          int64  `json:"migration_id"`
	Reason               string `json:"reason"`
	DryRun               bool   `json:"dry_run"`
	ConfirmSourceCleanup bool   `json:"confirm_source_cleanup"`
}

type sessionMigrationCleanupSourceResponse struct {
	Status               string                        `json:"status"`
	ContractVersion      string                        `json:"contract_version"`
	MigrationID          int64                         `json:"migration_id"`
	MigrationStatus      string                        `json:"migration_status"`
	SourceSessionID      string                        `json:"source_session_id"`
	TargetSessionID      string                        `json:"target_session_id"`
	DryRun               bool                          `json:"dry_run"`
	WriteAttempted       bool                          `json:"write_attempted"`
	VectorWriteAttempted bool                          `json:"vector_write_attempted"`
	LLMCallAttempted     bool                          `json:"llm_call_attempted"`
	SourceLocked         bool                          `json:"source_locked"`
	SourceCleaned        bool                          `json:"source_cleaned"`
	CleanupPrepared      bool                          `json:"cleanup_prepared"`
	ReadyForCleanup      bool                          `json:"ready_for_cleanup"`
	ReadyForLive         bool                          `json:"ready_for_live"`
	SourceRows           sessionMigrationPreviewCounts `json:"source_rows"`
	SourceVectors        int                           `json:"source_vectors"`
	Blocked              bool                          `json:"blocked"`
	BlockedReasons       []string                      `json:"blocked_reasons"`
	Warnings             []string                      `json:"warnings"`
	Errors               []string                      `json:"errors"`
	GeneratedAt          string                        `json:"generated_at"`
}

type sessionMigrationCleanupPreparer interface {
	PrepareSessionMigrationSourceCleanup(ctx context.Context, migrationID int64, reason string) (*store.SessionMigrationCleanupPreview, error)
	MarkSessionMigrationSourceVectorCleanup(ctx context.Context, migrationID int64) error
}

func (s *Server) sessionMigrationSourceLock(ctx context.Context, sessionID string) (*store.SessionMigrationLock, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || s.Store == nil {
		return nil, nil
	}
	lockStore, ok := s.Store.(store.SessionMigrationSourceLockStore)
	if !ok {
		return nil, nil
	}
	lock, err := lockStore.GetSessionMigrationSourceLock(ctx, sessionID)
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrNotEnabled) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if lock == nil || !lock.Locked {
		return nil, nil
	}
	return lock, nil
}

func sessionMigrationLockPayload(lock *store.SessionMigrationLock) map[string]any {
	return map[string]any{
		"migration_id":      lock.MigrationID,
		"source_session_id": lock.SourceSessionID,
		"target_session_id": lock.TargetSessionID,
		"locked":            lock.Locked,
		"lock_status":       lock.LockStatus,
		"reason":            lock.Reason,
		"locked_at":         lock.LockedAt.UTC().Format(time.RFC3339),
	}
}

// rowsIn counts the rows that were read. Rows of a kind that this store does
// not keep are none.
func rowsIn[T any](items []T, err error) (int, error) {
	if errors.Is(err, store.ErrNotEnabled) {
		return 0, nil
	}
	return len(items), err
}

func (s *Server) sessionMigrationPreviewCounts(ctx context.Context, sessionID string) (sessionMigrationPreviewCounts, error) {
	counts := sessionMigrationPreviewCounts{}
	if strings.TrimSpace(sessionID) == "" || s.Store == nil {
		return counts, nil
	}
	outline := store.WithRowOutline(ctx)
	var chatLogs []store.ChatLog
	var bindings []store.SessionReferenceBinding
	references, _ := s.Store.(store.ReferenceLibraryStore)
	for _, kind := range []struct {
		table string
		count *int
		read  func() (int, error)
	}{
		{"chat_logs", &counts.ChatLogs, func() (_ int, err error) {
			chatLogs, err = s.Store.ListChatLogs(outline, sessionID, 0, 0)
			return rowsIn(chatLogs, err)
		}},
		{"effective_input_logs", &counts.EffectiveInputs, func() (int, error) {
			inputs, ok := s.Store.(store.EffectiveInputListStore)
			if !ok {
				return 0, nil
			}
			return rowsIn(inputs.ListEffectiveInputs(outline, sessionID, 0, 0))
		}},
		{"memories", &counts.Memories, func() (int, error) { return rowsIn(s.Store.ListMemories(outline, sessionID, 0, 0)) }},
		{"direct_evidence", &counts.DirectEvidence, func() (int, error) { return rowsIn(s.Store.ListEvidence(outline, sessionID)) }},
		{"kg_triples", &counts.KGTriples, func() (int, error) { return rowsIn(s.Store.ListKGTriples(outline, sessionID)) }},
		{"episodes", &counts.Episodes, func() (int, error) {
			return rowsIn(s.Store.ListEpisodeSummaries(outline, sessionID, 100000, 0, 0))
		}},
		{"subjective_entity_memories", &counts.SubjectiveEntityMemories, func() (int, error) {
			subjective, ok := s.Store.(store.ProtagonistEntityMemoryStore)
			if !ok {
				return 0, nil
			}
			return rowsIn(subjective.ListProtagonistEntityMemories(ctx, store.ProtagonistEntityMemoryFilter{SourceChatSessionID: sessionID}))
		}},
		{"session_reference_bindings", &counts.ReferenceBindings, func() (_ int, err error) {
			if references == nil {
				return 0, nil
			}
			bindings, err = references.ListSessionReferenceBindings(ctx, sessionID, false)
			return rowsIn(bindings, err)
		}},
		{"session_reference_runtime", &counts.ReferenceRuntimes, func() (int, error) {
			found := 0
			for _, binding := range bindings {
				switch _, err := references.GetSessionReferenceRuntime(ctx, binding.BindingID); {
				case err == nil:
					found++
				case !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrNotEnabled):
					return 0, err
				}
			}
			return found, nil
		}},
	} {
		var err error
		if *kind.count, err = kind.read(); err != nil {
			return counts, fmt.Errorf("%s read failed: %w", kind.table, err)
		}
	}

	counts.CanonicalTotal = counts.ChatLogs + counts.EffectiveInputs + counts.Memories + counts.DirectEvidence + counts.KGTriples + counts.Episodes
	counts.CanonicalAndSubjectiveTotal = counts.CanonicalTotal + counts.SubjectiveEntityMemories
	if counts.CanonicalAndSubjectiveTotal == 1 && len(chatLogs) == 1 {
		row := chatLogs[0]
		counts.ReplaceableStarterOnly = row.TurnIndex == 0 && strings.EqualFold(strings.TrimSpace(row.Role), "assistant")
	}
	return counts, nil
}

func (s *Server) sessionMigrationValidate(ctx context.Context, sourceID, targetID, mode string) ([]string, []string, sessionMigrationPreviewCounts, sessionMigrationPreviewCounts, sessionMigrationChromaPreview, store.SessionMigrationOccupancy, error) {
	blockedReasons := []string{}
	warnings := []string{}
	if sourceID == "" {
		blockedReasons = append(blockedReasons, "source_session_id_required")
	}
	if targetID == "" {
		blockedReasons = append(blockedReasons, "target_session_id_required")
	}
	if sourceID != "" && targetID != "" && sourceID == targetID {
		blockedReasons = append(blockedReasons, "source_target_must_differ")
	}
	if !sessionMigrationModeSupported(mode) {
		blockedReasons = append(blockedReasons, "unsupported_mode")
		warnings = append(warnings, "supported_modes: "+sessionMigrationSupportedModesText())
	}

	sourceCounts, sourceErr := s.sessionMigrationPreviewCounts(ctx, sourceID)
	if sourceErr != nil {
		return nil, nil, sessionMigrationPreviewCounts{}, sessionMigrationPreviewCounts{}, sessionMigrationChromaPreview{}, store.SessionMigrationOccupancy{}, sourceErr
	}
	targetCounts, targetErr := s.sessionMigrationPreviewCounts(ctx, targetID)
	if targetErr != nil {
		return nil, nil, sessionMigrationPreviewCounts{}, sessionMigrationPreviewCounts{}, sessionMigrationChromaPreview{}, store.SessionMigrationOccupancy{}, targetErr
	}

	chroma := s.sessionMigrationPreviewChroma(ctx, sourceID, targetID)
	warnings = append(warnings, chroma.Errors...)
	sourceCounts.ChromaVectors = chroma.SourceVectors
	targetCounts.ChromaVectors = chroma.TargetVectors
	targetOccupancy := store.SessionMigrationOccupancy{DirectTableCounts: map[string]int{}, BlockingTables: map[string]int{}}
	if targetID != "" {
		migrationStore, ok := s.Store.(store.SessionMigrationStore)
		if !ok {
			blockedReasons = append(blockedReasons, "session_migration_store_unavailable")
		} else {
			var occupancyErr error
			targetOccupancy, occupancyErr = migrationStore.InspectSessionMigrationOccupancy(ctx, targetID)
			if occupancyErr != nil {
				return nil, nil, sessionMigrationPreviewCounts{}, sessionMigrationPreviewCounts{}, sessionMigrationChromaPreview{}, store.SessionMigrationOccupancy{}, occupancyErr
			}
		}
	}
	if targetOccupancy.DirectTableCounts == nil {
		targetOccupancy.DirectTableCounts = map[string]int{}
	}
	if targetOccupancy.BlockingTables == nil {
		targetOccupancy.BlockingTables = map[string]int{}
	}
	targetCounts.ReplaceableStarterOnly = targetOccupancy.ReplaceableStarterOnly
	if count := targetOccupancy.DirectTableCounts["session_reference_bindings"]; count > targetCounts.ReferenceBindings {
		targetCounts.ReferenceBindings = count
	}

	if sourceID != "" && sourceCounts.CanonicalAndSubjectiveTotal == 0 {
		blockedReasons = append(blockedReasons, "source_session_has_no_archive_data")
	}
	if targetID != "" && (len(targetOccupancy.BlockingTables) > 0 || chroma.TargetVectors > 0) {
		blockedReasons = append(blockedReasons, "target_session_not_empty")
	}
	if targetOccupancy.BlockingTables["session_reference_bindings"] > 0 {
		blockedReasons = append(blockedReasons, "target_reference_bindings_not_empty")
	}
	if targetOccupancy.BlockingTables["memory_reprocessing_jobs"] > 0 || targetOccupancy.BlockingTables["memory_vector_outbox"] > 0 {
		blockedReasons = append(blockedReasons, "target_background_jobs_not_empty")
	}
	if chroma.TargetVectors > 0 {
		blockedReasons = append(blockedReasons, "target_chroma_vectors_not_empty")
	}
	if targetOccupancy.ReplaceableStarterOnly {
		warnings = append(warnings, "target_starter_turn_zero_will_be_replaced")
	}
	if sourceCounts.CanonicalAndSubjectiveTotal == 0 && chroma.SourceVectors > 0 {
		warnings = append(warnings, "source_vectors_exist_without_canonical_rows")
	}
	return blockedReasons, warnings, sourceCounts, targetCounts, chroma, targetOccupancy, nil
}

func sessionMigrationCountsFromStore(in store.SessionMigrationArtifactCounts) sessionMigrationPreviewCounts {
	return sessionMigrationPreviewCounts{
		ChatLogs:                    in.ChatLogs,
		EffectiveInputs:             in.EffectiveInputs,
		Memories:                    in.Memories,
		DirectEvidence:              in.DirectEvidence,
		KGTriples:                   in.KGTriples,
		Episodes:                    in.Episodes,
		SubjectiveEntityMemories:    in.SubjectiveEntityMemories,
		ReferenceBindings:           in.ReferenceBindings,
		ReferenceRuntimes:           in.ReferenceRuntimes,
		CanonicalTotal:              in.CanonicalTotal,
		CanonicalAndSubjectiveTotal: in.CanonicalAndSubjectiveTotal,
		ReplaceableStarterOnly:      in.ReplaceableStarterOnly,
	}
}

func sessionMigrationModeSupported(mode string) bool {
	switch strings.TrimSpace(mode) {
	case sessionMigrationModeCopyLock, sessionMigrationModeCopyKeep:
		return true
	default:
		return false
	}
}

func sessionMigrationSupportedModesText() string {
	return sessionMigrationModeCopyLock + "," + sessionMigrationModeCopyKeep
}

func sessionMigrationUniqueVectorIDs(docs []store.SessionMigrationVectorDocument) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, doc := range docs {
		ids := []string{strings.TrimSpace(doc.ID)}
		tier := strings.TrimSpace(doc.Tier)
		sourceRowID := strings.TrimSpace(doc.SourceRowID)
		if tier != "" && sourceRowID != "" {
			ids = append(ids, tier+":"+sourceRowID)
		}
		for _, id := range ids {
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func (s *Server) sessionMigrationPreviewChroma(ctx context.Context, sourceID, targetID string) sessionMigrationChromaPreview {
	out := sessionMigrationChromaPreview{
		Status:              "ok",
		CountAttempted:      true,
		WriteAttempted:      false,
		RequiredForComplete: true,
	}
	if strings.TrimSpace(s.Cfg.ChromaEndpoint) == "" {
		out.Status = "shadow"
		out.Errors = append(out.Errors, "chroma_endpoint_not_configured: complete migration will require ChromaDB")
	}
	if s.VectorOpenError != nil {
		out.Status = "unavailable"
		out.Errors = append(out.Errors, "chroma_open_error: "+s.VectorOpenError.Error())
	}
	if s.Vector == nil {
		out.Status = "unavailable"
		out.CountAttempted = false
		out.Errors = append(out.Errors, "chroma_count_unavailable: vector store is not configured")
		return out
	}
	if strings.TrimSpace(sourceID) != "" {
		count, err := s.Vector.Count(ctx, sourceID)
		if err != nil {
			out.Status = "unavailable"
			out.Errors = append(out.Errors, "source_chroma_count_unavailable: "+err.Error())
		} else {
			out.SourceVectors = count
		}
	}
	if strings.TrimSpace(targetID) != "" {
		count, err := s.Vector.Count(ctx, targetID)
		if err != nil {
			out.Status = "unavailable"
			out.Errors = append(out.Errors, "target_chroma_count_unavailable: "+err.Error())
		} else {
			out.TargetVectors = count
		}
	}
	return out
}

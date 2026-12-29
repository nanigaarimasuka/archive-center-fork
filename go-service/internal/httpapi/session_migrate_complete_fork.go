package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// handleSessionMigrateComplete copies a session into another one, or goes on
// with a copy that was started before.
func (s *Server) handleSessionMigrateComplete(w http.ResponseWriter, r *http.Request) {
	var req sessionMigrationCompleteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, CodeBadRequest, err.Error())
		return
	}
	response, err := s.completeSessionMigration(r.Context(), newSessionMigrationStoreRequest(req))
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, response)
}

func newSessionMigrationStoreRequest(req sessionMigrationCompleteRequest) store.SessionMigrationCompleteRequest {
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = sessionMigrationModeCopyLock
	}
	return store.SessionMigrationCompleteRequest{
		SourceSessionID: strings.TrimSpace(req.SourceSessionID),
		TargetSessionID: strings.TrimSpace(req.TargetSessionID),
		Mode:            mode,
		OperatorNote:    strings.TrimSpace(req.OperatorNote),
		RebuildPublicProjection: func(extractionJSON, storedEvidence string) string {
			projection := buildPublicMemoryProjection(parseJSONMap(extractionJSON), storedEvidence)
			if !projection.Eligible {
				return ""
			}
			return projection.SearchText.Text
		},
	}
}

func (s *Server) completeSessionMigration(ctx context.Context, req store.SessionMigrationCompleteRequest) (sessionMigrationCompleteResponse, error) {
	none := sessionMigrationCompleteResponse{}
	migrationStore, hasStore := s.Store.(store.SessionMigrationStore)
	var resume *store.SessionMigrationResumeContext
	if hasStore {
		var err error
		resume, err = migrationStore.GetSessionMigrationResumeContext(ctx, req)
		if errors.Is(err, store.ErrNotFound) {
			resume = nil
		} else if err != nil {
			return none, err
		}
	}
	blockedReasons, warnings, sourceCounts, targetCounts, _, occupancy, err := s.sessionMigrationValidate(ctx, req.SourceSessionID, req.TargetSessionID, req.Mode)
	if err != nil {
		return none, err
	}
	if resume != nil {
		blockedReasons = slices.DeleteFunc(blockedReasons, func(reason string) bool {
			return sessionMigrationExpectedOnResume(reason, resume.Status)
		})
	}

	response := newSessionMigrationResponse(req, sourceCounts, warnings)
	blocked := func(reasons ...string) (sessionMigrationCompleteResponse, error) {
		response.Blocked, response.BlockedReasons = true, reasons
		return response, nil
	}
	describeTarget := func() {
		response.TargetCounts = targetCounts
		response.TargetTableCounts, response.BlockedArtifacts = occupancy.DirectTableCounts, occupancy.BlockingTables
	}
	switch {
	case len(blockedReasons) > 0:
		describeTarget()
		return blocked(blockedReasons...)
	case !response.ManifestExecutorComplete || len(response.ReleaseBlockers) > 0:
		return blocked("session_migration_manifest_executor_incomplete")
	case !hasStore:
		response.Warnings = append(response.Warnings, "complete migration requires MariaDB authority store")
		return blocked("session_migration_store_unavailable")
	}

	result, err := s.runSessionMigration(ctx, migrationStore, req, resume)
	var blocker *store.SessionMigrationBlockerError
	if errors.As(err, &blocker) {
		if blocker.Table != "" && blocker.Count > 0 {
			occupancy.BlockingTables = map[string]int{blocker.Table: blocker.Count}
		}
		describeTarget()
		if resume != nil {
			response.MigrationID, response.MigrationStatus = resume.MigrationID, resume.Status
		}
		return blocked(blocker.Code)
	}
	if err != nil {
		return none, err
	}
	response.Warnings = append(append([]string{}, warnings...), s.finishSessionMigration(req, resume, result)...)
	response.describeResult(result)
	return response, nil
}

// sessionMigrationExpectedOnResume reports whether a reason not to start a
// migration is what a started one leaves behind.
func sessionMigrationExpectedOnResume(reason, status string) bool {
	switch reason {
	case "target_session_not_empty", "target_reference_bindings_not_empty",
		"target_background_jobs_not_empty", "target_chroma_vectors_not_empty":
		return true
	case "source_session_has_no_archive_data":
		return status == "source_cleaned"
	}
	return false
}

// runSessionMigration copies the session. A migration past its copy goes on
// only while the target's vectors are still those it was verified with.
func (s *Server) runSessionMigration(ctx context.Context, migrationStore store.SessionMigrationStore, req store.SessionMigrationCompleteRequest, resume *store.SessionMigrationResumeContext) (result *store.SessionMigrationCompleteResult, err error) {
	if resume == nil || resume.Status == "copied" {
		return migrationStore.CompleteSessionMigration(ctx, req)
	}
	err = s.sessionMigrationWithExclusiveVectorFence(ctx, func(rawVector vector.VectorStore) error {
		parity, err := s.sessionMigrationRevalidateCurrentTargetWithVector(
			ctx, resume.MigrationID, store.SessionMigrationProofOperationResume, rawVector,
		)
		if err != nil {
			return err
		}
		if parity == nil || !parity.Verified {
			return &store.SessionMigrationBlockerError{Code: "current_vector_id_drift", Phase: "resume"}
		}
		result, err = migrationStore.CompleteSessionMigration(ctx, req)
		return err
	})
	return result, err
}

// finishSessionMigration copies the settings kept outside the database and
// returns what the operator should know about the copy.
func (s *Server) finishSessionMigration(req store.SessionMigrationCompleteRequest, resume *store.SessionMigrationResumeContext, result *store.SessionMigrationCompleteResult) []string {
	warnings := []string{}
	// Settings are optional service data. A successful canonical copy remains
	// successful if this separate local file cannot be copied; disclose the
	// incomplete settings step without resetting a resumed target's edits.
	if resume == nil {
		if _, err := s.copyBodyTrackingConfig(req.SourceSessionID, req.TargetSessionID, result.EntityIDMap); err != nil {
			warnings = append(warnings, "body_tracking_settings_copy_failed: "+err.Error())
		}
	}
	if result.Status != "copied" {
		return append(warnings, "resume_current_state_revalidated")
	}
	return append(warnings,
		"copy_phase_only: target is not live-complete",
		store.SessionMigrationManifestParityUnverifiedReason,
		"chroma_reindex_pending: vector parity is necessary but not sufficient for source lock",
	)
}

// newSessionMigrationResponse is the answer before anything is written.
func newSessionMigrationResponse(req store.SessionMigrationCompleteRequest, counts sessionMigrationPreviewCounts, warnings []string) sessionMigrationCompleteResponse {
	direct, indirect, implemented := store.SessionMigrationManifestSummary()
	return sessionMigrationCompleteResponse{
		Status:                   "ok",
		ContractVersion:          sessionMigrationCompleteVersion,
		SourceSessionID:          req.SourceSessionID,
		TargetSessionID:          req.TargetSessionID,
		Mode:                     req.Mode,
		Counts:                   counts,
		ManifestVersion:          store.SessionMigrationManifestVersion,
		ManifestDirectTables:     direct,
		ManifestIndirectTables:   indirect,
		ManifestExecutorComplete: implemented == direct+indirect,
		ReleaseBlocked:           true,
		ReleaseBlockers:          store.SessionMigrationManifestReleaseBlockers(),
		BlockedReasons:           []string{},
		Warnings:                 warnings,
		GeneratedAt:              time.Now().UTC().Format(time.RFC3339),
	}
}

func (response *sessionMigrationCompleteResponse) describeResult(result *store.SessionMigrationCompleteResult) {
	response.WriteAttempted = true
	response.MigrationID, response.MigrationStatus = result.MigrationID, result.Status
	response.SourceSessionID, response.TargetSessionID = result.SourceSessionID, result.TargetSessionID
	response.Mode = result.Mode
	response.Counts = sessionMigrationCountsFromStore(result.Counts)
	response.RowMapCount = result.RowMapCount
	response.SourceLocked = result.SourceLocked
	response.ChromaReindexRequired = result.ChromaReindexRequired
	response.ReadyForLive = result.ReadyForLive
	response.TargetStarterReplaced = result.TargetStarterReplaced
	response.GeneratedAt = time.Now().UTC().Format(time.RFC3339)
}

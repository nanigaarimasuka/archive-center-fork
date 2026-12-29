package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// handleSessionMigrateCleanupSource deletes the session a migration copied
// from, once its copy is known to be complete.
func (s *Server) handleSessionMigrateCleanupSource(w http.ResponseWriter, r *http.Request) {
	var req sessionMigrationCleanupSourceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, CodeBadRequest, err.Error())
		return
	}
	if req.MigrationID <= 0 {
		writeError(w, http.StatusBadRequest, CodeBadRequest, "migration_id must be positive")
		return
	}
	cleanup := &sessionMigrationCleanup{
		server: s, migrationID: req.MigrationID, reason: strings.TrimSpace(req.Reason),
		resp: sessionMigrationCleanupSourceResponse{
			Status:          "ok",
			ContractVersion: sessionMigrationCleanupVersion,
			MigrationID:     req.MigrationID,
			DryRun:          req.DryRun || !req.ConfirmSourceCleanup,
			GeneratedAt:     time.Now().UTC().Format(time.RFC3339),
		},
	}
	if err := cleanup.run(r.Context()); err != nil {
		writeInternalError(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, cleanup.resp)
}

// sessionMigrationCleanup is one request to clean up a source session. Its
// steps note in the response why they went no further; an error they return is
// one the response cannot describe.
type sessionMigrationCleanup struct {
	server      *Server
	migrationID int64
	reason      string
	resp        sessionMigrationCleanupSourceResponse
}

func (cleanup *sessionMigrationCleanup) run(ctx context.Context) error {
	recovery, ok := cleanup.server.Store.(store.SessionMigrationRecoveryStore)
	if !ok {
		cleanup.block("session_migration_recovery_store_unavailable")
		return nil
	}
	if err := cleanup.preview(ctx, recovery); err != nil || cleanup.resp.Blocked || cleanup.resp.DryRun {
		return err
	}
	if reason, err := cleanup.server.vectorsUnavailable(); reason != "" {
		cleanup.block(reason, err)
		return nil
	}
	preparer, ok := recovery.(sessionMigrationCleanupPreparer)
	if !ok {
		cleanup.block("session_migration_cleanup_prepare_store_unavailable")
		return nil
	}
	// No vector may change between the checks of the copy and the deletion.
	var err error
	fenceErr := cleanup.server.sessionMigrationWithExclusiveVectorFence(ctx, func(vectors vector.VectorStore) error {
		err = cleanup.deleteSource(ctx, recovery, preparer, vectors)
		return nil
	})
	if fenceErr != nil {
		cleanup.blockByError(fenceErr, "current_vector_mutation_fence_failed")
	}
	return err
}

// block notes why the source cannot be cleaned up now.
func (cleanup *sessionMigrationCleanup) block(reason string, errs ...error) {
	cleanup.resp.Blocked, cleanup.resp.ReadyForCleanup = true, false
	cleanup.resp.BlockedReasons = append(cleanup.resp.BlockedReasons, reason)
	for _, err := range errs {
		if err != nil {
			cleanup.resp.Errors = append(cleanup.resp.Errors, err.Error())
		}
	}
}

// blockByError uses the reason the error names, or else the one given.
func (cleanup *sessionMigrationCleanup) blockByError(err error, otherwise string) {
	var blocker *store.SessionMigrationBlockerError
	if errors.As(err, &blocker) {
		cleanup.block(blocker.Code)
	} else {
		cleanup.block(otherwise, err)
	}
}

// refused notes a refusal of the store that leaves the readiness as it was.
func (cleanup *sessionMigrationCleanup) refused(reason string) {
	cleanup.resp.Blocked = true
	cleanup.resp.BlockedReasons = append(cleanup.resp.BlockedReasons, reason)
}

// vectorsUnavailable is why the vectors cannot be changed, if they cannot.
func (s *Server) vectorsUnavailable() (string, error) {
	switch {
	case s.Vector == nil:
		return "vector_store_unavailable", nil
	case strings.TrimSpace(s.Cfg.ChromaEndpoint) == "":
		return "chroma_endpoint_not_configured", nil
	case s.VectorOpenError != nil:
		return "chroma_open_error", s.VectorOpenError
	}
	return "", nil
}

func (cleanup *sessionMigrationCleanup) preview(ctx context.Context, recovery store.SessionMigrationRecoveryStore) error {
	preview, err := recovery.PreviewSessionMigrationSourceCleanup(ctx, cleanup.migrationID)
	if errors.Is(err, store.ErrNotFound) {
		cleanup.refused("migration_not_found")
		return nil
	}
	if err != nil {
		return err
	}
	cleanup.describe(preview)
	if vectors := cleanup.server.Vector; vectors != nil && strings.TrimSpace(preview.SourceSessionID) != "" {
		count, err := vectors.Count(ctx, preview.SourceSessionID)
		if err != nil {
			cleanup.resp.Warnings = append(cleanup.resp.Warnings, "source_chroma_count_unavailable: "+err.Error())
		} else {
			cleanup.resp.SourceVectors = count
		}
	}
	return nil
}

func (cleanup *sessionMigrationCleanup) describe(preview *store.SessionMigrationCleanupPreview) {
	resp := &cleanup.resp
	resp.MigrationStatus = preview.Status
	resp.SourceSessionID, resp.TargetSessionID = preview.SourceSessionID, preview.TargetSessionID
	resp.SourceLocked, resp.ReadyForCleanup = preview.SourceLocked, preview.ReadyForCleanup
	resp.SourceRows = sessionMigrationCountsFromStore(preview.Counts)
	resp.Blocked = len(preview.BlockedReasons) > 0
	resp.BlockedReasons = append(resp.BlockedReasons, preview.BlockedReasons...)
}

// deleteSource deletes the vectors of the source and then its rows. The copy is
// checked before each, and each step is recorded so that a cleanup that stops
// in between can go on later.
func (cleanup *sessionMigrationCleanup) deleteSource(ctx context.Context, recovery store.SessionMigrationRecoveryStore, preparer sessionMigrationCleanupPreparer, vectors vector.VectorStore) error {
	parity, err := cleanup.server.sessionMigrationRevalidateCurrentTargetWithVector(ctx, cleanup.migrationID, store.SessionMigrationProofOperationCleanupPrepare, vectors)
	var blocker *store.SessionMigrationBlockerError
	if err != nil && !errors.As(err, &blocker) {
		return err
	}
	if !cleanup.copyVerified(parity, err) {
		return nil
	}

	prepared, err := preparer.PrepareSessionMigrationSourceCleanup(ctx, cleanup.migrationID, cleanup.reason)
	if errors.Is(err, store.ErrNotFound) {
		cleanup.refused("migration_not_found")
		return nil
	}
	if err != nil {
		return err
	}
	cleanup.describe(prepared)
	if !prepared.ReadyForCleanup || cleanup.resp.Blocked {
		cleanup.resp.Blocked = true
		return nil
	}
	cleanup.resp.CleanupPrepared = true

	cleanup.resp.VectorWriteAttempted = true
	if err := vectors.DeleteSession(ctx, prepared.SourceSessionID); err != nil {
		cleanup.resp.Errors = append(cleanup.resp.Errors, err.Error())
		return nil
	}
	if err := preparer.MarkSessionMigrationSourceVectorCleanup(ctx, cleanup.migrationID); err != nil {
		cleanup.block("source_vector_cleanup_mark_failed_recovery_required", err)
		return nil
	}

	parity, err = cleanup.server.sessionMigrationRevalidateCurrentTargetWithVector(ctx, cleanup.migrationID, store.SessionMigrationProofOperationCleanupFinalize, vectors)
	if !cleanup.copyVerified(parity, err) {
		if errors.As(err, &blocker) {
			cleanup.resp.Errors = append(cleanup.resp.Errors, err.Error())
		}
		return nil
	}
	cleanup.deleteRows(ctx, recovery)
	return nil
}

// copyVerified blocks the cleanup unless the check of the copy succeeded.
func (cleanup *sessionMigrationCleanup) copyVerified(parity *store.SessionMigrationVectorParityResult, err error) bool {
	switch {
	case err != nil:
		cleanup.blockByError(err, "current_state_revalidation_failed_recovery_required")
	case parity == nil || !parity.Verified:
		cleanup.block("current_vector_id_drift")
	default:
		return true
	}
	return false
}

func (cleanup *sessionMigrationCleanup) deleteRows(ctx context.Context, recovery store.SessionMigrationRecoveryStore) {
	resp := &cleanup.resp
	resp.WriteAttempted = true
	result, err := recovery.CleanupSessionMigrationSource(ctx, cleanup.migrationID, cleanup.reason)
	switch {
	case errors.Is(err, store.ErrNotFound):
		cleanup.refused("migration_not_found")
	case err != nil && strings.Contains(err.Error(), "blocked:"):
		cleanup.refused(err.Error())
	case err != nil:
		cleanup.block("source_cleanup_finalize_failed_recovery_required", err)
	default:
		resp.MigrationStatus = result.Status
		resp.SourceSessionID, resp.TargetSessionID = result.SourceSessionID, result.TargetSessionID
		resp.SourceRows = sessionMigrationCountsFromStore(result.Counts)
		resp.SourceCleaned, resp.ReadyForLive = result.SourceCleaned, result.ReadyForLive
	}
}

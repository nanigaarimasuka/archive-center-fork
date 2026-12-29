package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// processAcceptedSourceRevisionWithOptions makes the memories of an accepted
// turn: from the critic's stored result when there is one, and otherwise by
// asking the critic. A turn that was replaced meanwhile saves nothing.
func (s *Server) processAcceptedSourceRevisionWithOptions(ctx context.Context, source *store.MemorySourceRevision, extractionCfg completeTurnExtractionConfig, options acceptedSourceDerivationOptions) acceptedSourceDerivationResult {
	if s == nil || s.Store == nil || source == nil {
		return acceptedSourceDerivationResult{State: "terminal", Failure: "accepted_source_revision_missing"}
	}
	sources, ok := s.Store.(store.SourceRevisionStore)
	if !ok {
		return acceptedSourceDerivationResult{State: "terminal", Failure: "source_revision_store_unavailable"}
	}
	processingCtx, release := s.completeTurnStoredSourceProcessingContext(ctx, source)
	defer release()
	d := sourceDerivation{s: s, ctx: ctx, processingCtx: processingCtx, sources: sources, source: source, cfg: extractionCfg}

	lock, err := s.sessionMigrationSourceLock(ctx, source.ChatSessionID)
	if err != nil {
		return d.retry("source_session_migration_lock_read_failed")
	}
	if lock != nil {
		d.result.RetryDelay = memoryWorkerOperationalRetryDelay
		return d.retry("source_session_migration_locked")
	}
	if stopped := d.checkActive(processingCtx); stopped {
		return d.result
	}
	if source.LifecycleState != "active" {
		return d.superseded()
	}
	extraction, stored, failure := storedMemoryAdmissionExtraction(source)
	switch {
	case stored && failure != "":
		return d.retry(failure)
	case stored:
		d.result.CriticTrace = map[string]any{
			"stage":           source.DerivedAdmissionState + "_result_replay",
			"source_revision": source.SourceRevision,
			"stored_index":    source.DerivedIndexVersion,
			"target_index":    memoryAdmissionIndexVersion,
		}
	case options.CommittedReplayOnly:
		return d.end("terminal", "committed_derived_result_missing")
	case !extractionCfg.Critic.hasConfig():
		return d.retry("critic_config_missing")
	default:
		var err error
		if extraction, err = d.askCritic(options.CreateCriticInputSnapshot); err != nil {
			return d.criticFailed(err)
		}
	}
	if stopped := d.checkActive(ctx); stopped {
		return d.result
	}
	return d.save(extraction)
}

type sourceDerivation struct {
	s   *Server
	ctx context.Context
	// processingCtx ends when the turn is replaced.
	processingCtx context.Context
	sources       store.SourceRevisionStore
	source        *store.MemorySourceRevision
	cfg           completeTurnExtractionConfig
	result        acceptedSourceDerivationResult
}

func (d *sourceDerivation) end(state, failure string) acceptedSourceDerivationResult {
	d.result.State, d.result.Failure = state, failure
	return d.result
}

func (d *sourceDerivation) retry(failure string) acceptedSourceDerivationResult {
	return d.end("retryable", failure)
}

func (d *sourceDerivation) superseded() acceptedSourceDerivationResult {
	return d.end("stale_rejected", "CRITIC_RESULT_SUPERSEDED")
}

func (d *sourceDerivation) active(ctx context.Context) (bool, error) {
	return d.sources.IsSourceRevisionActive(ctx, d.source.ChatSessionID, d.source.SourceRevision)
}

// checkActive ends the derivation unless the turn is still the current one.
func (d *sourceDerivation) checkActive(ctx context.Context) (stopped bool) {
	active, err := d.active(ctx)
	if err != nil {
		d.retry("source_revision_recheck_failed")
	} else if !active {
		d.superseded()
	}
	return err != nil || !active
}

func (d *sourceDerivation) askCritic(createInputSnapshot bool) (map[string]any, error) {
	inputPolicy := d.cfg.CriticInputPolicy
	if createInputSnapshot {
		// A resumed normalization keeps its original budget without changing
		// the existing explicit reanalysis/prompt-edit acceptance behavior.
		var storedInput struct {
			InputPolicy *completeTurnCriticInputPolicy `json:"input_policy"`
		}
		if json.Unmarshal([]byte(d.source.CriticInputSnapshotJSON), &storedInput) == nil && storedInput.InputPolicy != nil {
			inputPolicy = *storedInput.InputPolicy
		}
	}
	extraction, trace, err := d.s.runCompleteTurnCriticWithInputPolicy(
		d.processingCtx, d.source.ChatSessionID, d.source.TurnIndex, d.source.UserContent, d.source.AssistantContent,
		nil, nil, d.cfg.Critic, true, inputPolicy,
		completeTurnCriticInputReplay{
			SourceRevision: d.source.SourceRevision,
			SnapshotJSON:   d.source.CriticInputSnapshotJSON,
			SnapshotHash:   d.source.CriticInputSnapshotHash,
			Required:       !createInputSnapshot,
		},
	)
	d.result.CriticTrace = trace
	return extraction, err
}

// criticFailed tells whether to ask the critic again after an error.
func (d *sourceDerivation) criticFailed(err error) acceptedSourceDerivationResult {
	if d.processingCtx.Err() != nil {
		return d.superseded()
	}
	active, activeErr := d.active(d.ctx)
	if activeErr == nil && !active {
		return d.superseded()
	}
	d.result.AuditCriticFailure = activeErr == nil
	d.result.CriticFailure = criticPipelineErrorDetails(err)
	code := strings.TrimSpace(stringFromMap(d.result.CriticFailure, "code"))
	failure := code
	if failure == "" {
		failure = "CRITIC_UNKNOWN_FAILED"
	}
	if preview := strings.TrimSpace(stringFromMap(d.result.CriticTrace, "raw_preview")); preview != "" {
		failure += ": " + truncateRunes(preview, 240)
	}
	if code == "CRITIC_SCHEMA_INVALID" || !boolFromAny(d.result.CriticFailure["retryable"]) {
		return d.end("terminal", failure)
	}
	d.result.RetryDelay = criticReprocessingDelay(d.s.runtimeConfigSnapshot(), d.result.CriticTrace)
	return d.retry(failure)
}

func (d *sourceDerivation) save(extraction map[string]any) acceptedSourceDerivationResult {
	extraction, _ = applyRisuPersonaSubjectiveMemoryRoles(extraction, nil)
	content := strings.TrimSpace(d.source.UserContent + "\n" + d.source.AssistantContent)
	sourceCtx := contextWithStoredMemorySource(d.processingCtx, d.source)
	evidence, _ := d.s.listReplayEvidence(d.processingCtx, d.source)
	d.result.SaveResult = d.s.saveCriticExtractionArtifacts(sourceCtx, d.source.ChatSessionID, d.source.TurnIndex, extraction, content, d.cfg.Embedder, time.Now().UTC(), evidence)
	if d.result.SaveResult.Errors == 0 {
		return d.end("completed", "")
	}
	if d.processingCtx.Err() != nil {
		return d.superseded()
	}
	return d.retry(completeTurnPersistenceFailureSummary(d.s.completeTurnPersistenceDiagnostics(d.result.SaveResult.ErrorDetails)))
}

package store

import (
	"context"
	"sync"
	"time"
)

// dualWriteStore wraps a primary Store and a shadow Store.
// Reads are delegated to primary only. Writes go to primary first,
// then to shadow if primary succeeds. Shadow failures are recorded
// but do not surface as errors to callers.
type dualWriteStore struct {
	primary Store
	shadow  Store

	mu             sync.Mutex
	shadowFailures int64
	shadowLastErr  error
}

// NewDualWriteStore returns a Store that writes to both primary and shadow.
// If shadow is nil it is treated as a no-op shadow.
// If primary is nil it is treated as a no-op primary.
func NewDualWriteStore(primary Store, shadow Store) Store {
	if primary == nil {
		primary = NewNoopStore()
	}
	if shadow == nil {
		shadow = NewNoopStore()
	}
	return &dualWriteStore{
		primary: primary,
		shadow:  shadow,
	}
}

// ShadowStatus returns the number of shadow write failures and the last error.
func (d *dualWriteStore) ShadowStatus() (failures int64, lastErr error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.shadowFailures, d.shadowLastErr
}

func (d *dualWriteStore) recordShadowErr(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.shadowFailures++
	d.shadowLastErr = err
}

func (d *dualWriteStore) SaveChatLog(ctx context.Context, log *ChatLog) error {
	return dualWrite(d, func(s Store) error { return s.SaveChatLog(ctx, log) })
}

func (d *dualWriteStore) ReplaceLogicalTurn(ctx context.Context, replacement LogicalTurnReplacement) error {
	return dualWriteReporting(d, func(s LogicalTurnReplacementStore) error { return s.ReplaceLogicalTurn(ctx, replacement) })
}

func (d *dualWriteStore) RollbackCanonicalTail(ctx context.Context, rollback LogicalTurnRollback) error {
	return dualWriteReporting(d, func(s LogicalTurnReplacementStore) error { return s.RollbackCanonicalTail(ctx, rollback) })
}

func (d *dualWriteStore) ListChatLogs(ctx context.Context, chatSessionID string, fromTurn, toTurn int) ([]ChatLog, error) {
	return d.primary.ListChatLogs(ctx, chatSessionID, fromTurn, toTurn)
}

func (d *dualWriteStore) LatestSessionTurnIndex(ctx context.Context, chatSessionID string) (int, error) {
	return dualRead(d, func(s PrepareTurnRangeStore) (int, error) { return s.LatestSessionTurnIndex(ctx, chatSessionID) })
}

func (d *dualWriteStore) LatestTimelineTurnIndex(ctx context.Context, chatSessionID string) (int, error) {
	return dualRead(d, func(s TimelineTurnIndexStore) (int, error) { return s.LatestTimelineTurnIndex(ctx, chatSessionID) })
}

func (d *dualWriteStore) ListMemoriesRange(ctx context.Context, chatSessionID string, fromTurn, toTurn int, includeIDs []int64) ([]Memory, error) {
	return dualRead(d, func(s PrepareTurnRangeStore) ([]Memory, error) {
		return s.ListMemoriesRange(ctx, chatSessionID, fromTurn, toTurn, includeIDs)
	})
}

func (d *dualWriteStore) ListEvidenceRange(ctx context.Context, chatSessionID string, fromTurn, toTurn int, includeIDs []int64) ([]DirectEvidence, error) {
	return dualRead(d, func(s PrepareTurnRangeStore) ([]DirectEvidence, error) {
		return s.ListEvidenceRange(ctx, chatSessionID, fromTurn, toTurn, includeIDs)
	})
}

func (d *dualWriteStore) ListKGTriplesRange(ctx context.Context, chatSessionID string, fromTurn, toTurn int) ([]KGTriple, error) {
	return dualRead(d, func(s PrepareTurnRangeStore) ([]KGTriple, error) {
		return s.ListKGTriplesRange(ctx, chatSessionID, fromTurn, toTurn)
	})
}

func (d *dualWriteStore) ListCharacterStatesCurrentBefore(ctx context.Context, chatSessionID string, beforeTurn int) ([]CharacterState, error) {
	return dualRead(d, func(s PrepareTurnRangeStore) ([]CharacterState, error) {
		return s.ListCharacterStatesCurrentBefore(ctx, chatSessionID, beforeTurn)
	})
}

func (d *dualWriteStore) ListActiveStatesRange(ctx context.Context, chatSessionID string, fromTurn, toTurn int) ([]ActiveState, error) {
	return dualRead(d, func(s PrepareTurnRangeStore) ([]ActiveState, error) {
		return s.ListActiveStatesRange(ctx, chatSessionID, fromTurn, toTurn)
	})
}

func (d *dualWriteStore) ListCanonicalStateLayersRange(ctx context.Context, chatSessionID string, fromTurn, toTurn int) ([]CanonicalStateLayer, error) {
	return dualRead(d, func(s PrepareTurnRangeStore) ([]CanonicalStateLayer, error) {
		return s.ListCanonicalStateLayersRange(ctx, chatSessionID, fromTurn, toTurn)
	})
}

func (d *dualWriteStore) ReadSessionStateSnapshot(ctx context.Context, chatSessionID string) (*SessionStateSnapshot, error) {
	return dualRead(d, func(s SessionStateSnapshotReader) (*SessionStateSnapshot, error) {
		return s.ReadSessionStateSnapshot(ctx, chatSessionID)
	})
}

func (d *dualWriteStore) SaveEffectiveInput(ctx context.Context, in *EffectiveInput) error {
	return dualWrite(d, func(s Store) error { return s.SaveEffectiveInput(ctx, in) })
}

func (d *dualWriteStore) GetEffectiveInput(ctx context.Context, chatSessionID string, turnIndex int) (*EffectiveInput, error) {
	return d.primary.GetEffectiveInput(ctx, chatSessionID, turnIndex)
}

func (d *dualWriteStore) SaveMemory(ctx context.Context, m *Memory) error {
	return dualWrite(d, func(s Store) error { return s.SaveMemory(ctx, m) })
}

func (d *dualWriteStore) ListMemories(ctx context.Context, chatSessionID string, fromTurn, toTurn int) ([]Memory, error) {
	return d.primary.ListMemories(ctx, chatSessionID, fromTurn, toTurn)
}

func (d *dualWriteStore) UpdateMemoryImportance(ctx context.Context, chatSessionID string, memoryID int64, importance float64) error {
	return dualWrite(d, func(s canUpdateMemoryImportance) error {
		return s.UpdateMemoryImportance(ctx, chatSessionID, memoryID, importance)
	})
}

func (d *dualWriteStore) UpdateMemoryExplorerFields(ctx context.Context, chatSessionID string, memoryID int64, patch MemoryExplorerPatch) error {
	return dualWrite(d, func(s ExplorerMutationStore) error {
		return s.UpdateMemoryExplorerFields(ctx, chatSessionID, memoryID, patch)
	})
}

func (d *dualWriteStore) UpdateKGTripleExplorerFields(ctx context.Context, chatSessionID string, tripleID int64, patch KGTripleExplorerPatch) error {
	return dualWrite(d, func(s ExplorerMutationStore) error {
		return s.UpdateKGTripleExplorerFields(ctx, chatSessionID, tripleID, patch)
	})
}

func (d *dualWriteStore) UpdateDirectEvidenceExplorerFields(ctx context.Context, chatSessionID string, recordID int64, patch DirectEvidenceExplorerPatch) error {
	return dualWrite(d, func(s ExplorerMutationStore) error {
		return s.UpdateDirectEvidenceExplorerFields(ctx, chatSessionID, recordID, patch)
	})
}

func (d *dualWriteStore) DeleteMemoryByID(ctx context.Context, chatSessionID string, memoryID int64) error {
	return dualWrite(d, func(s ExplorerMutationStore) error { return s.DeleteMemoryByID(ctx, chatSessionID, memoryID) })
}

func (d *dualWriteStore) DeleteDirectEvidenceByID(ctx context.Context, chatSessionID string, recordID int64) error {
	return dualWrite(d, func(s ExplorerMutationStore) error { return s.DeleteDirectEvidenceByID(ctx, chatSessionID, recordID) })
}

func (d *dualWriteStore) DeleteKGTripleByID(ctx context.Context, chatSessionID string, tripleID int64) error {
	return dualWrite(d, func(s ExplorerMutationStore) error { return s.DeleteKGTripleByID(ctx, chatSessionID, tripleID) })
}

func (d *dualWriteStore) DeleteCharacterByName(ctx context.Context, chatSessionID string, characterName string) error {
	return dualWrite(d, func(s ExplorerMutationStore) error { return s.DeleteCharacterByName(ctx, chatSessionID, characterName) })
}

func (d *dualWriteStore) SaveEvidence(ctx context.Context, e *DirectEvidence) error {
	return dualWrite(d, func(s Store) error { return s.SaveEvidence(ctx, e) })
}

func (d *dualWriteStore) ListEvidence(ctx context.Context, chatSessionID string) ([]DirectEvidence, error) {
	return d.primary.ListEvidence(ctx, chatSessionID)
}

func (d *dualWriteStore) SaveKGTriple(ctx context.Context, t *KGTriple) error {
	return dualWrite(d, func(s Store) error { return s.SaveKGTriple(ctx, t) })
}

func (d *dualWriteStore) ListKGTriples(ctx context.Context, chatSessionID string) ([]KGTriple, error) {
	return d.primary.ListKGTriples(ctx, chatSessionID)
}

func (d *dualWriteStore) SaveAuditLog(ctx context.Context, a *AuditLog) error {
	return dualWrite(d, func(s Store) error { return s.SaveAuditLog(ctx, a) })
}

func (d *dualWriteStore) ListAuditLogs(ctx context.Context, chatSessionID string, eventType string, limit int) ([]AuditLog, error) {
	return d.primary.ListAuditLogs(ctx, chatSessionID, eventType, limit)
}

func (d *dualWriteStore) SaveCriticFeedback(ctx context.Context, f *CriticFeedback) error {
	return dualWrite(d, func(s Store) error { return s.SaveCriticFeedback(ctx, f) })
}

func (d *dualWriteStore) ListCriticFeedback(ctx context.Context, chatSessionID string, targetType string, targetID int64) ([]CriticFeedback, error) {
	return d.primary.ListCriticFeedback(ctx, chatSessionID, targetType, targetID)
}

func (d *dualWriteStore) SaveCharacterEvent(ctx context.Context, e *CharacterEvent) error {
	return dualWrite(d, func(s Store) error { return s.SaveCharacterEvent(ctx, e) })
}

func (d *dualWriteStore) SaveEntity(ctx context.Context, e *Entity) error {
	return dualWriteEither(d, func(s canSaveEntity) error { return s.SaveEntity(ctx, e) })
}

func (d *dualWriteStore) SaveEntityIdentity(ctx context.Context, item *EntityIdentity) error {
	return dualWriteEither(d, func(s EntityIdentityWriter) error { return s.SaveEntityIdentity(ctx, item) })
}

func (d *dualWriteStore) SaveEntityIdentitySurface(ctx context.Context, item *EntityIdentitySurface) error {
	return dualWriteEither(d, func(s EntityIdentityWriter) error { return s.SaveEntityIdentitySurface(ctx, item) })
}

func (d *dualWriteStore) SaveEntityIdentityArtifactBinding(ctx context.Context, item *EntityIdentityArtifactBinding) error {
	return dualWriteEither(d, func(s EntityIdentityWriter) error { return s.SaveEntityIdentityArtifactBinding(ctx, item) })
}

func (d *dualWriteStore) SaveSpeakerAttribution(ctx context.Context, item *SpeakerAttribution) error {
	return dualWriteEither(d, func(s EntityIdentityWriter) error { return s.SaveSpeakerAttribution(ctx, item) })
}

func (d *dualWriteStore) SaveEntityIdentityLink(ctx context.Context, item *EntityIdentityLink) error {
	return dualWriteEither(d, func(s EntityIdentityLinkWriter) error { return s.SaveEntityIdentityLink(ctx, item) })
}

func (d *dualWriteStore) ResolveReviewedCanonicalEntityID(ctx context.Context, chatSessionID, sourceEntityID string) (string, error) {
	return dualReadEither(d, func(s ReviewedEntityIdentityResolver) (string, error) {
		return s.ResolveReviewedCanonicalEntityID(ctx, chatSessionID, sourceEntityID)
	})
}

func (d *dualWriteStore) ListActiveEntityIdentities(ctx context.Context, chatSessionID string) ([]EntityIdentity, error) {
	return dualReadEither(d, func(s EntityIdentityCatalogReader) ([]EntityIdentity, error) {
		return s.ListActiveEntityIdentities(ctx, chatSessionID)
	})
}

func (d *dualWriteStore) ListActiveEntityIdentitySurfaces(ctx context.Context, chatSessionID string) ([]EntityIdentitySurface, error) {
	return dualReadEither(d, func(s EntityIdentityCatalogReader) ([]EntityIdentitySurface, error) {
		return s.ListActiveEntityIdentitySurfaces(ctx, chatSessionID)
	})
}

func (d *dualWriteStore) ListReviewedEntityIdentityLinks(ctx context.Context, chatSessionID string) ([]EntityIdentityLink, error) {
	return dualReadEither(d, func(s EntityIdentityCatalogReader) ([]EntityIdentityLink, error) {
		return s.ListReviewedEntityIdentityLinks(ctx, chatSessionID)
	})
}

func (d *dualWriteStore) ResolveUniqueActiveEntityIDBySurface(ctx context.Context, chatSessionID, normalizedSurface string) (string, error) {
	return dualReadEither(d, func(s UniqueActiveEntitySurfaceResolver) (string, error) {
		return s.ResolveUniqueActiveEntityIDBySurface(ctx, chatSessionID, normalizedSurface)
	})
}

func (d *dualWriteStore) ResolveUniqueActiveEntityIdentityBySurface(ctx context.Context, chatSessionID, normalizedSurface string) (ResolvedEntityIdentity, error) {
	return dualReadEither(d, func(s UniqueActiveEntitySurfaceIdentityResolver) (ResolvedEntityIdentity, error) {
		return s.ResolveUniqueActiveEntityIdentityBySurface(ctx, chatSessionID, normalizedSurface)
	})
}

func (d *dualWriteStore) ListCharacterPerspectiveMemoryUnits(ctx context.Context, chatSessionID, knowledgeHolderEntityID string) ([]PreciseMemoryUnit, error) {
	return dualRead(d, func(s CharacterPerspectiveMemoryReader) ([]PreciseMemoryUnit, error) {
		return s.ListCharacterPerspectiveMemoryUnits(ctx, chatSessionID, knowledgeHolderEntityID)
	})
}

func (d *dualWriteStore) ListActiveInteractionMemoryUnits(ctx context.Context, chatSessionID string) ([]PreciseMemoryUnit, error) {
	return dualRead(d, func(s ActiveInteractionMemoryReader) ([]PreciseMemoryUnit, error) {
		return s.ListActiveInteractionMemoryUnits(ctx, chatSessionID)
	})
}

func (d *dualWriteStore) ListGeneralVectorPreciseMemoryUnits(ctx context.Context, chatSessionID string) ([]PreciseMemoryUnit, error) {
	return dualRead(d, func(s GeneralVectorPreciseMemoryReader) ([]PreciseMemoryUnit, error) {
		return s.ListGeneralVectorPreciseMemoryUnits(ctx, chatSessionID)
	})
}

func (d *dualWriteStore) SavePreciseMemoryUnit(ctx context.Context, item *PreciseMemoryUnit) (bool, error) {
	return dualWriteEitherValue(d, func(s PreciseMemoryWriter) (bool, error) { return s.SavePreciseMemoryUnit(ctx, item) })
}

func (d *dualWriteStore) CommitMemoryAdmission(ctx context.Context, admission *MemoryAdmission) (MemoryAdmissionResult, error) {
	return dualWriteEitherValue(d, func(s MemoryAdmissionWriter) (MemoryAdmissionResult, error) {
		return s.CommitMemoryAdmission(ctx, admission)
	})
}

func (d *dualWriteStore) RegisterAcceptedSourceRevision(ctx context.Context, source *MemorySourceRevision) (SourceRevisionRegistration, error) {
	return dualWriteEitherValue(d, func(s SourceRevisionStore) (SourceRevisionRegistration, error) {
		return s.RegisterAcceptedSourceRevision(ctx, source)
	})
}

func (d *dualWriteStore) IsSourceRevisionActive(ctx context.Context, sid, revision string) (bool, error) {
	return dualReadEither(d, func(s SourceRevisionStore) (bool, error) { return s.IsSourceRevisionActive(ctx, sid, revision) })
}

func (d *dualWriteStore) GetSourceRevision(ctx context.Context, sid, revision string) (*MemorySourceRevision, error) {
	return dualReadEither(d, func(s SourceRevisionStore) (*MemorySourceRevision, error) {
		return s.GetSourceRevision(ctx, sid, revision)
	})
}

func (d *dualWriteStore) SaveCriticInputSnapshot(
	ctx context.Context,
	sid string,
	revision string,
	snapshotJSON string,
	snapshotHash string,
	updatedAt time.Time,
) error {
	return dualWriteEither(d, func(s CriticInputSnapshotStore) error {
		return s.SaveCriticInputSnapshot(ctx, sid, revision, snapshotJSON, snapshotHash, updatedAt)
	})
}

func (d *dualWriteStore) ListActiveSourceRevisions(
	ctx context.Context,
	sid string,
	fromTurn int,
	toTurn int,
) ([]MemorySourceRevision, error) {
	return dualReadEither(d, func(s ActiveSourceRevisionLister) ([]MemorySourceRevision, error) {
		return s.ListActiveSourceRevisions(ctx, sid, fromTurn, toTurn)
	})
}

func (d *dualWriteStore) ListSourceRevisions(
	ctx context.Context,
	sid string,
	fromTurn int,
	toTurn int,
) ([]MemorySourceRevision, error) {
	return dualReadEither(d, func(s SourceRevisionHistoryLister) ([]MemorySourceRevision, error) {
		return s.ListSourceRevisions(ctx, sid, fromTurn, toTurn)
	})
}

func (d *dualWriteStore) InvalidateSourceRevisions(ctx context.Context, sid string, fromTurn int, lifecycleState, reason string, invalidatedAt time.Time) error {
	return dualWriteEither(d, func(s SourceRevisionStore) error {
		return s.InvalidateSourceRevisions(ctx, sid, fromTurn, lifecycleState, reason, invalidatedAt)
	})
}

func (d *dualWriteStore) EnqueueMemoryReprocessingJob(ctx context.Context, job *MemoryReprocessingJob) (bool, error) {
	return dualWriteEitherValue(d, func(s MemoryReprocessingJobStore) (bool, error) { return s.EnqueueMemoryReprocessingJob(ctx, job) })
}

func (d *dualWriteStore) ClaimMemoryReprocessingJob(ctx context.Context, owner string, now time.Time, lease time.Duration) (*MemoryReprocessingJob, error) {
	return dualReadEither(d, func(s MemoryReprocessingJobStore) (*MemoryReprocessingJob, error) {
		return s.ClaimMemoryReprocessingJob(ctx, owner, now, lease)
	})
}

func (d *dualWriteStore) NextMemoryReprocessingWakeAt(ctx context.Context) (time.Time, error) {
	return dualReadEither(d, func(s MemoryReprocessingWakeScheduleStore) (time.Time, error) {
		return s.NextMemoryReprocessingWakeAt(ctx)
	})
}

func (d *dualWriteStore) CompleteMemoryReprocessingJob(ctx context.Context, id int64, owner string, now time.Time) error {
	return dualFinishEither(d, func(s MemoryReprocessingJobStore) error { return s.CompleteMemoryReprocessingJob(ctx, id, owner, now) })
}

func (d *dualWriteStore) FailMemoryReprocessingJob(ctx context.Context, id int64, owner string, now, retryAfter time.Time, permanent bool, failure string) error {
	return dualFinishEither(d, func(s MemoryReprocessingJobStore) error {
		return s.FailMemoryReprocessingJob(ctx, id, owner, now, retryAfter, permanent, failure)
	})
}

func (d *dualWriteStore) EnqueueMemoryVectorOperation(ctx context.Context, item *MemoryVectorOutboxItem) (bool, error) {
	return dualWriteEitherValue(d, func(s MemoryVectorOutboxStore) (bool, error) { return s.EnqueueMemoryVectorOperation(ctx, item) })
}

func (d *dualWriteStore) ClaimMemoryVectorOperations(ctx context.Context, owner string, now time.Time, lease time.Duration) ([]*MemoryVectorOutboxItem, error) {
	return dualReadEither(d, func(s MemoryVectorOutboxStore) ([]*MemoryVectorOutboxItem, error) {
		return s.ClaimMemoryVectorOperations(ctx, owner, now, lease)
	})
}

func (d *dualWriteStore) ClaimMemoryVectorOperationsByOperation(ctx context.Context, owner string, now time.Time, lease time.Duration, operation string) ([]*MemoryVectorOutboxItem, error) {
	return dualReadEither(d, func(s MemoryVectorOutboxLaneStore) ([]*MemoryVectorOutboxItem, error) {
		return s.ClaimMemoryVectorOperationsByOperation(ctx, owner, now, lease, operation)
	})
}

func (d *dualWriteStore) CompleteMemoryVectorOperation(ctx context.Context, id int64, owner string, now time.Time) error {
	return dualFinishEither(d, func(s MemoryVectorOutboxStore) error { return s.CompleteMemoryVectorOperation(ctx, id, owner, now) })
}

func (d *dualWriteStore) CompleteMemoryVectorMaterializedOperation(ctx context.Context, id int64, owner string, now time.Time, materialization MemoryVectorMaterialization) error {
	return dualFinishEither(d, func(s MemoryVectorMaterializedCompletionStore) error {
		return s.CompleteMemoryVectorMaterializedOperation(ctx, id, owner, now, materialization)
	})
}

func (d *dualWriteStore) CoalesceInactiveMemoryVectorDeleteOperations(ctx context.Context, chatSessionID string, now time.Time) (int64, error) {
	return dualReadEither(d, func(s MemoryVectorOutboxMaintenanceStore) (int64, error) {
		return s.CoalesceInactiveMemoryVectorDeleteOperations(ctx, chatSessionID, now)
	})
}

func (d *dualWriteStore) FailMemoryVectorOperation(ctx context.Context, id int64, owner string, now, retryAfter time.Time, permanent bool, failure string) error {
	return dualFinishEither(d, func(s MemoryVectorOutboxStore) error {
		return s.FailMemoryVectorOperation(ctx, id, owner, now, retryAfter, permanent, failure)
	})
}

func (d *dualWriteStore) SaveTrust(ctx context.Context, t *Trust) error {
	return dualWriteEither(d, func(s canSaveTrust) error { return s.SaveTrust(ctx, t) })
}

func (d *dualWriteStore) ListCharacterEvents(ctx context.Context, chatSessionID string, characterName string) ([]CharacterEvent, error) {
	return d.primary.ListCharacterEvents(ctx, chatSessionID, characterName)
}

func (d *dualWriteStore) Stats(ctx context.Context) (StatsResult, error) {
	return d.primary.Stats(ctx)
}

func (d *dualWriteStore) ListSessions(ctx context.Context) ([]SessionSummary, error) {
	return d.primary.ListSessions(ctx)
}

func (d *dualWriteStore) GetResumePack(ctx context.Context, chatSessionID string, trigger string) (*ResumePack, error) {
	return d.primary.GetResumePack(ctx, chatSessionID, trigger)
}

func (d *dualWriteStore) ListStorylines(ctx context.Context, chatSessionID string) ([]Storyline, error) {
	return d.primary.ListStorylines(ctx, chatSessionID)
}

func (d *dualWriteStore) SaveStoryline(ctx context.Context, item *Storyline) error {
	return dualWriteEither(d, func(s canSaveStoryline) error { return s.SaveStoryline(ctx, item) })
}

func (d *dualWriteStore) PatchStoryline(ctx context.Context, storylineID int64, updates map[string]any) ([]string, error) {
	return dualWriteValue(d, func(s canPatchStoryline) ([]string, error) { return s.PatchStoryline(ctx, storylineID, updates) })
}

func (d *dualWriteStore) PatchStorylineTrust(ctx context.Context, storylineID int64, updates map[string]any) ([]string, error) {
	return dualWriteValue(d, func(s canPatchStorylineTrust) ([]string, error) {
		return s.PatchStorylineTrust(ctx, storylineID, updates)
	})
}

func (d *dualWriteStore) DeleteStoryline(ctx context.Context, storylineID int64) error {
	return dualWrite(d, func(s canDeleteStoryline) error { return s.DeleteStoryline(ctx, storylineID) })
}

func (d *dualWriteStore) ListWorldRules(ctx context.Context, chatSessionID string) ([]WorldRule, error) {
	return d.primary.ListWorldRules(ctx, chatSessionID)
}

func (d *dualWriteStore) SaveWorldRule(ctx context.Context, w *WorldRule) error {
	return dualWriteEither(d, func(s canSaveWorldRule) error { return s.SaveWorldRule(ctx, w) })
}

func (d *dualWriteStore) ListInheritedWorldRules(ctx context.Context, chatSessionID string, activeScope, scopeName string) ([]WorldRule, error) {
	return d.primary.ListInheritedWorldRules(ctx, chatSessionID, activeScope, scopeName)
}

func (d *dualWriteStore) ListCharacterStates(ctx context.Context, chatSessionID string) ([]CharacterState, error) {
	return d.primary.ListCharacterStates(ctx, chatSessionID)
}

func (d *dualWriteStore) GetCharacterState(ctx context.Context, chatSessionID, characterName string) (*CharacterState, error) {
	return d.primary.GetCharacterState(ctx, chatSessionID, characterName)
}

func (d *dualWriteStore) ListCharacterStateHistory(ctx context.Context, chatSessionID, characterName string, limit, offset int) ([]CharacterState, error) {
	return dualRead(d, func(s CharacterStateHistoryStore) ([]CharacterState, error) {
		return s.ListCharacterStateHistory(ctx, chatSessionID, characterName, limit, offset)
	})
}

func (d *dualWriteStore) ApplyCharacterProvenanceRepair(ctx context.Context, before, after CharacterState, operationID string) (CharacterEvent, error) {
	return dualWriteValue(d, func(s CharacterProvenanceRepairStore) (CharacterEvent, error) {
		return s.ApplyCharacterProvenanceRepair(ctx, before, after, operationID)
	})
}

func (d *dualWriteStore) SaveCharacterState(ctx context.Context, c *CharacterState) error {
	return dualWriteEither(d, func(s canSaveCharacterState) error { return s.SaveCharacterState(ctx, c) })
}

func (d *dualWriteStore) ListPendingThreads(ctx context.Context, chatSessionID, status string) ([]PendingThread, error) {
	return d.primary.ListPendingThreads(ctx, chatSessionID, status)
}

func (d *dualWriteStore) SavePendingThread(ctx context.Context, p *PendingThread) error {
	return dualWriteEither(d, func(s canSavePendingThread) error { return s.SavePendingThread(ctx, p) })
}

func (d *dualWriteStore) PatchPendingThread(ctx context.Context, hookID int64, updates map[string]any) ([]string, error) {
	return dualWriteValue(d, func(s canPatchPendingThread) ([]string, error) { return s.PatchPendingThread(ctx, hookID, updates) })
}

func (d *dualWriteStore) PatchPendingThreadTrust(ctx context.Context, hookID int64, updates map[string]any) ([]string, error) {
	return dualWriteValue(d, func(s canPatchPendingThreadTrust) ([]string, error) {
		return s.PatchPendingThreadTrust(ctx, hookID, updates)
	})
}

func (d *dualWriteStore) DeletePendingThread(ctx context.Context, hookID int64) error {
	return dualWrite(d, func(s canDeletePendingThread) error { return s.DeletePendingThread(ctx, hookID) })
}

func (d *dualWriteStore) ListActiveStates(ctx context.Context, chatSessionID, stateType string) ([]ActiveState, error) {
	return d.primary.ListActiveStates(ctx, chatSessionID, stateType)
}

func (d *dualWriteStore) SaveActiveState(ctx context.Context, a *ActiveState) error {
	return dualWriteEither(d, func(s canSaveActiveState) error { return s.SaveActiveState(ctx, a) })
}

func (d *dualWriteStore) ListCanonicalStateLayers(ctx context.Context, chatSessionID, layerType string) ([]CanonicalStateLayer, error) {
	return d.primary.ListCanonicalStateLayers(ctx, chatSessionID, layerType)
}

func (d *dualWriteStore) SaveCanonicalStateLayer(ctx context.Context, item *CanonicalStateLayer) error {
	return dualWriteEither(d, func(s canSaveCanonicalStateLayer) error { return s.SaveCanonicalStateLayer(ctx, item) })
}

func (d *dualWriteStore) ListEpisodeSummaries(ctx context.Context, chatSessionID string, limit, fromTurn, toTurn int) ([]EpisodeSummary, error) {
	return d.primary.ListEpisodeSummaries(ctx, chatSessionID, limit, fromTurn, toTurn)
}

func (d *dualWriteStore) GetGuidancePlanState(ctx context.Context, chatSessionID string) (*GuidancePlanState, error) {
	return dualRead(d, func(s GuidancePlanStateStore) (*GuidancePlanState, error) {
		return s.GetGuidancePlanState(ctx, chatSessionID)
	})
}

func (d *dualWriteStore) UpsertGuidancePlanState(ctx context.Context, item *GuidancePlanState) error {
	return dualWrite(d, func(s GuidancePlanStateStore) error { return s.UpsertGuidancePlanState(ctx, item) })
}

func (d *dualWriteStore) ListConsequenceRecords(ctx context.Context, chatSessionID string, limit int) ([]ConsequenceRecord, error) {
	return dualRead(d, func(s ConsequenceRecordStore) ([]ConsequenceRecord, error) {
		return s.ListConsequenceRecords(ctx, chatSessionID, limit)
	})
}

func (d *dualWriteStore) SaveConsequenceRecord(ctx context.Context, record ConsequenceRecord) (ConsequenceRecord, error) {
	return dualSave(d, func(s ConsequenceRecordStore) (ConsequenceRecord, error) { return s.SaveConsequenceRecord(ctx, record) }, func(s ConsequenceRecordStore, saved ConsequenceRecord) error {
		_, err := s.SaveConsequenceRecord(ctx, saved)
		return err
	})
}

func (d *dualWriteStore) UpdateConsequenceRecordStatus(ctx context.Context, id int64, status string, paidTurn int) error {
	return dualWrite(d, func(s ConsequenceRecordStore) error {
		return s.UpdateConsequenceRecordStatus(ctx, id, status, paidTurn)
	})
}

func (d *dualWriteStore) ListPsychologyBranches(ctx context.Context, chatSessionID string, limit int) ([]PsychologyBranch, error) {
	return dualRead(d, func(s PsychologyBranchStore) ([]PsychologyBranch, error) {
		return s.ListPsychologyBranches(ctx, chatSessionID, limit)
	})
}

func (d *dualWriteStore) SavePsychologyBranch(ctx context.Context, branch PsychologyBranch) (PsychologyBranch, error) {
	return dualSave(d, func(s PsychologyBranchStore) (PsychologyBranch, error) { return s.SavePsychologyBranch(ctx, branch) }, func(s PsychologyBranchStore, saved PsychologyBranch) error {
		_, err := s.SavePsychologyBranch(ctx, saved)
		return err
	})
}

func (d *dualWriteStore) UpdatePsychologyBranchStatus(ctx context.Context, id int64, status string, quietTurns int) error {
	return dualWrite(d, func(s PsychologyBranchStore) error {
		return s.UpdatePsychologyBranchStatus(ctx, id, status, quietTurns)
	})
}

func (d *dualWriteStore) ListForkLineageRecords(ctx context.Context, chatSessionID, scopeID string, limit int) ([]ForkLineageRecord, error) {
	return dualRead(d, func(s ForkLineageStore) ([]ForkLineageRecord, error) {
		return s.ListForkLineageRecords(ctx, chatSessionID, scopeID, limit)
	})
}

func (d *dualWriteStore) GetWorldlineTopologySnapshot(ctx context.Context, anchorSessionID string, limit int) (WorldlineTopologySnapshot, error) {
	return dualRead(d, func(s WorldlineTopologySnapshotStore) (WorldlineTopologySnapshot, error) {
		return s.GetWorldlineTopologySnapshot(ctx, anchorSessionID, limit)
	})
}

func (d *dualWriteStore) SaveForkLineageRecord(ctx context.Context, record ForkLineageRecord) (ForkLineageRecord, error) {
	return dualSave(d, func(s ForkLineageStore) (ForkLineageRecord, error) { return s.SaveForkLineageRecord(ctx, record) }, func(s ForkLineageStore, saved ForkLineageRecord) error {
		_, err := s.SaveForkLineageRecord(ctx, saved)
		return err
	})
}

func (d *dualWriteStore) ListThemeOffscreenCarries(ctx context.Context, chatSessionID, surfaceType string, limit int) ([]ThemeOffscreenCarryRecord, error) {
	return dualRead(d, func(s ThemeOffscreenCarryStore) ([]ThemeOffscreenCarryRecord, error) {
		return s.ListThemeOffscreenCarries(ctx, chatSessionID, surfaceType, limit)
	})
}

func (d *dualWriteStore) SaveThemeOffscreenCarry(ctx context.Context, record ThemeOffscreenCarryRecord) (ThemeOffscreenCarryRecord, error) {
	return dualSave(d, func(s ThemeOffscreenCarryStore) (ThemeOffscreenCarryRecord, error) {
		return s.SaveThemeOffscreenCarry(ctx, record)
	}, func(s ThemeOffscreenCarryStore, saved ThemeOffscreenCarryRecord) error {
		_, err := s.SaveThemeOffscreenCarry(ctx, saved)
		return err
	})
}

func (d *dualWriteStore) UpdateThemeOffscreenCarryStatus(ctx context.Context, id int64, status string, quietTurns int) error {
	return dualWrite(d, func(s ThemeOffscreenCarryStore) error {
		return s.UpdateThemeOffscreenCarryStatus(ctx, id, status, quietTurns)
	})
}

func (d *dualWriteStore) ListCaptureVerifications(ctx context.Context, chatSessionID string, limit int) ([]CaptureVerificationRecord, error) {
	return dualRead(d, func(s CaptureVerificationStore) ([]CaptureVerificationRecord, error) {
		return s.ListCaptureVerifications(ctx, chatSessionID, limit)
	})
}

func (d *dualWriteStore) SaveCaptureVerification(ctx context.Context, record CaptureVerificationRecord) (CaptureVerificationRecord, error) {
	return dualSave(d, func(s CaptureVerificationStore) (CaptureVerificationRecord, error) {
		return s.SaveCaptureVerification(ctx, record)
	}, func(s CaptureVerificationStore, saved CaptureVerificationRecord) error {
		_, err := s.SaveCaptureVerification(ctx, saved)
		return err
	})
}

func (d *dualWriteStore) UpdateCaptureVerificationRepair(ctx context.Context, id int64, state, degradedReason, repairEvidenceJSON string, repairedByID int64, userInputPreserved bool) error {
	return dualWrite(d, func(s CaptureVerificationStore) error {
		return s.UpdateCaptureVerificationRepair(ctx, id, state, degradedReason, repairEvidenceJSON, repairedByID, userInputPreserved)
	})
}

func (d *dualWriteStore) ListStatusSchemaProposals(ctx context.Context, chatSessionID, proposalState string, limit int) ([]StatusSchemaProposal, error) {
	return dualRead(d, func(s StatusSchemaProposalStore) ([]StatusSchemaProposal, error) {
		return s.ListStatusSchemaProposals(ctx, chatSessionID, proposalState, limit)
	})
}

func (d *dualWriteStore) GetStatusSchemaProposal(ctx context.Context, id int64) (StatusSchemaProposal, error) {
	return dualRead(d, func(s StatusSchemaProposalStore) (StatusSchemaProposal, error) {
		return s.GetStatusSchemaProposal(ctx, id)
	})
}

func (d *dualWriteStore) SaveStatusSchemaProposal(ctx context.Context, proposal StatusSchemaProposal) (StatusSchemaProposal, error) {
	return dualSave(d, func(s StatusSchemaProposalStore) (StatusSchemaProposal, error) {
		return s.SaveStatusSchemaProposal(ctx, proposal)
	}, func(s StatusSchemaProposalStore, saved StatusSchemaProposal) error {
		_, err := s.SaveStatusSchemaProposal(ctx, saved)
		return err
	})
}

func (d *dualWriteStore) UpdateStatusSchemaProposalReview(ctx context.Context, id int64, proposalState, reviewNote, reviewer string) error {
	return dualWrite(d, func(s StatusSchemaProposalStore) error {
		return s.UpdateStatusSchemaProposalReview(ctx, id, proposalState, reviewNote, reviewer)
	})
}

func (d *dualWriteStore) ListStatusSchemaDefinitions(ctx context.Context, chatSessionID, registryState string, limit int) ([]StatusSchemaDefinition, error) {
	return dualRead(d, func(s StatusSchemaRegistryStore) ([]StatusSchemaDefinition, error) {
		return s.ListStatusSchemaDefinitions(ctx, chatSessionID, registryState, limit)
	})
}

func (d *dualWriteStore) SaveStatusSchemaDefinitions(ctx context.Context, definitions []StatusSchemaDefinition) ([]StatusSchemaDefinition, error) {
	return dualSave(d, func(s StatusSchemaRegistryStore) ([]StatusSchemaDefinition, error) {
		return s.SaveStatusSchemaDefinitions(ctx, definitions)
	}, func(s StatusSchemaRegistryStore, saved []StatusSchemaDefinition) error {
		_, err := s.SaveStatusSchemaDefinitions(ctx, saved)
		return err
	})
}

func (d *dualWriteStore) GetStatusSchemaDefinitionByKey(ctx context.Context, chatSessionID, statusKey, ownerScope string) (StatusSchemaDefinition, error) {
	return dualRead(d, func(s StatusSchemaRegistryStore) (StatusSchemaDefinition, error) {
		return s.GetStatusSchemaDefinitionByKey(ctx, chatSessionID, statusKey, ownerScope)
	})
}

func (d *dualWriteStore) ListStatusCurrentValues(ctx context.Context, chatSessionID, ownerScope, ownerID, statusKey string, limit int) ([]StatusCurrentValue, error) {
	return dualRead(d, func(s StatusCurrentValueStore) ([]StatusCurrentValue, error) {
		return s.ListStatusCurrentValues(ctx, chatSessionID, ownerScope, ownerID, statusKey, limit)
	})
}

func (d *dualWriteStore) SaveStatusCurrentValue(ctx context.Context, value StatusCurrentValue) (StatusCurrentValue, error) {
	return dualSave(d, func(s StatusCurrentValueStore) (StatusCurrentValue, error) {
		return s.SaveStatusCurrentValue(ctx, value)
	}, func(s StatusCurrentValueStore, saved StatusCurrentValue) error {
		_, err := s.SaveStatusCurrentValue(ctx, saved)
		return err
	})
}

func (d *dualWriteStore) ListStatusChangeEvents(ctx context.Context, chatSessionID, ownerScope, ownerID, statusKey string, limit int) ([]StatusChangeEvent, error) {
	return dualRead(d, func(s StatusLifecycleStore) ([]StatusChangeEvent, error) {
		return s.ListStatusChangeEvents(ctx, chatSessionID, ownerScope, ownerID, statusKey, limit)
	})
}

func (d *dualWriteStore) SaveStatusChangeEvent(ctx context.Context, event StatusChangeEvent) (StatusChangeEvent, error) {
	return dualSave(d, func(s StatusLifecycleStore) (StatusChangeEvent, error) { return s.SaveStatusChangeEvent(ctx, event) }, func(s StatusLifecycleStore, saved StatusChangeEvent) error {
		_, err := s.SaveStatusChangeEvent(ctx, saved)
		return err
	})
}

func (d *dualWriteStore) GetStatusChangeEventBySourceRevision(ctx context.Context, chatSessionID, statusKey, sourceRevision string, sourceTurn int) (StatusChangeEvent, error) {
	return dualRead(d, func(s StatusChangeEventSourceLookupStore) (StatusChangeEvent, error) {
		return s.GetStatusChangeEventBySourceRevision(ctx, chatSessionID, statusKey, sourceRevision, sourceTurn)
	})
}

func (d *dualWriteStore) GetLatestCurrentProjectionStatusChangeEvent(ctx context.Context, chatSessionID, statusKey string) (StatusChangeEvent, error) {
	return dualRead(d, func(s StatusChangeEventSourceLookupStore) (StatusChangeEvent, error) {
		return s.GetLatestCurrentProjectionStatusChangeEvent(ctx, chatSessionID, statusKey)
	})
}

func (d *dualWriteStore) ApplyReversibleStatusTransition(ctx context.Context, transition ReversibleStatusTransition) (ReversibleStatusTransitionResult, error) {
	return dualWriteReportingValue(d, func(s ReversibleStatusTransitionStore) (ReversibleStatusTransitionResult, error) {
		return s.ApplyReversibleStatusTransition(ctx, transition)
	})
}

func (d *dualWriteStore) ListBodyRepairArtifacts(ctx context.Context, sid, entityID, name string) ([]StateRepairArtifactChange, error) {
	return dualReadEither(d, func(s StateRepairArtifactReader) ([]StateRepairArtifactChange, error) {
		return s.ListBodyRepairArtifacts(ctx, sid, entityID, name)
	})
}

func (d *dualWriteStore) GetReversibleStatusEventBySourceUnit(ctx context.Context, chatSessionID, sourceRevision, sourceUnitID string) (StatusChangeEvent, error) {
	return dualReadEither(d, func(s ReversibleStatusTransitionStore) (StatusChangeEvent, error) {
		return s.GetReversibleStatusEventBySourceUnit(ctx, chatSessionID, sourceRevision, sourceUnitID)
	})
}

func (d *dualWriteStore) ListReversibleStatusCurrentValues(ctx context.Context, chatSessionID, ownerScope string, statusKeys []string) ([]StatusCurrentValue, error) {
	return dualReadEither(d, func(s ReversibleStatusTransitionStore) ([]StatusCurrentValue, error) {
		return s.ListReversibleStatusCurrentValues(ctx, chatSessionID, ownerScope, statusKeys)
	})
}

func (d *dualWriteStore) ListLatestReversibleCurrentProjectionEvents(ctx context.Context, chatSessionID string, statusKeys []string) ([]StatusChangeEvent, error) {
	return dualReadEither(d, func(s ReversibleStatusTransitionStore) ([]StatusChangeEvent, error) {
		return s.ListLatestReversibleCurrentProjectionEvents(ctx, chatSessionID, statusKeys)
	})
}

func (d *dualWriteStore) ListStatusEffects(ctx context.Context, chatSessionID, ownerScope, ownerID, effectState string, limit int) ([]StatusEffect, error) {
	return dualRead(d, func(s StatusLifecycleStore) ([]StatusEffect, error) {
		return s.ListStatusEffects(ctx, chatSessionID, ownerScope, ownerID, effectState, limit)
	})
}

func (d *dualWriteStore) SaveStatusEffect(ctx context.Context, effect StatusEffect) (StatusEffect, error) {
	return dualSave(d, func(s StatusLifecycleStore) (StatusEffect, error) { return s.SaveStatusEffect(ctx, effect) }, func(s StatusLifecycleStore, saved StatusEffect) error {
		_, err := s.SaveStatusEffect(ctx, saved)
		return err
	})
}

func (d *dualWriteStore) UpdateStatusEffectState(ctx context.Context, id int64, effectState, clearedEvidenceJSON string, clearedTurn int) error {
	return dualWrite(d, func(s StatusLifecycleStore) error {
		return s.UpdateStatusEffectState(ctx, id, effectState, clearedEvidenceJSON, clearedTurn)
	})
}

func (d *dualWriteStore) GetEpisodeSummary(ctx context.Context, episodeID int64) (*EpisodeSummary, error) {
	return d.primary.GetEpisodeSummary(ctx, episodeID)
}

func (d *dualWriteStore) SaveEpisodeSummary(ctx context.Context, item *EpisodeSummary) error {
	_, err := dualSave(d,
		func(s EpisodeSummaryStore) (*EpisodeSummary, error) { return item, s.SaveEpisodeSummary(ctx, item) },
		func(s EpisodeSummaryStore, saved *EpisodeSummary) error {
			own := *saved // The shadow writes its own ID into it.
			return s.SaveEpisodeSummary(ctx, &own)
		})
	return err
}

func (d *dualWriteStore) DeleteEpisodeSummary(ctx context.Context, episodeID int64) error {
	return dualWrite(d, func(s canDeleteEpisodeSummary) error { return s.DeleteEpisodeSummary(ctx, episodeID) })
}

func (d *dualWriteStore) DeleteEpisodeSummariesInRange(ctx context.Context, sid string, fromTurn, toTurn int) (int64, error) {
	return dualWriteValue(d, func(s canDeleteEpisodeSummariesInRange) (int64, error) {
		return s.DeleteEpisodeSummariesInRange(ctx, sid, fromTurn, toTurn)
	})
}

func (d *dualWriteStore) DeleteChatLogs(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteChatLogs", func(s RollbackStore) error { return s.DeleteChatLogs(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteEffectiveInputs(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteEffectiveInputs", func(s RollbackStore) error { return s.DeleteEffectiveInputs(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteMemories(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteMemories", func(s RollbackStore) error { return s.DeleteMemories(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteEvidence(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteEvidence", func(s RollbackStore) error { return s.DeleteEvidence(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteKGTriples(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteKGTriples", func(s RollbackStore) error { return s.DeleteKGTriples(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteCriticFeedback(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteCriticFeedback", func(s RollbackStore) error { return s.DeleteCriticFeedback(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteCharacterEvents(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteCharacterEvents", func(s RollbackStore) error { return s.DeleteCharacterEvents(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteEntities(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteEntities", func(s RollbackStore) error { return s.DeleteEntities(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteTrustStates(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteTrustStates", func(s RollbackStore) error { return s.DeleteTrustStates(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteStorylines(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteStorylines", func(s RollbackStore) error { return s.DeleteStorylines(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteWorldRules(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteWorldRules", func(s RollbackStore) error { return s.DeleteWorldRules(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteCharacterStates(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteCharacterStates", func(s RollbackStore) error { return s.DeleteCharacterStates(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeletePendingThreads(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeletePendingThreads", func(s RollbackStore) error { return s.DeletePendingThreads(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteActiveStates(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteActiveStates", func(s RollbackStore) error { return s.DeleteActiveStates(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteCanonicalStateLayers(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteCanonicalStateLayers", func(s RollbackStore) error { return s.DeleteCanonicalStateLayers(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteEpisodeSummaries(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteEpisodeSummaries", func(s RollbackStore) error { return s.DeleteEpisodeSummaries(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteGuidancePlanState(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteGuidancePlanState", func(s RollbackStore) error { return s.DeleteGuidancePlanState(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteChapterSummaries(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteChapterSummaries", func(s RollbackStore) error { return s.DeleteChapterSummaries(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteArcSummaries(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteArcSummaries", func(s RollbackStore) error { return s.DeleteArcSummaries(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteSagaDigests(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteSagaDigests", func(s RollbackStore) error { return s.DeleteSagaDigests(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteSessionActiveScopes(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteSessionActiveScopes", func(s RollbackStore) error { return s.DeleteSessionActiveScopes(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteProtagonistEntityMemories(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteProtagonistEntityMemories", func(s RollbackStore) error { return s.DeleteProtagonistEntityMemories(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteConsequenceRecords(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteConsequenceRecords", func(s RollbackStore) error { return s.DeleteConsequenceRecords(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeletePsychologyBranches(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeletePsychologyBranches", func(s RollbackStore) error { return s.DeletePsychologyBranches(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteThemeOffscreenCarries(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteThemeOffscreenCarries", func(s RollbackStore) error { return s.DeleteThemeOffscreenCarries(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteCaptureVerificationRecords(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteCaptureVerificationRecords", func(s RollbackStore) error { return s.DeleteCaptureVerificationRecords(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteStatusCurrentValues(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteStatusCurrentValues", func(s RollbackStore) error { return s.DeleteStatusCurrentValues(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteStatusChangeEvents(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteStatusChangeEvents", func(s RollbackStore) error { return s.DeleteStatusChangeEvents(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteStatusEffects(ctx context.Context, sid string, fromTurn int) error {
	return d.dualWriteRollback("DeleteStatusEffects", func(s RollbackStore) error { return s.DeleteStatusEffects(ctx, sid, fromTurn) })
}

func (d *dualWriteStore) DeleteSession(ctx context.Context, sid string) error {
	return d.dualWriteRollback("DeleteSession", func(s RollbackStore) error { return s.DeleteSession(ctx, sid) })
}

func (d *dualWriteStore) CountAuditLogs(ctx context.Context, chatSessionID string, eventType string) (int, error) {
	if counter, ok := d.primary.(AuditLogCounter); ok {
		return counter.CountAuditLogs(ctx, chatSessionID, eventType)
	}
	items, err := d.primary.ListAuditLogs(ctx, chatSessionID, eventType, 0)
	if err != nil {
		return 0, err
	}
	return len(items), nil
}

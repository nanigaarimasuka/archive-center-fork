package store

import (
	"context"
	"reflect"
	"time"
)

// everyStore has every method that a wrapping store can pass on. It records
// its calls and answers with its name, so a test can see who was asked with
// what and whose answer came back.
type everyStore struct {
	name  string
	err   error
	off   bool // the parts that can be switched off are
	calls *[]everyCall
}

type everyCall struct {
	store, method string
	args          []any
}

type everyResult[T any] struct {
	value T
	error error
}

func everyAnswer[T any](e *everyStore, method string, args ...any) everyResult[T] {
	*e.calls = append(*e.calls, everyCall{e.name, method, args})
	if e.err != nil {
		return everyResult[T]{error: e.err}
	}
	return everyResult[T]{value: filled(reflect.TypeFor[T](), e.name).Interface().(T)}
}

// filled is a value of a type with something in every field that tells name.
func filled(t reflect.Type, name string) reflect.Value {
	v := reflect.New(t).Elem()
	switch t.Kind() {
	case reflect.String:
		v.SetString(name)
	case reflect.Int, reflect.Int32, reflect.Int64:
		v.SetInt(int64(len(name)))
	case reflect.Float32, reflect.Float64:
		v.SetFloat(float64(len(name)))
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Pointer:
		if t.Elem() != t {
			v.Set(reflect.New(t.Elem()))
			v.Elem().Set(filled(t.Elem(), name))
		}
	case reflect.Slice:
		v = reflect.Append(v, filled(t.Elem(), name))
	case reflect.Map:
		v.Set(reflect.MakeMap(t))
		v.SetMapIndex(filled(t.Key(), name), filled(t.Elem(), name))
	case reflect.Struct:
		if t == reflect.TypeFor[time.Time]() {
			return reflect.ValueOf(time.Unix(int64(len(name)), 0).UTC())
		}
		for i := range t.NumField() {
			if t.Field(i).IsExported() {
				v.Field(i).Set(filled(t.Field(i).Type, name))
			}
		}
	case reflect.Interface:
		if t.NumMethod() == 0 {
			v.Set(reflect.ValueOf(name))
		}
	}
	return v
}

func (e *everyStore) ApplyCharacterProvenanceRepair(a0 context.Context, a1 CharacterState, a2 CharacterState, a3 string) (CharacterEvent, error) {
	r := everyAnswer[CharacterEvent](e, "ApplyCharacterProvenanceRepair", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) ApplyReversibleStatusTransition(a0 context.Context, a1 ReversibleStatusTransition) (ReversibleStatusTransitionResult, error) {
	r := everyAnswer[ReversibleStatusTransitionResult](e, "ApplyReversibleStatusTransition", a0, a1)
	return r.value, r.error
}

func (e *everyStore) ClaimMemoryReprocessingJob(a0 context.Context, a1 string, a2 time.Time, a3 time.Duration) (*MemoryReprocessingJob, error) {
	r := everyAnswer[*MemoryReprocessingJob](e, "ClaimMemoryReprocessingJob", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) ClaimMemoryVectorOperations(a0 context.Context, a1 string, a2 time.Time, a3 time.Duration) ([]*MemoryVectorOutboxItem, error) {
	r := everyAnswer[[]*MemoryVectorOutboxItem](e, "ClaimMemoryVectorOperations", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) ClaimMemoryVectorOperationsByOperation(a0 context.Context, a1 string, a2 time.Time, a3 time.Duration, a4 string) ([]*MemoryVectorOutboxItem, error) {
	r := everyAnswer[[]*MemoryVectorOutboxItem](e, "ClaimMemoryVectorOperationsByOperation", a0, a1, a2, a3, a4)
	return r.value, r.error
}

func (e *everyStore) CoalesceInactiveMemoryVectorDeleteOperations(a0 context.Context, a1 string, a2 time.Time) (int64, error) {
	r := everyAnswer[int64](e, "CoalesceInactiveMemoryVectorDeleteOperations", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) CommitMemoryAdmission(a0 context.Context, a1 *MemoryAdmission) (MemoryAdmissionResult, error) {
	r := everyAnswer[MemoryAdmissionResult](e, "CommitMemoryAdmission", a0, a1)
	return r.value, r.error
}

func (e *everyStore) CompleteMemoryReprocessingJob(a0 context.Context, a1 int64, a2 string, a3 time.Time) error {
	return everyAnswer[struct{}](e, "CompleteMemoryReprocessingJob", a0, a1, a2, a3).error
}

func (e *everyStore) CompleteMemoryVectorMaterializedOperation(a0 context.Context, a1 int64, a2 string, a3 time.Time, a4 MemoryVectorMaterialization) error {
	return everyAnswer[struct{}](e, "CompleteMemoryVectorMaterializedOperation", a0, a1, a2, a3, a4).error
}

func (e *everyStore) CompleteMemoryVectorOperation(a0 context.Context, a1 int64, a2 string, a3 time.Time) error {
	return everyAnswer[struct{}](e, "CompleteMemoryVectorOperation", a0, a1, a2, a3).error
}

func (e *everyStore) CompleteMemoryVectorOperations(a0 context.Context, a1 string, a2 time.Time, a3 []MemoryVectorCompletion) ([]error, error) {
	r := everyAnswer[[]error](e, "CompleteMemoryVectorOperations", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) CountAuditLogs(a0 context.Context, a1 string, a2 string) (int, error) {
	r := everyAnswer[int](e, "CountAuditLogs", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) CountMemoryVectorOperationStates(a0 context.Context, a1 []string) (map[string]int, error) {
	r := everyAnswer[map[string]int](e, "CountMemoryVectorOperationStates", a0, a1)
	return r.value, r.error
}

func (e *everyStore) CountSessionQueues(a0 context.Context, a1 string) (SessionQueueCounts, error) {
	r := everyAnswer[SessionQueueCounts](e, "CountSessionQueues", a0, a1)
	return r.value, r.error
}

func (e *everyStore) DeleteActiveStates(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteActiveStates", a0, a1, a2).error
}

func (e *everyStore) DeleteArcSummaries(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteArcSummaries", a0, a1, a2).error
}

func (e *everyStore) DeleteCanonicalStateLayers(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteCanonicalStateLayers", a0, a1, a2).error
}

func (e *everyStore) DeleteCaptureVerificationRecords(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteCaptureVerificationRecords", a0, a1, a2).error
}

func (e *everyStore) DeleteChapterSummaries(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteChapterSummaries", a0, a1, a2).error
}

func (e *everyStore) DeleteCharacterByName(a0 context.Context, a1 string, a2 string) error {
	return everyAnswer[struct{}](e, "DeleteCharacterByName", a0, a1, a2).error
}

func (e *everyStore) DeleteCharacterEvents(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteCharacterEvents", a0, a1, a2).error
}

func (e *everyStore) DeleteCharacterStates(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteCharacterStates", a0, a1, a2).error
}

func (e *everyStore) DeleteChatLogs(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteChatLogs", a0, a1, a2).error
}

func (e *everyStore) DeleteConsequenceRecords(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteConsequenceRecords", a0, a1, a2).error
}

func (e *everyStore) DeleteCriticFeedback(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteCriticFeedback", a0, a1, a2).error
}

func (e *everyStore) DeleteDirectEvidenceByID(a0 context.Context, a1 string, a2 int64) error {
	return everyAnswer[struct{}](e, "DeleteDirectEvidenceByID", a0, a1, a2).error
}

func (e *everyStore) DeleteEffectiveInputs(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteEffectiveInputs", a0, a1, a2).error
}

func (e *everyStore) DeleteEntities(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteEntities", a0, a1, a2).error
}

func (e *everyStore) DeleteEpisodeSummaries(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteEpisodeSummaries", a0, a1, a2).error
}

func (e *everyStore) DeleteEpisodeSummariesInRange(a0 context.Context, a1 string, a2 int, a3 int) (int64, error) {
	r := everyAnswer[int64](e, "DeleteEpisodeSummariesInRange", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) DeleteEpisodeSummary(a0 context.Context, a1 int64) error {
	return everyAnswer[struct{}](e, "DeleteEpisodeSummary", a0, a1).error
}

func (e *everyStore) DeleteEvidence(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteEvidence", a0, a1, a2).error
}

func (e *everyStore) DeleteGuidancePlanState(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteGuidancePlanState", a0, a1, a2).error
}

func (e *everyStore) DeleteKGTripleByID(a0 context.Context, a1 string, a2 int64) error {
	return everyAnswer[struct{}](e, "DeleteKGTripleByID", a0, a1, a2).error
}

func (e *everyStore) DeleteKGTriples(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteKGTriples", a0, a1, a2).error
}

func (e *everyStore) DeleteMemories(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteMemories", a0, a1, a2).error
}

func (e *everyStore) DeleteMemoryByID(a0 context.Context, a1 string, a2 int64) error {
	return everyAnswer[struct{}](e, "DeleteMemoryByID", a0, a1, a2).error
}

func (e *everyStore) DeletePendingThread(a0 context.Context, a1 int64) error {
	return everyAnswer[struct{}](e, "DeletePendingThread", a0, a1).error
}

func (e *everyStore) DeletePendingThreads(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeletePendingThreads", a0, a1, a2).error
}

func (e *everyStore) DeleteProtagonistEntityMemories(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteProtagonistEntityMemories", a0, a1, a2).error
}

func (e *everyStore) DeletePsychologyBranches(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeletePsychologyBranches", a0, a1, a2).error
}

func (e *everyStore) DeleteSagaDigests(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteSagaDigests", a0, a1, a2).error
}

func (e *everyStore) DeleteSession(a0 context.Context, a1 string) error {
	return everyAnswer[struct{}](e, "DeleteSession", a0, a1).error
}

func (e *everyStore) DeleteSessionActiveScopes(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteSessionActiveScopes", a0, a1, a2).error
}

func (e *everyStore) DeleteStatusChangeEvents(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteStatusChangeEvents", a0, a1, a2).error
}

func (e *everyStore) DeleteStatusCurrentValues(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteStatusCurrentValues", a0, a1, a2).error
}

func (e *everyStore) DeleteStatusEffects(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteStatusEffects", a0, a1, a2).error
}

func (e *everyStore) DeleteStoryline(a0 context.Context, a1 int64) error {
	return everyAnswer[struct{}](e, "DeleteStoryline", a0, a1).error
}

func (e *everyStore) DeleteStorylines(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteStorylines", a0, a1, a2).error
}

func (e *everyStore) DeleteThemeOffscreenCarries(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteThemeOffscreenCarries", a0, a1, a2).error
}

func (e *everyStore) DeleteTrustStates(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteTrustStates", a0, a1, a2).error
}

func (e *everyStore) DeleteWorldRules(a0 context.Context, a1 string, a2 int) error {
	return everyAnswer[struct{}](e, "DeleteWorldRules", a0, a1, a2).error
}

func (e *everyStore) EnqueueMemoryReprocessingJob(a0 context.Context, a1 *MemoryReprocessingJob) (bool, error) {
	r := everyAnswer[bool](e, "EnqueueMemoryReprocessingJob", a0, a1)
	return r.value, r.error
}

func (e *everyStore) EnqueueMemoryVectorOperation(a0 context.Context, a1 *MemoryVectorOutboxItem) (bool, error) {
	r := everyAnswer[bool](e, "EnqueueMemoryVectorOperation", a0, a1)
	return r.value, r.error
}

func (e *everyStore) EntityIdentityWritesEnabled() bool { return !e.off }

func (e *everyStore) FailMemoryReprocessingJob(a0 context.Context, a1 int64, a2 string, a3 time.Time, a4 time.Time, a5 bool, a6 string) error {
	return everyAnswer[struct{}](e, "FailMemoryReprocessingJob", a0, a1, a2, a3, a4, a5, a6).error
}

func (e *everyStore) FailMemoryVectorOperation(a0 context.Context, a1 int64, a2 string, a3 time.Time, a4 time.Time, a5 bool, a6 string) error {
	return everyAnswer[struct{}](e, "FailMemoryVectorOperation", a0, a1, a2, a3, a4, a5, a6).error
}

func (e *everyStore) GetCharacterState(a0 context.Context, a1 string, a2 string) (*CharacterState, error) {
	r := everyAnswer[*CharacterState](e, "GetCharacterState", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) GetEffectiveInput(a0 context.Context, a1 string, a2 int) (*EffectiveInput, error) {
	r := everyAnswer[*EffectiveInput](e, "GetEffectiveInput", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) GetEpisodeSummary(a0 context.Context, a1 int64) (*EpisodeSummary, error) {
	r := everyAnswer[*EpisodeSummary](e, "GetEpisodeSummary", a0, a1)
	return r.value, r.error
}

func (e *everyStore) GetGuidancePlanState(a0 context.Context, a1 string) (*GuidancePlanState, error) {
	r := everyAnswer[*GuidancePlanState](e, "GetGuidancePlanState", a0, a1)
	return r.value, r.error
}

func (e *everyStore) GetLatestCurrentProjectionStatusChangeEvent(a0 context.Context, a1 string, a2 string) (StatusChangeEvent, error) {
	r := everyAnswer[StatusChangeEvent](e, "GetLatestCurrentProjectionStatusChangeEvent", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) GetResumePack(a0 context.Context, a1 string, a2 string) (*ResumePack, error) {
	r := everyAnswer[*ResumePack](e, "GetResumePack", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) GetReversibleStatusEventBySourceUnit(a0 context.Context, a1 string, a2 string, a3 string) (StatusChangeEvent, error) {
	r := everyAnswer[StatusChangeEvent](e, "GetReversibleStatusEventBySourceUnit", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) GetSourceRevision(a0 context.Context, a1 string, a2 string) (*MemorySourceRevision, error) {
	r := everyAnswer[*MemorySourceRevision](e, "GetSourceRevision", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) GetStatusChangeEventBySourceRevision(a0 context.Context, a1 string, a2 string, a3 string, a4 int) (StatusChangeEvent, error) {
	r := everyAnswer[StatusChangeEvent](e, "GetStatusChangeEventBySourceRevision", a0, a1, a2, a3, a4)
	return r.value, r.error
}

func (e *everyStore) GetStatusSchemaDefinitionByKey(a0 context.Context, a1 string, a2 string, a3 string) (StatusSchemaDefinition, error) {
	r := everyAnswer[StatusSchemaDefinition](e, "GetStatusSchemaDefinitionByKey", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) GetStatusSchemaProposal(a0 context.Context, a1 int64) (StatusSchemaProposal, error) {
	r := everyAnswer[StatusSchemaProposal](e, "GetStatusSchemaProposal", a0, a1)
	return r.value, r.error
}

func (e *everyStore) GetWorldlineTopologySnapshot(a0 context.Context, a1 string, a2 int) (WorldlineTopologySnapshot, error) {
	r := everyAnswer[WorldlineTopologySnapshot](e, "GetWorldlineTopologySnapshot", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) InvalidateSourceRevisions(a0 context.Context, a1 string, a2 int, a3 string, a4 string, a5 time.Time) error {
	return everyAnswer[struct{}](e, "InvalidateSourceRevisions", a0, a1, a2, a3, a4, a5).error
}

func (e *everyStore) IsSourceRevisionActive(a0 context.Context, a1 string, a2 string) (bool, error) {
	r := everyAnswer[bool](e, "IsSourceRevisionActive", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) LatestSessionTurnIndex(a0 context.Context, a1 string) (int, error) {
	r := everyAnswer[int](e, "LatestSessionTurnIndex", a0, a1)
	return r.value, r.error
}

func (e *everyStore) LatestTimelineTurnIndex(a0 context.Context, a1 string) (int, error) {
	r := everyAnswer[int](e, "LatestTimelineTurnIndex", a0, a1)
	return r.value, r.error
}

func (e *everyStore) ListActiveEntityIdentities(a0 context.Context, a1 string) ([]EntityIdentity, error) {
	r := everyAnswer[[]EntityIdentity](e, "ListActiveEntityIdentities", a0, a1)
	return r.value, r.error
}

func (e *everyStore) ListActiveEntityIdentitySurfaces(a0 context.Context, a1 string) ([]EntityIdentitySurface, error) {
	r := everyAnswer[[]EntityIdentitySurface](e, "ListActiveEntityIdentitySurfaces", a0, a1)
	return r.value, r.error
}

func (e *everyStore) ListActiveInteractionMemoryUnits(a0 context.Context, a1 string) ([]PreciseMemoryUnit, error) {
	r := everyAnswer[[]PreciseMemoryUnit](e, "ListActiveInteractionMemoryUnits", a0, a1)
	return r.value, r.error
}

func (e *everyStore) ListActiveSourceRevisions(a0 context.Context, a1 string, a2 int, a3 int) ([]MemorySourceRevision, error) {
	r := everyAnswer[[]MemorySourceRevision](e, "ListActiveSourceRevisions", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) ListActiveStates(a0 context.Context, a1 string, a2 string) ([]ActiveState, error) {
	r := everyAnswer[[]ActiveState](e, "ListActiveStates", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) ListActiveStatesRange(a0 context.Context, a1 string, a2 int, a3 int) ([]ActiveState, error) {
	r := everyAnswer[[]ActiveState](e, "ListActiveStatesRange", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) ListAuditLogs(a0 context.Context, a1 string, a2 string, a3 int) ([]AuditLog, error) {
	r := everyAnswer[[]AuditLog](e, "ListAuditLogs", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) ListBodyRepairArtifacts(a0 context.Context, a1 string, a2 string, a3 string) ([]StateRepairArtifactChange, error) {
	r := everyAnswer[[]StateRepairArtifactChange](e, "ListBodyRepairArtifacts", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) ListCanonicalStateLayers(a0 context.Context, a1 string, a2 string) ([]CanonicalStateLayer, error) {
	r := everyAnswer[[]CanonicalStateLayer](e, "ListCanonicalStateLayers", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) ListCanonicalStateLayersRange(a0 context.Context, a1 string, a2 int, a3 int) ([]CanonicalStateLayer, error) {
	r := everyAnswer[[]CanonicalStateLayer](e, "ListCanonicalStateLayersRange", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) ListCaptureVerifications(a0 context.Context, a1 string, a2 int) ([]CaptureVerificationRecord, error) {
	r := everyAnswer[[]CaptureVerificationRecord](e, "ListCaptureVerifications", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) ListCharacterEvents(a0 context.Context, a1 string, a2 string) ([]CharacterEvent, error) {
	r := everyAnswer[[]CharacterEvent](e, "ListCharacterEvents", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) ListCharacterPerspectiveMemoryUnits(a0 context.Context, a1 string, a2 string) ([]PreciseMemoryUnit, error) {
	r := everyAnswer[[]PreciseMemoryUnit](e, "ListCharacterPerspectiveMemoryUnits", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) ListCharacterStateHistory(a0 context.Context, a1 string, a2 string, a3 int, a4 int) ([]CharacterState, error) {
	r := everyAnswer[[]CharacterState](e, "ListCharacterStateHistory", a0, a1, a2, a3, a4)
	return r.value, r.error
}

func (e *everyStore) ListCharacterStates(a0 context.Context, a1 string) ([]CharacterState, error) {
	r := everyAnswer[[]CharacterState](e, "ListCharacterStates", a0, a1)
	return r.value, r.error
}

func (e *everyStore) ListCharacterStatesCurrentBefore(a0 context.Context, a1 string, a2 int) ([]CharacterState, error) {
	r := everyAnswer[[]CharacterState](e, "ListCharacterStatesCurrentBefore", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) ListChatLogs(a0 context.Context, a1 string, a2 int, a3 int) ([]ChatLog, error) {
	r := everyAnswer[[]ChatLog](e, "ListChatLogs", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) ListConsequenceRecords(a0 context.Context, a1 string, a2 int) ([]ConsequenceRecord, error) {
	r := everyAnswer[[]ConsequenceRecord](e, "ListConsequenceRecords", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) ListCriticFeedback(a0 context.Context, a1 string, a2 string, a3 int64) ([]CriticFeedback, error) {
	r := everyAnswer[[]CriticFeedback](e, "ListCriticFeedback", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) ListEpisodeSummaries(a0 context.Context, a1 string, a2 int, a3 int, a4 int) ([]EpisodeSummary, error) {
	r := everyAnswer[[]EpisodeSummary](e, "ListEpisodeSummaries", a0, a1, a2, a3, a4)
	return r.value, r.error
}

func (e *everyStore) ListEvidence(a0 context.Context, a1 string) ([]DirectEvidence, error) {
	r := everyAnswer[[]DirectEvidence](e, "ListEvidence", a0, a1)
	return r.value, r.error
}

func (e *everyStore) ListEvidenceRange(a0 context.Context, a1 string, a2 int, a3 int, a4 []int64) ([]DirectEvidence, error) {
	r := everyAnswer[[]DirectEvidence](e, "ListEvidenceRange", a0, a1, a2, a3, a4)
	return r.value, r.error
}

func (e *everyStore) ListForkLineageRecords(a0 context.Context, a1 string, a2 string, a3 int) ([]ForkLineageRecord, error) {
	r := everyAnswer[[]ForkLineageRecord](e, "ListForkLineageRecords", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) ListGeneralVectorPreciseMemoryUnits(a0 context.Context, a1 string) ([]PreciseMemoryUnit, error) {
	r := everyAnswer[[]PreciseMemoryUnit](e, "ListGeneralVectorPreciseMemoryUnits", a0, a1)
	return r.value, r.error
}

func (e *everyStore) ListInheritedWorldRules(a0 context.Context, a1 string, a2 string, a3 string) ([]WorldRule, error) {
	r := everyAnswer[[]WorldRule](e, "ListInheritedWorldRules", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) ListKGTriples(a0 context.Context, a1 string) ([]KGTriple, error) {
	r := everyAnswer[[]KGTriple](e, "ListKGTriples", a0, a1)
	return r.value, r.error
}

func (e *everyStore) ListKGTriplesRange(a0 context.Context, a1 string, a2 int, a3 int) ([]KGTriple, error) {
	r := everyAnswer[[]KGTriple](e, "ListKGTriplesRange", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) ListLatestReversibleCurrentProjectionEvents(a0 context.Context, a1 string, a2 []string) ([]StatusChangeEvent, error) {
	r := everyAnswer[[]StatusChangeEvent](e, "ListLatestReversibleCurrentProjectionEvents", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) ListMemories(a0 context.Context, a1 string, a2 int, a3 int) ([]Memory, error) {
	r := everyAnswer[[]Memory](e, "ListMemories", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) ListMemoriesRange(a0 context.Context, a1 string, a2 int, a3 int, a4 []int64) ([]Memory, error) {
	r := everyAnswer[[]Memory](e, "ListMemoriesRange", a0, a1, a2, a3, a4)
	return r.value, r.error
}

func (e *everyStore) ListPendingThreads(a0 context.Context, a1 string, a2 string) ([]PendingThread, error) {
	r := everyAnswer[[]PendingThread](e, "ListPendingThreads", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) ListPsychologyBranches(a0 context.Context, a1 string, a2 int) ([]PsychologyBranch, error) {
	r := everyAnswer[[]PsychologyBranch](e, "ListPsychologyBranches", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) ListReversibleStatusCurrentValues(a0 context.Context, a1 string, a2 string, a3 []string) ([]StatusCurrentValue, error) {
	r := everyAnswer[[]StatusCurrentValue](e, "ListReversibleStatusCurrentValues", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) ListReviewedEntityIdentityLinks(a0 context.Context, a1 string) ([]EntityIdentityLink, error) {
	r := everyAnswer[[]EntityIdentityLink](e, "ListReviewedEntityIdentityLinks", a0, a1)
	return r.value, r.error
}

func (e *everyStore) ListSessions(a0 context.Context) ([]SessionSummary, error) {
	r := everyAnswer[[]SessionSummary](e, "ListSessions", a0)
	return r.value, r.error
}

func (e *everyStore) ListSourceRevisions(a0 context.Context, a1 string, a2 int, a3 int) ([]MemorySourceRevision, error) {
	r := everyAnswer[[]MemorySourceRevision](e, "ListSourceRevisions", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) ListStatusChangeEvents(a0 context.Context, a1 string, a2 string, a3 string, a4 string, a5 int) ([]StatusChangeEvent, error) {
	r := everyAnswer[[]StatusChangeEvent](e, "ListStatusChangeEvents", a0, a1, a2, a3, a4, a5)
	return r.value, r.error
}

func (e *everyStore) ListStatusCurrentValues(a0 context.Context, a1 string, a2 string, a3 string, a4 string, a5 int) ([]StatusCurrentValue, error) {
	r := everyAnswer[[]StatusCurrentValue](e, "ListStatusCurrentValues", a0, a1, a2, a3, a4, a5)
	return r.value, r.error
}

func (e *everyStore) ListStatusEffects(a0 context.Context, a1 string, a2 string, a3 string, a4 string, a5 int) ([]StatusEffect, error) {
	r := everyAnswer[[]StatusEffect](e, "ListStatusEffects", a0, a1, a2, a3, a4, a5)
	return r.value, r.error
}

func (e *everyStore) ListStatusSchemaDefinitions(a0 context.Context, a1 string, a2 string, a3 int) ([]StatusSchemaDefinition, error) {
	r := everyAnswer[[]StatusSchemaDefinition](e, "ListStatusSchemaDefinitions", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) ListStatusSchemaProposals(a0 context.Context, a1 string, a2 string, a3 int) ([]StatusSchemaProposal, error) {
	r := everyAnswer[[]StatusSchemaProposal](e, "ListStatusSchemaProposals", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) ListStorylines(a0 context.Context, a1 string) ([]Storyline, error) {
	r := everyAnswer[[]Storyline](e, "ListStorylines", a0, a1)
	return r.value, r.error
}

func (e *everyStore) ListThemeOffscreenCarries(a0 context.Context, a1 string, a2 string, a3 int) ([]ThemeOffscreenCarryRecord, error) {
	r := everyAnswer[[]ThemeOffscreenCarryRecord](e, "ListThemeOffscreenCarries", a0, a1, a2, a3)
	return r.value, r.error
}

func (e *everyStore) ListWorldRules(a0 context.Context, a1 string) ([]WorldRule, error) {
	r := everyAnswer[[]WorldRule](e, "ListWorldRules", a0, a1)
	return r.value, r.error
}

func (e *everyStore) MemoryAdmissionWritesEnabled() bool { return !e.off }

func (e *everyStore) MemoryDerivationLifecycleEnabled() bool { return !e.off }

func (e *everyStore) MemoryReprocessingStatesForTurns(a0 context.Context, a1 string, a2 []int) (map[int]string, error) {
	r := everyAnswer[map[int]string](e, "MemoryReprocessingStatesForTurns", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) NextMemoryReprocessingWakeAt(a0 context.Context) (time.Time, error) {
	r := everyAnswer[time.Time](e, "NextMemoryReprocessingWakeAt", a0)
	return r.value, r.error
}

func (e *everyStore) PatchPendingThread(a0 context.Context, a1 int64, a2 map[string]any) ([]string, error) {
	r := everyAnswer[[]string](e, "PatchPendingThread", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) PatchPendingThreadTrust(a0 context.Context, a1 int64, a2 map[string]any) ([]string, error) {
	r := everyAnswer[[]string](e, "PatchPendingThreadTrust", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) PatchStoryline(a0 context.Context, a1 int64, a2 map[string]any) ([]string, error) {
	r := everyAnswer[[]string](e, "PatchStoryline", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) PatchStorylineTrust(a0 context.Context, a1 int64, a2 map[string]any) ([]string, error) {
	r := everyAnswer[[]string](e, "PatchStorylineTrust", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) PreciseMemoryWritesEnabled() bool { return !e.off }

func (e *everyStore) ReadSessionStateSnapshot(a0 context.Context, a1 string) (*SessionStateSnapshot, error) {
	r := everyAnswer[*SessionStateSnapshot](e, "ReadSessionStateSnapshot", a0, a1)
	return r.value, r.error
}

func (e *everyStore) RegisterAcceptedSourceRevision(a0 context.Context, a1 *MemorySourceRevision) (SourceRevisionRegistration, error) {
	r := everyAnswer[SourceRevisionRegistration](e, "RegisterAcceptedSourceRevision", a0, a1)
	return r.value, r.error
}

func (e *everyStore) ReplaceLogicalTurn(a0 context.Context, a1 LogicalTurnReplacement) error {
	return everyAnswer[struct{}](e, "ReplaceLogicalTurn", a0, a1).error
}

func (e *everyStore) ResolveReviewedCanonicalEntityID(a0 context.Context, a1 string, a2 string) (string, error) {
	r := everyAnswer[string](e, "ResolveReviewedCanonicalEntityID", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) ResolveUniqueActiveEntityIDBySurface(a0 context.Context, a1 string, a2 string) (string, error) {
	r := everyAnswer[string](e, "ResolveUniqueActiveEntityIDBySurface", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) ResolveUniqueActiveEntityIdentityBySurface(a0 context.Context, a1 string, a2 string) (ResolvedEntityIdentity, error) {
	r := everyAnswer[ResolvedEntityIdentity](e, "ResolveUniqueActiveEntityIdentityBySurface", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) RollbackCanonicalTail(a0 context.Context, a1 LogicalTurnRollback) error {
	return everyAnswer[struct{}](e, "RollbackCanonicalTail", a0, a1).error
}

func (e *everyStore) SaveActiveState(a0 context.Context, a1 *ActiveState) error {
	return everyAnswer[struct{}](e, "SaveActiveState", a0, a1).error
}

func (e *everyStore) SaveAuditLog(a0 context.Context, a1 *AuditLog) error {
	return everyAnswer[struct{}](e, "SaveAuditLog", a0, a1).error
}

func (e *everyStore) SaveCanonicalStateLayer(a0 context.Context, a1 *CanonicalStateLayer) error {
	return everyAnswer[struct{}](e, "SaveCanonicalStateLayer", a0, a1).error
}

func (e *everyStore) SaveCaptureVerification(a0 context.Context, a1 CaptureVerificationRecord) (CaptureVerificationRecord, error) {
	r := everyAnswer[CaptureVerificationRecord](e, "SaveCaptureVerification", a0, a1)
	return r.value, r.error
}

func (e *everyStore) SaveCharacterEvent(a0 context.Context, a1 *CharacterEvent) error {
	return everyAnswer[struct{}](e, "SaveCharacterEvent", a0, a1).error
}

func (e *everyStore) SaveCharacterState(a0 context.Context, a1 *CharacterState) error {
	return everyAnswer[struct{}](e, "SaveCharacterState", a0, a1).error
}

func (e *everyStore) SaveChatLog(a0 context.Context, a1 *ChatLog) error {
	return everyAnswer[struct{}](e, "SaveChatLog", a0, a1).error
}

func (e *everyStore) SaveConsequenceRecord(a0 context.Context, a1 ConsequenceRecord) (ConsequenceRecord, error) {
	r := everyAnswer[ConsequenceRecord](e, "SaveConsequenceRecord", a0, a1)
	return r.value, r.error
}

func (e *everyStore) SaveCriticFeedback(a0 context.Context, a1 *CriticFeedback) error {
	return everyAnswer[struct{}](e, "SaveCriticFeedback", a0, a1).error
}

func (e *everyStore) SaveCriticInputSnapshot(a0 context.Context, a1 string, a2 string, a3 string, a4 string, a5 time.Time) error {
	return everyAnswer[struct{}](e, "SaveCriticInputSnapshot", a0, a1, a2, a3, a4, a5).error
}

func (e *everyStore) SaveEffectiveInput(a0 context.Context, a1 *EffectiveInput) error {
	return everyAnswer[struct{}](e, "SaveEffectiveInput", a0, a1).error
}

func (e *everyStore) SaveEntity(a0 context.Context, a1 *Entity) error {
	return everyAnswer[struct{}](e, "SaveEntity", a0, a1).error
}

func (e *everyStore) SaveEntityIdentity(a0 context.Context, a1 *EntityIdentity) error {
	return everyAnswer[struct{}](e, "SaveEntityIdentity", a0, a1).error
}

func (e *everyStore) SaveEntityIdentityArtifactBinding(a0 context.Context, a1 *EntityIdentityArtifactBinding) error {
	return everyAnswer[struct{}](e, "SaveEntityIdentityArtifactBinding", a0, a1).error
}

func (e *everyStore) SaveEntityIdentityLink(a0 context.Context, a1 *EntityIdentityLink) error {
	return everyAnswer[struct{}](e, "SaveEntityIdentityLink", a0, a1).error
}

func (e *everyStore) SaveEntityIdentitySurface(a0 context.Context, a1 *EntityIdentitySurface) error {
	return everyAnswer[struct{}](e, "SaveEntityIdentitySurface", a0, a1).error
}

func (e *everyStore) SaveEpisodeSummary(a0 context.Context, a1 *EpisodeSummary) error {
	return everyAnswer[struct{}](e, "SaveEpisodeSummary", a0, a1).error
}

func (e *everyStore) SaveEvidence(a0 context.Context, a1 *DirectEvidence) error {
	return everyAnswer[struct{}](e, "SaveEvidence", a0, a1).error
}

func (e *everyStore) SaveForkLineageRecord(a0 context.Context, a1 ForkLineageRecord) (ForkLineageRecord, error) {
	r := everyAnswer[ForkLineageRecord](e, "SaveForkLineageRecord", a0, a1)
	return r.value, r.error
}

func (e *everyStore) SaveKGTriple(a0 context.Context, a1 *KGTriple) error {
	return everyAnswer[struct{}](e, "SaveKGTriple", a0, a1).error
}

func (e *everyStore) SaveMemory(a0 context.Context, a1 *Memory) error {
	return everyAnswer[struct{}](e, "SaveMemory", a0, a1).error
}

func (e *everyStore) SavePendingThread(a0 context.Context, a1 *PendingThread) error {
	return everyAnswer[struct{}](e, "SavePendingThread", a0, a1).error
}

func (e *everyStore) SavePreciseMemoryUnit(a0 context.Context, a1 *PreciseMemoryUnit) (bool, error) {
	r := everyAnswer[bool](e, "SavePreciseMemoryUnit", a0, a1)
	return r.value, r.error
}

func (e *everyStore) SavePsychologyBranch(a0 context.Context, a1 PsychologyBranch) (PsychologyBranch, error) {
	r := everyAnswer[PsychologyBranch](e, "SavePsychologyBranch", a0, a1)
	return r.value, r.error
}

func (e *everyStore) SaveSpeakerAttribution(a0 context.Context, a1 *SpeakerAttribution) error {
	return everyAnswer[struct{}](e, "SaveSpeakerAttribution", a0, a1).error
}

func (e *everyStore) SaveStatusChangeEvent(a0 context.Context, a1 StatusChangeEvent) (StatusChangeEvent, error) {
	r := everyAnswer[StatusChangeEvent](e, "SaveStatusChangeEvent", a0, a1)
	return r.value, r.error
}

func (e *everyStore) SaveStatusCurrentValue(a0 context.Context, a1 StatusCurrentValue) (StatusCurrentValue, error) {
	r := everyAnswer[StatusCurrentValue](e, "SaveStatusCurrentValue", a0, a1)
	return r.value, r.error
}

func (e *everyStore) SaveStatusEffect(a0 context.Context, a1 StatusEffect) (StatusEffect, error) {
	r := everyAnswer[StatusEffect](e, "SaveStatusEffect", a0, a1)
	return r.value, r.error
}

func (e *everyStore) SaveStatusSchemaDefinitions(a0 context.Context, a1 []StatusSchemaDefinition) ([]StatusSchemaDefinition, error) {
	r := everyAnswer[[]StatusSchemaDefinition](e, "SaveStatusSchemaDefinitions", a0, a1)
	return r.value, r.error
}

func (e *everyStore) SaveStatusSchemaProposal(a0 context.Context, a1 StatusSchemaProposal) (StatusSchemaProposal, error) {
	r := everyAnswer[StatusSchemaProposal](e, "SaveStatusSchemaProposal", a0, a1)
	return r.value, r.error
}

func (e *everyStore) SaveStoryline(a0 context.Context, a1 *Storyline) error {
	return everyAnswer[struct{}](e, "SaveStoryline", a0, a1).error
}

func (e *everyStore) SaveThemeOffscreenCarry(a0 context.Context, a1 ThemeOffscreenCarryRecord) (ThemeOffscreenCarryRecord, error) {
	r := everyAnswer[ThemeOffscreenCarryRecord](e, "SaveThemeOffscreenCarry", a0, a1)
	return r.value, r.error
}

func (e *everyStore) SaveTrust(a0 context.Context, a1 *Trust) error {
	return everyAnswer[struct{}](e, "SaveTrust", a0, a1).error
}

func (e *everyStore) SaveWorldRule(a0 context.Context, a1 *WorldRule) error {
	return everyAnswer[struct{}](e, "SaveWorldRule", a0, a1).error
}

func (e *everyStore) Stats(a0 context.Context) (StatsResult, error) {
	r := everyAnswer[StatsResult](e, "Stats", a0)
	return r.value, r.error
}

func (e *everyStore) UpdateCaptureVerificationRepair(a0 context.Context, a1 int64, a2 string, a3 string, a4 string, a5 int64, a6 bool) error {
	return everyAnswer[struct{}](e, "UpdateCaptureVerificationRepair", a0, a1, a2, a3, a4, a5, a6).error
}

func (e *everyStore) UpdateConsequenceRecordStatus(a0 context.Context, a1 int64, a2 string, a3 int) error {
	return everyAnswer[struct{}](e, "UpdateConsequenceRecordStatus", a0, a1, a2, a3).error
}

func (e *everyStore) UpdateDirectEvidenceExplorerFields(a0 context.Context, a1 string, a2 int64, a3 DirectEvidenceExplorerPatch) error {
	return everyAnswer[struct{}](e, "UpdateDirectEvidenceExplorerFields", a0, a1, a2, a3).error
}

func (e *everyStore) UpdateKGTripleExplorerFields(a0 context.Context, a1 string, a2 int64, a3 KGTripleExplorerPatch) error {
	return everyAnswer[struct{}](e, "UpdateKGTripleExplorerFields", a0, a1, a2, a3).error
}

func (e *everyStore) UpdateMemoryExplorerFields(a0 context.Context, a1 string, a2 int64, a3 MemoryExplorerPatch) error {
	return everyAnswer[struct{}](e, "UpdateMemoryExplorerFields", a0, a1, a2, a3).error
}

func (e *everyStore) UpdateMemoryImportance(a0 context.Context, a1 string, a2 int64, a3 float64) error {
	return everyAnswer[struct{}](e, "UpdateMemoryImportance", a0, a1, a2, a3).error
}

func (e *everyStore) UpdatePsychologyBranchStatus(a0 context.Context, a1 int64, a2 string, a3 int) error {
	return everyAnswer[struct{}](e, "UpdatePsychologyBranchStatus", a0, a1, a2, a3).error
}

func (e *everyStore) UpdateStatusEffectState(a0 context.Context, a1 int64, a2 string, a3 string, a4 int) error {
	return everyAnswer[struct{}](e, "UpdateStatusEffectState", a0, a1, a2, a3, a4).error
}

func (e *everyStore) UpdateStatusSchemaProposalReview(a0 context.Context, a1 int64, a2 string, a3 string, a4 string) error {
	return everyAnswer[struct{}](e, "UpdateStatusSchemaProposalReview", a0, a1, a2, a3, a4).error
}

func (e *everyStore) UpdateThemeOffscreenCarryStatus(a0 context.Context, a1 int64, a2 string, a3 int) error {
	return everyAnswer[struct{}](e, "UpdateThemeOffscreenCarryStatus", a0, a1, a2, a3).error
}

func (e *everyStore) UpsertGuidancePlanState(a0 context.Context, a1 *GuidancePlanState) error {
	return everyAnswer[struct{}](e, "UpsertGuidancePlanState", a0, a1).error
}

func (e *everyStore) WithdrawMemoryVectorOperations(a0 context.Context, a1 []string, a2 string) (int, error) {
	r := everyAnswer[int](e, "WithdrawMemoryVectorOperations", a0, a1, a2)
	return r.value, r.error
}

func (e *everyStore) WithdrawSessionQueues(a0 context.Context, a1 string, a2 string) (int, int, error) {
	r := everyAnswer[int](e, "WithdrawSessionQueues", a0, a1, a2)
	return r.value, r.value, r.error
}

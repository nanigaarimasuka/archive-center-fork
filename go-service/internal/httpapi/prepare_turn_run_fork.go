package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/risulongmemory/archive-center-go/internal/dto"
	"github.com/risulongmemory/archive-center-go/internal/pdfmemory"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

// prepareTurnRun is one /prepare-turn request on its way through the steps of
// handlePrepareTurn. It holds what one step leaves for the later ones.
type prepareTurnRun struct {
	// The request.
	s *Server
	w http.ResponseWriter
	r *http.Request

	// Set by handlePrepareTurn itself.
	measurement           *prepareTurnMeasurement
	timing                *backendTimingTrace
	decodeStartedAt       time.Time
	request               dto.PrepareTurnContractRequest
	req                   dto.PrepareTurnRequest
	sid                   string
	prepareSourceContract dto.PrepareTurnSourceContractProjectionV1
	diagnosticID          string
	diagnosticCtx         context.Context

	// From checkInput.
	currentInputDecision         dto.PrepareTurnCurrentInputDecisionV1
	sessionBootstrap             dto.PrepareTurnSessionBootstrapV1
	hostContextSnapshot          dto.PrepareTurnRisuHostContextSnapshotV1
	hostContextReferenceEvidence dto.PrepareTurnHostContextReferenceEvidenceV1
	turnFinalizationMode         string
	turnFinalizationPolicy       map[string]any
	responseProjection           string
	currentLogicalTurnTrace      map[string]any
	currentTurnFence             int

	// From checkMigration.
	workflowRequestID string

	// From resolveSettings.
	memoryTransportMode              string
	maxInjectionChars                int
	memoryBudgetResolution           map[string]any
	narrativeSupportMaxChars         int
	publisherGuidanceFormat          string
	referenceBudgetBasisChars        int
	lorebookReferenceMaxChars        int
	maxInputContextChars             int
	injectionEnabled                 bool
	inputContextEnabled              bool
	memoryTopK                       int
	referenceRecallLimit             int
	supportRecallLimit               int
	referenceInjectionSettingEnabled bool
	rawUserInput                     string
	turnIndex                        int
	priorityMemoryRequest            dto.PrepareTurnRequest
	priorityMemoryQuery              string
	priorityMemoryQuerySource        string
	priorityMemoryQuerySet           []string
	languageContext                  map[string]any

	// From resolveScope.
	perspectiveContext             map[string]any
	bodyConfig                     bodyTrackingConfig
	historyScope                   prepareTurnHistoryScope
	priorityPreciseUnits           map[string][]store.PreciseMemoryUnit
	priorityPreciseCandidateLimits map[string]int
	priorityPreciseCandidateTrace  map[string]any

	// From startReads, cleared once their rows are read.
	reads prepareTurnReads

	// From recallVectors.
	vectorRecall      prepareTurnVectorRecallResult
	vectorShadow      map[string]any
	vectorMemoryIDs   []int64
	vectorEvidenceIDs []int64

	// From readRows.
	memories                            []store.Memory
	kgTriples                           []store.KGTriple
	evidence                            []store.DirectEvidence
	chatLogs                            []store.ChatLog
	resumePack                          *store.ResumePack
	storylines                          []store.Storyline
	worldRules                          []store.WorldRule
	charStates                          []store.CharacterState
	charEvents                          []store.CharacterEvent
	pendingThreads                      []store.PendingThread
	activeStates                        []store.ActiveState
	canonicalLayers                     []store.CanonicalStateLayer
	memoryReadErr                       error
	kgReadErr                           error
	characterStateReadErr               error
	canonicalStateReadErr               error
	pendingThreadReadErr                error
	episodeSums                         []store.EpisodeSummary
	personaEntries                      []store.PersonaMemoryEntry
	characterPrivateMemories            []store.ProtagonistEntityMemory
	attachedCharacterPrivateMemoryCount int
	entityOwnerIndexCount               int
	entityOwnerScopeMatchCount          int
	entityMemoryReadCount               int
	entityMemoryReadPolicy              string
	narrativeCurrentValues              []store.StatusCurrentValue
	storyClockCurrentValues             []store.StatusCurrentValue
	bodyTrackingCurrentValues           []store.StatusCurrentValue
	reversibleCurrentValues             []store.StatusCurrentValue
	characterPerspectiveUnits           []store.PreciseMemoryUnit
	activeInteractionUnits              []store.PreciseMemoryUnit
	prioritySemanticFacts               []prepareTurnPrioritySemanticFact
	prioritySemanticTrace               map[string]any
	characterMemoryReadContext          map[string]any
	readErrs                            []error
	readsOK                             int
	sessionStateReads                   map[string]bool
	materializationTrace                map[string]any
	storeReadsStartedAt                 time.Time

	// From selectLorebook.
	previousCompletedContextLogs   []store.ChatLog
	previousCompletedContextSource string
	lorebookReference              prepareTurnLorebookReferenceResult
	multiConfig                    multiAgentSettings
	multiConfigErr                 error

	// From filterRecollections.
	entityIdentityAliases map[string]any
	recollectionRelevance map[string]any

	// From selectState.
	degraded                              bool
	referenceOperationalEnabled           bool
	fallbackReason                        string
	storylineSelection                    storylineSupervisorSelection
	selectedStorylines                    []store.Storyline
	profile                               string
	guideStrength                         string
	guideMode                             string
	guideDisabled                         bool
	currentStoryClock19                   map[string]any
	activeInteractionPacket               map[string]any
	activeInteractionPublicCandidateText  string
	activeInteractionGuardedCandidateText string
	characterPerspectivePacket            map[string]any
	characterPerspectiveCandidateText     string
	reversibleStatePacket                 map[string]any
	reversibleStateText                   string
	memoryInjectionBudget                 int

	// From assembleMemory.
	injectionAssembly            prepareTurnInjectionAssembly
	retrievalDocuments           func() []map[string]any
	memoryDeliveryText           string
	activeInteractionPublicText  string
	activeInteractionGuardedText string
	characterPerspectiveText     string
	memoryAssemblyTiming         map[string]any

	// From recallReferences.
	referenceRecall           referenceRecallResult
	referenceBudgetPolicy     referenceInjectionBudgetPolicy
	primaryCanonBase          primaryCanonBaseResult
	referenceCandidateRecall  referenceRecallResult
	referenceInjectionEnabled bool
	referenceInjectionText    string
	referenceInjectedCount    int
	referenceSceneUsedChars   int
	referenceText             string
	memoryAndStateText        string
	bodyMemoryBudget          map[string]any
	bodyMemoryText            string
	secretMemoryBudget        map[string]any
	secretMemoryText          string
	mainMemoryAndStateText    string
	injectionTruncated        bool

	// From selectInputContext.
	inputContextText      string
	inputContextTruncated bool
	inputContextSource    string
	injectionText         string

	// From buildInputPacks.
	responseAssemblyStartedAt    time.Time
	temporalRelationLedger19     []map[string]any
	temporalSupportPacket        map[string]any
	requestType                  string
	applyMode                    string
	promptAssembly               map[string]any
	evidenceCounts               map[string]any
	sectionSummary               []map[string]any
	supervisorInputPack          map[string]any
	criticInputPack              map[string]any
	injectionPack                map[string]any
	recallResult                 map[string]any
	packetMode                   string
	injectionOut                 any
	inputContextOut              any
	sessionState                 map[string]any
	narrativeControl             map[string]any
	continuityPack               map[string]any
	progressionLedger            map[string]any
	personaRecollection          map[string]any
	characterPrivateRecollection map[string]any

	// From describeRetrieval.
	retrievalRoleBoundary                    map[string]any
	retrievalIndexIR                         map[string]any
	retrievalExtendAuthority                 map[string]any
	temporalReadValidityFirst                map[string]any
	sessionMemoryBoundary                    map[string]any
	bridgePromotionEntry                     map[string]any
	sessionFirstPermanentFallbackReadRule    map[string]any
	promotionWaitVisibility                  map[string]any
	retrievalUnitsIR                         map[string]any
	directEvidenceDualRepresentation         map[string]any
	sourceTaggedRetrievalUnitSurface         map[string]any
	rawTurnSpanMetadata                      map[string]any
	signalMixContract                        map[string]any
	queryClassRouting                        map[string]any
	retrievalResultInspection                map[string]any
	sparseTailRecall                         map[string]any
	validityWindowReading                    map[string]any
	truthCoexistenceRules                    map[string]any
	temporalDisambiguationContract           map[string]any
	promotionLagInvisibilitySplit            map[string]any
	sessionPermanentAuthorityReplay          map[string]any
	normalizedUnitSupportOnlyReplay          map[string]any
	multiSignalRetrievalInspectionReplay     map[string]any
	validityWindowTemporalReplay             map[string]any
	sourceTaggedAuthorityAwareAssemblyReplay map[string]any
	criticTruncationSpilloverReplay          map[string]any
	sessionPartitionedIndex                  map[string]any
	indexLifecycle                           map[string]any
	sourceLookupAudit                        map[string]any
	runtimeToggle                            map[string]any

	// From prepareGuidance.
	inputAnchorGovernor          map[string]any
	boundedMemoryDeliveryLineage map[string]any
	responseExecutionContract    map[string]any
	preprocessingNotes           map[string]any
	guideEligibility             map[string]any
	guideEligible                bool
	guidanceItems                []prepareTurnGuidanceItem
	supervisorCallStatus         string
	supervisorCallReason         string
	supervisorResult             map[string]any
	supervisorEnabled            bool
	executionContractReady       bool

	// From planPayload.
	payloadApplicationPlan  map[string]any
	memoryTransportPlan     map[string]any
	memoryTransportPayload  map[string]any
	sourceToPayloadLineage  map[string]any
	memoryInjectionBaseline map[string]any

	// From describeAnswer.
	helperBudgetGovernorTrace map[string]any
	tracePreview              map[string]any
	writebackPreview          map[string]any
	shadowCompareRecord       map[string]any
	inputTransparencyModel    map[string]any
	effectiveInputPreview     map[string]any
	backendTiming             map[string]any
	turnWorkflowHUD           any
	publisherCallBudgetLedger any
}

// prepareTurnReads are the reads that run while the vector search is waited for.
type prepareTurnReads struct {
	characterMemory     *prepareTurnPrefetch[map[string]any]
	characterStatesName string
	characterStates     *prepareTurnPrefetch[[]store.CharacterState]
	interaction         *prepareTurnPrefetch[[]store.PreciseMemoryUnit]
	perspective         *prepareTurnPrefetch[[]store.PreciseMemoryUnit]
	memories            *prepareTurnPrefetch[[]store.Memory]
	recall              *prepareTurnPrefetch[map[prepareTurnMemoryKey]prepareTurnRecallMemory]
	kg                  *prepareTurnPrefetch[[]store.KGTriple]
	chatLogs            *prepareTurnPrefetch[[]store.ChatLog]
	resumePack          *prepareTurnPrefetch[*store.ResumePack]
	storylines          *prepareTurnPrefetch[[]store.Storyline]
	worldRules          *prepareTurnPrefetch[[]store.WorldRule]
	characterEvents     *prepareTurnPrefetch[[]store.CharacterEvent]
	pendingThreads      *prepareTurnPrefetch[[]store.PendingThread]
	activeStates        *prepareTurnPrefetch[[]store.ActiveState]
	canonicalLayers     *prepareTurnPrefetch[[]store.CanonicalStateLayer]
	episodeSummaries    *prepareTurnPrefetch[[]store.EpisodeSummary]
	personaEntries      *prepareTurnPrefetch[[]store.PersonaMemoryEntry]
	entityOwners        *prepareTurnPrefetch[[]store.ProtagonistEntityMemoryOwner]
	narrativeValues     *prepareTurnPrefetch[[]store.StatusCurrentValue]
	clockValues         *prepareTurnPrefetch[[]store.StatusCurrentValue]
	reversibleValues    *prepareTurnPrefetch[[]store.StatusCurrentValue]
}

// checkInput decides which user input the request is about and which turn it
// belongs to. It answers by itself when no memory may be read.
func (run *prepareTurnRun) checkInput() (answered bool) {
	run.r = run.r.WithContext(run.s.withBackupLLMWorkflowNotice(run.diagnosticCtx, run.diagnosticID))
	if !clientDebugRequested(run.r) {
		run.r = run.r.WithContext(withQueryEmbeddingCache(run.r.Context()))
	}
	var enforceCurrentInputContract bool
	run.currentInputDecision, enforceCurrentInputContract = buildPrepareTurnCurrentInputDecision(run.request, run.sid)
	run.sessionBootstrap = buildPrepareTurnSessionBootstrap(run.request, run.sid)
	run.hostContextSnapshot = buildPrepareTurnRisuHostContextSnapshot(run.request, run.sid)
	run.hostContextReferenceEvidence = buildPrepareTurnHostContextReferenceEvidence(run.hostContextSnapshot)
	run.turnFinalizationMode = normalizePrepareTurnFinalizationMode(stringPtrValue(run.req.Settings.TurnFinalizationMode, prepareTurnFinalizationImmediate))
	run.turnFinalizationPolicy = buildPrepareTurnFinalizationPolicy(run.turnFinalizationMode)
	run.responseProjection = strings.TrimSpace(run.request.ResponseProjection)
	if slog.Default().Enabled(run.r.Context(), slog.LevelDebug) {
		group, ordinal := prepareTurnObservedInputGroup(run.request.HostObservations, stringPtrValue(run.currentInputDecision.SelectedObservationRef, ""))
		slog.DebugContext(run.r.Context(), "prepare input decision", "request_id", run.diagnosticID,
			"source_decision_only", run.request.SourceDecisionOnly, "status", run.currentInputDecision.Status,
			"reason", run.currentInputDecision.ReasonCode, "ownership", run.currentInputDecision.RequestOwnership,
			"input_count", len(group), "input_group_ordinal", ordinal, "requested_turn", intPtrValue(run.req.TurnIndex, 0))
	}
	if run.request.SourceDecisionOnly {
		writeJSON(run.w, http.StatusOK, map[string]any{
			"backend_instance_id":             run.s.backendInstanceID(),
			"source_contract":                 run.prepareSourceContract,
			"current_input_decision":          run.currentInputDecision,
			"message_source_envelope":         run.currentInputDecision.Envelope,
			"session_bootstrap":               run.sessionBootstrap,
			"risu_host_context_snapshot":      run.hostContextSnapshot,
			"host_context_reference_evidence": run.hostContextReferenceEvidence,
		})
		return true
	}
	if enforceCurrentInputContract && (!run.currentInputDecision.MemoryReadsAllowed || !run.currentInputDecision.ContextInjectionEligible) {
		run.timing.addElapsed("source_decision", run.decodeStartedAt)
		writeJSON(run.w, http.StatusOK, map[string]any{
			"status":                          "ok",
			"backend_instance_id":             run.s.backendInstanceID(),
			"source":                          "shadow",
			"chat_session_id":                 run.sid,
			"generated_at":                    time.Now().UTC().Format(time.RFC3339),
			"request_type":                    stringPtrValue(run.req.RequestType, "model"),
			"fallback_reason":                 run.currentInputDecision.ReasonCode,
			"effective_user_input":            "",
			"injection_text":                  "",
			"input_context_text":              "",
			"source_contract":                 run.prepareSourceContract,
			"current_input_decision":          run.currentInputDecision,
			"message_source_envelope":         run.currentInputDecision.Envelope,
			"session_bootstrap":               run.sessionBootstrap,
			"risu_host_context_snapshot":      run.hostContextSnapshot,
			"host_context_reference_evidence": run.hostContextReferenceEvidence,
			"turn_finalization_policy":        run.turnFinalizationPolicy,
			"recall_result": map[string]any{
				"status": "not_applicable", "reason": run.currentInputDecision.ReasonCode,
			},
			"reference_recall": map[string]any{
				"status": "not_applicable", "reason": run.currentInputDecision.ReasonCode, "items": []any{},
			},
			"reference_injection": map[string]any{
				"enabled": false, "applied": false, "selected_count": 0, "injected_count": 0,
			},
			"trace_preview": map[string]any{
				"would_call_llm": false, "would_write": false, "store_reads": 0,
				"source_suppressed": true, "reason": run.currentInputDecision.ReasonCode,
			},
			"backend_timing": run.timing.snapshot(),
		})
		return true
	}
	if enforceCurrentInputContract {
		run.req.RawUserInput = &run.currentInputDecision.EffectiveUserInput
	}
	slog.DebugContext(run.r.Context(), "turn position lookup started", "request_id", run.diagnosticID)
	var currentLogicalTurn int
	currentLogicalTurn, run.currentLogicalTurnTrace = run.s.resolvePrepareTurnCurrentLogicalTurn(run.r.Context(), run.request, run.currentInputDecision, run.sid)
	slog.DebugContext(run.r.Context(), "turn position lookup finished", "request_id", run.diagnosticID,
		"turn_index", currentLogicalTurn, "resolution", run.currentLogicalTurnTrace)
	if currentLogicalTurn > 0 {
		run.req.TurnIndex = &currentLogicalTurn
		run.request.PrepareTurnRequest.TurnIndex = run.req.TurnIndex
		turnResolutionStatus := extractionStringFromAny(run.currentLogicalTurnTrace["status"])
		if turnResolutionStatus == "resolved" {
			run.currentTurnFence = currentLogicalTurn
		}
	}
	if run.req.Settings.CoreObjectiveMemoryMaxItems != nil && *run.req.Settings.CoreObjectiveMemoryMaxItems <= 0 {
		writeError(run.w, http.StatusBadRequest, "invalid_setting", "core_objective_memory_max_items must be at least 1 when provided")
		return true
	}
	return false
}

// checkMigration refuses a session that is being copied and starts the turn's
// progress display.
func (run *prepareTurnRun) checkMigration() (answered bool) {
	migrationStartedAt := time.Now()
	if lock, err := run.s.sessionMigrationSourceLock(run.r.Context(), run.sid); err != nil {
		writeInternalError(run.w, err.Error())
		return true
	} else if lock != nil {
		run.timing.addElapsed("migration_guard", migrationStartedAt)
		writeJSON(run.w, http.StatusOK, map[string]any{
			"status":                          "ok",
			"backend_instance_id":             run.s.backendInstanceID(),
			"source":                          "shadow",
			"chat_session_id":                 run.sid,
			"generated_at":                    time.Now().UTC().Format(time.RFC3339),
			"request_type":                    stringPtrValue(run.req.RequestType, "model"),
			"fallback_reason":                 "source_session_migrated_away",
			"effective_user_input":            stringPtrValue(run.req.RawUserInput, ""),
			"injection_text":                  "",
			"input_context_text":              "",
			"migration_source_lock":           sessionMigrationLockPayload(lock),
			"read_excluded":                   true,
			"read_exclusion_reason":           "source_session_migrated_away",
			"target_session_id":               lock.TargetSessionID,
			"trace_preview":                   map[string]any{"would_call_llm": false, "would_write": false, "migration_source_lock": sessionMigrationLockPayload(lock)},
			"recall_result":                   map[string]any{"status": "skipped", "reason": "source_session_migrated_away"},
			"runtime_toggle":                  map[string]any{"source_session_migrated_away": true, "target_session_id": lock.TargetSessionID},
			"warnings":                        []string{"source_session_migrated_away: continue in target_session_id " + lock.TargetSessionID},
			"backend_timing":                  run.timing.snapshot(),
			"source_contract":                 run.prepareSourceContract,
			"current_input_decision":          run.currentInputDecision,
			"message_source_envelope":         run.currentInputDecision.Envelope,
			"session_bootstrap":               run.sessionBootstrap,
			"risu_host_context_snapshot":      run.hostContextSnapshot,
			"host_context_reference_evidence": run.hostContextReferenceEvidence,
			"turn_finalization_policy":        run.turnFinalizationPolicy,
		})
		return true
	}
	run.timing.addElapsed("migration_guard", migrationStartedAt)
	run.workflowRequestID = prepareTurnWorkflowRequestID(run.prepareSourceContract, run.request)
	if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
		if run.turnFinalizationMode == prepareTurnFinalizationNextInput {
			run.s.TurnWorkflows.beginForNextInputFinalization(run.workflowRequestID, run.sid, 0)
		} else {
			run.s.TurnWorkflows.begin(run.workflowRequestID, run.sid, 0)
		}
		run.s.TurnWorkflows.setEstimatedLogicalTurn(run.workflowRequestID, intPtrValue(run.req.TurnIndex, 0))
		run.s.TurnWorkflows.setFact(run.workflowRequestID, turnWorkflowHUDFact{
			Key:         "host_observation",
			Owner:       "risu_host",
			Scope:       "current_request",
			Status:      "accepted",
			Disposition: "eligible",
			ReasonCode:  "source_observation_eligible",
			Severity:    turnWorkflowHUDSeverityNormal,
		})
		run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStagePrepareSource, "succeeded", "source_observation_eligible")
		run.s.TurnWorkflows.startStage(run.workflowRequestID, turnWorkflowStageRecall)
	}
	return false
}

// resolveSettings works out the budgets, switches and search queries.
func (run *prepareTurnRun) resolveSettings() {
	// Resolve settings from the request/default DTO contract.
	defaultSettings := dto.PrepareTurnSettings{}
	defaultSettings.ApplyDefaults()
	run.memoryTransportMode = normalizePrepareTurnMemoryTransportMode(stringPtrValue(
		run.req.Settings.MemoryTransportMode,
		stringPtrValue(defaultSettings.MemoryTransportMode, prepareTurnMemoryTransportModeText),
	))
	manualMaxInjectionChars := 0
	if run.req.Settings.MaxInjectionChars != nil {
		manualMaxInjectionChars = *run.req.Settings.MaxInjectionChars
	} else if defaultSettings.MaxInjectionChars != nil {
		manualMaxInjectionChars = *defaultSettings.MaxInjectionChars
	}
	if manualMaxInjectionChars < 0 {
		manualMaxInjectionChars = 0
	}
	run.maxInjectionChars, run.memoryBudgetResolution = resolvePrepareTurnMemoryBudget(manualMaxInjectionChars, run.req.ClientMeta)
	run.narrativeSupportMaxChars = 3000
	if run.request.NarrativeSupportMaxChars != nil {
		run.narrativeSupportMaxChars = *run.request.NarrativeSupportMaxChars
	}
	if run.narrativeSupportMaxChars < 0 {
		run.narrativeSupportMaxChars = 0
	}
	run.publisherGuidanceFormat = normalizePublisherGuidanceFormat(stringPtrValue(run.request.PublisherGuidanceFormat, "standard"))
	run.referenceBudgetBasisChars = intPtrValue(defaultSettings.ReferenceInjectionBudgetBasisChars, 3000)
	if run.req.Settings.ReferenceInjectionBudgetBasisChars != nil {
		run.referenceBudgetBasisChars = *run.req.Settings.ReferenceInjectionBudgetBasisChars
	}
	run.referenceBudgetBasisChars = maxInt(0, run.referenceBudgetBasisChars)
	run.lorebookReferenceMaxChars = intPtrValue(defaultSettings.LorebookReferenceMaxChars, 3000)
	if run.req.Settings.LorebookReferenceMaxChars != nil {
		run.lorebookReferenceMaxChars = *run.req.Settings.LorebookReferenceMaxChars
	}
	run.lorebookReferenceMaxChars = maxInt(0, run.lorebookReferenceMaxChars)
	run.maxInputContextChars = prepareTurnIntSetting(run.req.Settings.MaxInputContextChars, defaultSettings.MaxInputContextChars)
	run.injectionEnabled = true
	run.inputContextEnabled = true
	// Legacy Top K still belongs to independent reference searches. General
	// memory retrieval uses the request's Go-resolved memory character budget.
	run.memoryTopK = prepareTurnMemoryCandidateLimit(run.maxInjectionChars)
	run.referenceRecallLimit = prepareTurnIntSetting(run.req.Settings.TopK, defaultSettings.TopK)
	if run.req.Settings.ReferenceRecallLimit != nil {
		run.referenceRecallLimit = *run.req.Settings.ReferenceRecallLimit
		if run.referenceRecallLimit < 0 {
			run.referenceRecallLimit = 0
		}
	}

	if run.req.Settings.InjectionEnabled != nil {
		run.injectionEnabled = *run.req.Settings.InjectionEnabled
	}
	run.referenceInjectionSettingEnabled = run.injectionEnabled
	if run.req.Settings.ReferenceInjectionEnabled != nil {
		run.referenceInjectionSettingEnabled = *run.req.Settings.ReferenceInjectionEnabled
	}
	if run.req.Settings.InputContextEnabled != nil {
		run.inputContextEnabled = *run.req.Settings.InputContextEnabled
	}
	run.rawUserInput = stringPtrValue(run.req.RawUserInput, "")
	run.turnIndex = intPtrValue(run.req.TurnIndex, 0)
	run.priorityMemoryRequest = run.req
	run.priorityMemoryRequest.Messages = run.request.RecentConversationMessages
	recentConversationReferenceCount := prepareTurnRecentConversationReferenceLimit(run.req.Settings)
	priorityMemoryRetrievalQueries := prepareTurnRetrievalQueries(run.priorityMemoryRequest, recentConversationReferenceCount)
	run.priorityMemoryQuery, run.priorityMemoryQuerySource = prepareTurnEffectiveContinuityQuery(run.priorityMemoryRequest, recentConversationReferenceCount)
	run.priorityMemoryQuerySet = make([]string, 0, len(priorityMemoryRetrievalQueries))
	for _, query := range priorityMemoryRetrievalQueries {
		run.priorityMemoryQuerySet = append(run.priorityMemoryQuerySet, query.Text)
	}
	run.languageContext = completeTurnLanguageContextFromClientMeta(run.req.ClientMeta)
}

// resolveScope finds whose point of view and which history the turn may see.
func (run *prepareTurnRun) resolveScope() {
	run.perspectiveContext = prepareTurnPerspectiveContextFromRequest(run.req)
	pre_vectorperspectiveSpan := run.measurement.start("pre_vector.perspective")
	run.perspectiveContext = resolvePrepareTurnPerspectiveIdentity(run.r.Context(), run.s.Store, run.sid, run.perspectiveContext)
	pre_vectorperspectiveSpan.end()
	pre_vectorsettingsSpan := run.measurement.start("pre_vector.settings")
	var bodyTrackingConfigErr error
	run.bodyConfig, bodyTrackingConfigErr = run.s.effectiveBodyTrackingConfig(run.r.Context(), run.sid)
	pre_vectorsettingsSpan.end()
	if bodyTrackingConfigErr != nil {
		run.bodyConfig = bodyTrackingConfig{} // Optional settings failure never blocks ordinary preparation.
	}
	pre_vectorhistorySpan := run.measurement.start("pre_vector.history")
	run.historyScope = resolvePrepareTurnHistoryScope(run.r.Context(), run.s.Store, run.sid, run.currentTurnFence)
	pre_vectorhistorySpan.end()
	run.priorityPreciseUnits = map[string][]store.PreciseMemoryUnit{}
	run.priorityPreciseCandidateLimits = map[string]int{}
	run.priorityPreciseCandidateTrace = map[string]any{
		"contract_version": "prepare_turn.precise_fact_candidate_snapshot.v1",
		"status":           "unavailable",
		"reason":           "general_precise_memory_reader_unavailable",
		"candidate_count":  0,
		"session_count":    0,
	}
	if preciseReader, ok := run.s.Store.(store.GeneralVectorPreciseMemoryReader); ok {
		preciseReadSpan := run.measurement.start("pre_vector.precise_units")
		run.priorityPreciseUnits, run.priorityPreciseCandidateLimits, run.priorityPreciseCandidateTrace = prepareTurnLoadGeneralPreciseMemoryUnits(
			run.r.Context(),
			preciseReader,
			run.sid,
			run.historyScope,
		)
		preciseReadSpan.end()
		for _, units := range run.priorityPreciseUnits {
			run.measurement.add("input.precise_units", len(units))
			run.measurement.add("pre_vector.precise_units.text_bytes", prepareTurnMeasuredTextBytes(reflect.ValueOf(units)))
		}
	}
}

// startReads starts the reads that need nothing from the vector search.
func (run *prepareTurnRun) startReads() {
	// Reads that do not depend on vector recall start now and run while it
	// waits on the vector store and embeddings; their results and
	// measurements are taken where they were read before.
	run.reads.characterMemory = startPrepareTurnPrefetch(func() (map[string]any, error) {
		return buildPrepareTurnCharacterMemoryReadContext(run.r.Context(), run.s.Store, run.sid), nil
	})
	run.reads.characterStatesName = "db.ListCharacterStates"

	if run.s.Store != nil {
		if rangeStore, ok := run.s.Store.(store.PrepareTurnRangeStore); ok {
			run.reads.characterStatesName = "db.ListCharacterStatesCurrentBefore"
			run.reads.characterStates = startPrepareTurnPrefetch(func() ([]store.CharacterState, error) {
				return rangeStore.ListCharacterStatesCurrentBefore(run.r.Context(), run.sid, run.currentTurnFence)
			})
		} else {
			run.reads.characterStates = startPrepareTurnPrefetch(func() ([]store.CharacterState, error) {
				return run.s.Store.ListCharacterStates(run.r.Context(), run.sid)
			})
		}
	}
	// Store reads that need nothing from vector recall start here as well.
	readsCtx := run.r.Context()
	prefetchHistoryFromTurn, prefetchHistoryToTurn := 0, 0
	if run.currentTurnFence > 0 {
		prefetchHistoryToTurn = run.currentTurnFence - 1
	}

	if run.s.Store != nil {
		if interactionReader, ok := run.s.Store.(store.ActiveInteractionMemoryReader); ok {
			run.reads.interaction = startPrepareTurnPrefetch(func() ([]store.PreciseMemoryUnit, error) {
				return interactionReader.ListActiveInteractionMemoryUnits(readsCtx, run.sid)
			})
		}
		if holderID := strings.TrimSpace(extractionStringFromAny(run.perspectiveContext["current_pov_entity_id"])); holderID != "" {
			if perspectiveReader, ok := run.s.Store.(store.CharacterPerspectiveMemoryReader); ok {
				run.reads.perspective = startPrepareTurnPrefetch(func() ([]store.PreciseMemoryUnit, error) {
					return perspectiveReader.ListCharacterPerspectiveMemoryUnits(readsCtx, run.sid, holderID)
				})
			}
		}
		if rangeStore, ok := run.s.Store.(store.PrepareTurnRangeStore); ok {
			// The segments decide which memories belong to the history; rows
			// the vector search finds outside of them would not be used.
			run.reads.memories = startPrepareTurnPrefetch(func() ([]store.Memory, error) {
				return listPrepareTurnHistoryMemories(readsCtx, rangeStore, run.historyScope.Segments, nil)
			})
			run.reads.recall = startPrepareTurnRecallMemories(run.reads.memories, run.currentTurnFence)
			run.reads.kg = startPrepareTurnPrefetch(func() ([]store.KGTriple, error) {
				return listPrepareTurnHistoryKGTriples(readsCtx, rangeStore, run.historyScope.Segments)
			})
			run.reads.activeStates = startPrepareTurnPrefetch(func() ([]store.ActiveState, error) {
				return rangeStore.ListActiveStatesRange(readsCtx, run.sid, prefetchHistoryFromTurn, prefetchHistoryToTurn)
			})
			run.reads.canonicalLayers = startPrepareTurnPrefetch(func() ([]store.CanonicalStateLayer, error) {
				return rangeStore.ListCanonicalStateLayersRange(readsCtx, run.sid, prefetchHistoryFromTurn, prefetchHistoryToTurn)
			})
		} else {
			run.reads.kg = startPrepareTurnPrefetch(func() ([]store.KGTriple, error) { return run.s.Store.ListKGTriples(readsCtx, run.sid) })
			run.reads.activeStates = startPrepareTurnPrefetch(func() ([]store.ActiveState, error) { return run.s.Store.ListActiveStates(readsCtx, run.sid, "") })
			run.reads.canonicalLayers = startPrepareTurnPrefetch(func() ([]store.CanonicalStateLayer, error) {
				return run.s.Store.ListCanonicalStateLayers(readsCtx, run.sid, "")
			})
		}
		run.reads.chatLogs = startPrepareTurnPrefetch(func() ([]store.ChatLog, error) {
			return listPrepareTurnHistoryChatLogs(readsCtx, run.s.Store, run.historyScope.Segments)
		})
		run.reads.resumePack = startPrepareTurnPrefetch(func() (*store.ResumePack, error) { return run.s.Store.GetResumePack(readsCtx, run.sid, "prepare_turn") })
		run.reads.storylines = startPrepareTurnPrefetch(func() ([]store.Storyline, error) { return run.s.Store.ListStorylines(readsCtx, run.sid) })
		run.reads.worldRules = startPrepareTurnPrefetch(func() ([]store.WorldRule, error) { return run.s.Store.ListWorldRules(readsCtx, run.sid) })
		if run.responseProjection != prepareTurnProductionProjectionV1 {
			run.reads.characterEvents = startPrepareTurnPrefetch(func() ([]store.CharacterEvent, error) { return run.s.Store.ListCharacterEvents(readsCtx, run.sid, "") })
		}
		run.reads.pendingThreads = startPrepareTurnPrefetch(func() ([]store.PendingThread, error) { return run.s.Store.ListPendingThreads(readsCtx, run.sid, "") })
		episodeLimit := run.supportRecallLimit
		run.reads.episodeSummaries = startPrepareTurnPrefetch(func() ([]store.EpisodeSummary, error) {
			return run.s.Store.ListEpisodeSummaries(readsCtx, run.sid, episodeLimit, 0, 0)
		})
		if personaStore, ok := run.s.Store.(store.PersonaCapsuleStore); ok {
			run.reads.personaEntries = startPrepareTurnPrefetch(func() ([]store.PersonaMemoryEntry, error) {
				return personaStore.ListAttachedPersonaMemoryEntries(readsCtx, run.sid, 0)
			})
		}
		if _, ok := run.s.Store.(store.ProtagonistEntityMemoryStore); ok {
			if ownerStore, ok := run.s.Store.(store.ProtagonistEntityMemoryOwnerIndexStore); ok {
				run.reads.entityOwners = startPrepareTurnPrefetch(func() ([]store.ProtagonistEntityMemoryOwner, error) {
					return ownerStore.ListProtagonistEntityMemoryOwners(readsCtx, store.ProtagonistEntityMemoryFilter{
						OwnerEntityRole:     "npc",
						OwnerVisibility:     "owner_private",
						SourceChatSessionID: run.sid,
					})
				})
			}
		}
		if valueStore, ok := run.s.Store.(store.StatusCurrentValueStore); ok {
			run.reads.narrativeValues = startPrepareTurnPrefetch(func() ([]store.StatusCurrentValue, error) {
				return valueStore.ListStatusCurrentValues(readsCtx, run.sid, "", "", narrativeStateStatusKey, -1)
			})
			run.reads.clockValues = startPrepareTurnPrefetch(func() ([]store.StatusCurrentValue, error) {
				return valueStore.ListStatusCurrentValues(readsCtx, run.sid, storyClockOwnerScope, storyClockOwnerID, storyClockStatusKey, 0)
			})
		}
		if reversibleStore, ok := run.s.Store.(store.ReversibleStatusTransitionStore); ok {
			keys := reversibleStatusKeys()
			if run.bodyConfig.CycleTrackingEnabled || run.bodyConfig.AutomaticPregnancyEnabled {
				keys = append(keys, bodyTrackingStatusKey)
			}
			run.reads.reversibleValues = startPrepareTurnPrefetch(func() ([]store.StatusCurrentValue, error) {
				return reversibleStore.ListReversibleStatusCurrentValues(readsCtx, run.sid, reversibleStateOwnerScope, keys)
			})
		}
	}
}

// recallVectors searches the memories, evidence and facts close to the input.
func (run *prepareTurnRun) recallVectors() {
	vectorStartedAt := time.Now()
	run.vectorRecall = run.s.prepareTurnVectorShadowWithPreciseCandidateLimits(
		run.r.Context(),
		run.priorityMemoryRequest,
		run.memoryTopK,
		run.priorityPreciseCandidateLimits,
		run.historyScope,
	)
	run.vectorShadow = run.vectorRecall.Trace
	run.timing.addElapsed("vector_recall", vectorStartedAt)
	run.vectorShadow["candidate_policy"] = "memory_budget_comparison_windows.v1"
	run.vectorShadow["candidate_budget_chars"] = run.maxInjectionChars
	run.vectorMemoryIDs, run.vectorEvidenceIDs = prepareTurnVectorHistoryRowIDs(run.vectorShadow)
}

// readRows collects the rows the started reads bring and reads the rest.
func (run *prepareTurnRun) readRows() {
	// Read assembly from Store (no writes, no LLM).

	run.entityMemoryReadPolicy = "semantic_scope_then_all_matching_rows"

	run.prioritySemanticTrace = map[string]any{
		"contract_version": "prepare_turn.precise_fact_vector_hydration.v1",
		"status":           "unavailable", "reason": "general_precise_memory_reader_unavailable",
		"score_owner": "precise_memory_unit_vector_similarity",
	}
	var characterMemoryElapsed time.Duration
	run.characterMemoryReadContext, _, characterMemoryElapsed = run.reads.characterMemory.wait()
	run.measurement.record("db.character_memory_context", 1, characterMemoryElapsed)

	run.readErrs = []error{}
	run.sessionStateReads = map[string]bool{}
	historyFromTurn := 0
	historyToTurn := 0
	if run.currentTurnFence > 0 {
		historyToTurn = run.currentTurnFence - 1
	}
	fullSessionRangeRead := false
	run.materializationTrace = map[string]any{
		"contract_version":                "prepare_turn.materialization_trace.v1",
		"history_scope":                   map[bool]string{true: "before_current_logical_turn", false: "full_session"}[run.currentTurnFence > 0],
		"history_from_turn":               historyFromTurn,
		"history_to_turn":                 historyToTurn,
		"current_logical_turn":            run.turnIndex,
		"current_logical_turn_resolution": run.currentLogicalTurnTrace,
		"range_store_used":                false,
		"bounded_history_store":           false,
		"vector_memory_include_count":     len(run.vectorMemoryIDs),
		"vector_evidence_include_count":   len(run.vectorEvidenceIDs),
		"worldline_history_scope":         prepareTurnHistoryScopeTrace(run.historyScope),
	}

	run.storeReadsStartedAt = time.Now()
	if run.s.Store != nil {
		ctx := run.r.Context()
		if preciseReader, ok := run.s.Store.(store.GeneralVectorPreciseMemoryReader); ok {
			run.prioritySemanticFacts, run.prioritySemanticTrace = prepareTurnHydratePreciseMemoryVectorFacts(
				ctx,
				preciseReader,
				run.vectorRecall,
				run.historyScope,
				run.priorityPreciseUnits,
			)
			run.prioritySemanticTrace["candidate_snapshot"] = run.priorityPreciseCandidateTrace
			if status := strings.TrimSpace(extractionStringFromAny(run.prioritySemanticTrace["status"])); status == "ready" || status == "partial" {
				run.readsOK++
				run.sessionStateReads["precise_memory_vector_facts"] = true
			}
		}
		if _, ok := run.s.Store.(store.ActiveInteractionMemoryReader); ok {
			units, err := prepareTurnRecordPrefetchedRead(run.measurement, "db.ListActiveInteractionMemoryUnits", run.reads.interaction)
			if err == nil {
				run.activeInteractionUnits = units
				run.readsOK++
				run.sessionStateReads["active_interaction_projection"] = true
			} else if !errors.Is(err, store.ErrNotEnabled) && !errors.Is(err, store.ErrNotFound) {
				run.readErrs = append(run.readErrs, err)
			}
		}
		if holderID := strings.TrimSpace(extractionStringFromAny(run.perspectiveContext["current_pov_entity_id"])); holderID != "" {
			if _, ok := run.s.Store.(store.CharacterPerspectiveMemoryReader); ok {
				units, err := prepareTurnRecordPrefetchedRead(run.measurement, "db.ListCharacterPerspectiveMemoryUnits", run.reads.perspective)
				if err == nil {
					run.characterPerspectiveUnits = units
					run.readsOK++
					run.sessionStateReads["character_perspective"] = true
				} else if !errors.Is(err, store.ErrNotEnabled) && !errors.Is(err, store.ErrNotFound) {
					run.readErrs = append(run.readErrs, err)
				}
			}
		}
		rangeStore, hasRangeStore := run.s.Store.(store.PrepareTurnRangeStore)
		if hasRangeStore {
			fullSessionRangeRead = true
			run.materializationTrace["range_store_used"] = true
		}
		if fullSessionRangeRead {
			run.memories, run.memoryReadErr = prepareTurnRecordPrefetchedRead(run.measurement, "db.listPrepareTurnHistoryMemories", run.reads.memories)
		} else {
			run.memories, run.memoryReadErr = prepareTurnMeasureRead(run.measurement, "db.ListMemories", func() ([]store.Memory, error) { return run.s.Store.ListMemories(ctx, run.sid, 0, 0) })
		}
		if run.memoryReadErr == nil {
			run.readsOK++
		} else if !errors.Is(run.memoryReadErr, store.ErrNotEnabled) {
			run.readErrs = append(run.readErrs, run.memoryReadErr)
		}
		if fullSessionRangeRead {
			run.kgTriples, run.kgReadErr = prepareTurnRecordPrefetchedRead(run.measurement, "db.listPrepareTurnHistoryKGTriples", run.reads.kg)
		} else {
			run.kgTriples, run.kgReadErr = prepareTurnRecordPrefetchedRead(run.measurement, "db.ListKGTriples", run.reads.kg)
		}
		if run.kgReadErr == nil {
			run.readsOK++
		} else if !errors.Is(run.kgReadErr, store.ErrNotEnabled) {
			run.readErrs = append(run.readErrs, run.kgReadErr)
		}
		var evidenceReadErr error
		if fullSessionRangeRead {
			run.evidence, evidenceReadErr = prepareTurnMeasureRead(run.measurement, "db.listPrepareTurnHistoryEvidence", func() ([]store.DirectEvidence, error) {
				return listPrepareTurnHistoryEvidence(ctx, rangeStore, run.historyScope.Segments, run.vectorEvidenceIDs)
			})
		} else {
			run.evidence, evidenceReadErr = prepareTurnMeasureRead(run.measurement, "db.ListEvidence", func() ([]store.DirectEvidence, error) { return run.s.Store.ListEvidence(ctx, run.sid) })
		}
		if evidenceReadErr == nil {
			run.readsOK++
		} else if !errors.Is(evidenceReadErr, store.ErrNotEnabled) {
			run.readErrs = append(run.readErrs, evidenceReadErr)
		}
		if c, err := prepareTurnRecordPrefetchedRead(run.measurement, "db.listPrepareTurnHistoryChatLogs", run.reads.chatLogs); err == nil {
			run.chatLogs = c
			run.readsOK++
			run.sessionStateReads["chat_logs"] = true
		} else if !errors.Is(err, store.ErrNotEnabled) {
			run.readErrs = append(run.readErrs, err)
		}
		if rp, err := prepareTurnRecordPrefetchedRead(run.measurement, "db.GetResumePack", run.reads.resumePack); err == nil {
			run.resumePack = rp
			run.readsOK++
		} else if !errors.Is(err, store.ErrNotEnabled) && !errors.Is(err, store.ErrNotFound) {
			run.readErrs = append(run.readErrs, err)
		}
		if sl, err := prepareTurnRecordPrefetchedRead(run.measurement, "db.ListStorylines", run.reads.storylines); err == nil {
			run.storylines = sl
			run.readsOK++
			run.sessionStateReads["storylines"] = true
		} else if !errors.Is(err, store.ErrNotEnabled) {
			run.readErrs = append(run.readErrs, err)
		}
		if wr, err := prepareTurnRecordPrefetchedRead(run.measurement, "db.ListWorldRules", run.reads.worldRules); err == nil {
			run.worldRules = wr
			run.readsOK++
		} else if !errors.Is(err, store.ErrNotEnabled) {
			run.readErrs = append(run.readErrs, err)
		}
		run.charStates, run.characterStateReadErr = prepareTurnRecordPrefetchedRead(run.measurement, run.reads.characterStatesName, run.reads.characterStates)
		if run.characterStateReadErr == nil {
			run.readsOK++
			run.sessionStateReads["character_states"] = true
		} else if !errors.Is(run.characterStateReadErr, store.ErrNotEnabled) {
			run.readErrs = append(run.readErrs, run.characterStateReadErr)
		}
		if run.responseProjection != prepareTurnProductionProjectionV1 {
			if ce, err := prepareTurnRecordPrefetchedRead(run.measurement, "db.ListCharacterEvents", run.reads.characterEvents); err == nil {
				run.charEvents = ce
				run.sessionStateReads["character_events"] = true
			} else if !errors.Is(err, store.ErrNotEnabled) {
				run.readErrs = append(run.readErrs, err)
			}
		}
		if pt, err := prepareTurnRecordPrefetchedRead(run.measurement, "db.ListPendingThreads", run.reads.pendingThreads); err == nil {
			run.pendingThreads = pt
			run.readsOK++
			run.sessionStateReads["pending_threads"] = true
		} else {
			run.pendingThreadReadErr = err
			if !errors.Is(err, store.ErrNotEnabled) {
				run.readErrs = append(run.readErrs, err)
			}
		}
		var activeStateReadErr error
		if fullSessionRangeRead {
			run.activeStates, activeStateReadErr = prepareTurnRecordPrefetchedRead(run.measurement, "db.ListActiveStatesRange", run.reads.activeStates)
		} else {
			run.activeStates, activeStateReadErr = prepareTurnRecordPrefetchedRead(run.measurement, "db.ListActiveStates", run.reads.activeStates)
		}
		if activeStateReadErr == nil {
			run.readsOK++
			run.sessionStateReads["active_states"] = true
		} else if !errors.Is(activeStateReadErr, store.ErrNotEnabled) {
			run.readErrs = append(run.readErrs, activeStateReadErr)
		}
		if fullSessionRangeRead {
			run.canonicalLayers, run.canonicalStateReadErr = prepareTurnRecordPrefetchedRead(run.measurement, "db.ListCanonicalStateLayersRange", run.reads.canonicalLayers)
		} else {
			run.canonicalLayers, run.canonicalStateReadErr = prepareTurnRecordPrefetchedRead(run.measurement, "db.ListCanonicalStateLayers", run.reads.canonicalLayers)
		}
		if run.canonicalStateReadErr == nil {
			run.readsOK++
		} else if !errors.Is(run.canonicalStateReadErr, store.ErrNotEnabled) {
			run.readErrs = append(run.readErrs, run.canonicalStateReadErr)
		}
		if es, err := prepareTurnRecordPrefetchedRead(run.measurement, "db.ListEpisodeSummaries", run.reads.episodeSummaries); err == nil {
			run.episodeSums = es
			run.readsOK++
		} else if !errors.Is(err, store.ErrNotEnabled) {
			run.readErrs = append(run.readErrs, err)
		}
		if _, ok := run.s.Store.(store.PersonaCapsuleStore); ok {
			if entries, err := prepareTurnRecordPrefetchedRead(run.measurement, "db.ListAttachedPersonaMemoryEntries", run.reads.personaEntries); err == nil {
				for _, entry := range entries {
					if personaMemoryEntryIsCharacterPrivate(entry) {
						run.characterPrivateMemories = append(run.characterPrivateMemories, personaMemoryEntryAsCharacterPrivateMemory(entry, run.sid))
						continue
					}
					run.personaEntries = append(run.personaEntries, entry)
				}
				run.attachedCharacterPrivateMemoryCount = len(run.characterPrivateMemories)
				run.readsOK++
			} else if !errors.Is(err, store.ErrNotEnabled) {
				run.readErrs = append(run.readErrs, err)
			}
		}
		if entityStore, ok := run.s.Store.(store.ProtagonistEntityMemoryStore); ok {
			memoryFilter := store.ProtagonistEntityMemoryFilter{
				OwnerEntityRole:     "npc",
				OwnerVisibility:     "owner_private",
				SourceChatSessionID: run.sid,
			}
			if _, ownerOK := run.s.Store.(store.ProtagonistEntityMemoryOwnerIndexStore); ownerOK {
				owners, ownerErr := prepareTurnRecordPrefetchedRead(run.measurement, "db.ListProtagonistEntityMemoryOwners", run.reads.entityOwners)
				if ownerErr == nil {
					run.entityOwnerIndexCount = len(owners)
					ownerIdentityMemories := make([]store.ProtagonistEntityMemory, 0, len(owners))
					for _, owner := range owners {
						ownerIdentityMemories = append(ownerIdentityMemories, store.ProtagonistEntityMemory{
							OwnerEntityKey: owner.OwnerEntityKey, OwnerEntityName: owner.OwnerEntityName,
						})
					}
					ownerIdentityAliases := buildPrepareTurnEntityIdentityAliases(ctx, run.s.Store, run.sid, run.charStates, ownerIdentityMemories)
					recollectionContext := buildPrepareTurnRecollectionContext(run.rawUserInput, run.memories, run.activeStates, run.canonicalLayers, run.pendingThreads, run.chatLogs)
					ownerScopeQuery := prepareTurnEntityScopeQuery(
						run.rawUserInput,
						nonEmptyStrings(strings.Split(recollectionContext.currentEntities, "\n")),
						nonEmptyStrings([]string{
							recollectionContext.currentAssistantContext,
							recollectionContext.previousEventSummary,
							extractionStringFromAny(run.perspectiveContext["current_pov"]),
						}),
					)
					scopedOwners := prepareTurnDirectEntityMemoryOwnersWithAliases(ownerScopeQuery, owners, ownerIdentityAliases)
					run.entityOwnerScopeMatchCount = len(scopedOwners)
					for _, owner := range scopedOwners {
						if key := strings.TrimSpace(owner.OwnerEntityKey); key != "" {
							memoryFilter.OwnerEntityKeys = append(memoryFilter.OwnerEntityKeys, key)
						}
					}
					switch {
					case len(owners) == 0:
						run.entityMemoryReadPolicy = "owner_index_empty_all_rows_then_semantic_filter"
					case len(memoryFilter.OwnerEntityKeys) == 0:
						run.entityMemoryReadPolicy = "owner_index_no_current_owner_match_all_rows_then_semantic_filter"
					default:
						run.entityMemoryReadPolicy = "owner_index_exact_scope"
					}
				} else if !errors.Is(ownerErr, store.ErrNotEnabled) {
					run.readErrs = append(run.readErrs, ownerErr)
					run.entityMemoryReadPolicy = "owner_index_failed_all_rows_then_semantic_filter"
				} else {
					run.entityMemoryReadPolicy = "owner_index_unavailable_all_rows_then_semantic_filter"
				}
			} else {
				run.entityMemoryReadPolicy = "owner_index_unavailable_all_rows_then_semantic_filter"
			}
			memories, err := prepareTurnMeasureRead(run.measurement, "db.ListProtagonistEntityMemories", func() ([]store.ProtagonistEntityMemory, error) {
				return entityStore.ListProtagonistEntityMemories(ctx, memoryFilter)
			})
			if err == nil {
				run.characterPrivateMemories = append(run.characterPrivateMemories, memories...)
				run.entityMemoryReadCount = len(memories)
				if len(memories) > 0 {
					run.readsOK++
				}
			} else if !errors.Is(err, store.ErrNotEnabled) {
				run.readErrs = append(run.readErrs, err)
			}
		}
		if _, ok := run.s.Store.(store.StatusCurrentValueStore); ok {
			if values, err := prepareTurnRecordPrefetchedRead(run.measurement, "db.ListStatusCurrentValues.narrative", run.reads.narrativeValues); err == nil {
				run.narrativeCurrentValues = values
				run.readsOK++
			} else if !errors.Is(err, store.ErrNotEnabled) {
				run.readErrs = append(run.readErrs, err)
			}
			if values, err := prepareTurnRecordPrefetchedRead(run.measurement, "db.ListStatusCurrentValues.clock", run.reads.clockValues); err == nil {
				run.storyClockCurrentValues = values
				if len(values) > 0 {
					run.readsOK++
				}
			} else if !errors.Is(err, store.ErrNotEnabled) {
				run.readErrs = append(run.readErrs, err)
			}
		}
		if _, ok := run.s.Store.(store.ReversibleStatusTransitionStore); ok {
			if values, err := prepareTurnRecordPrefetchedRead(run.measurement, "db.ListReversibleStatusCurrentValues", run.reads.reversibleValues); err == nil {
				for _, value := range values {
					if value.StatusKey == bodyTrackingStatusKey {
						run.bodyTrackingCurrentValues = append(run.bodyTrackingCurrentValues, value)
					} else {
						run.reversibleCurrentValues = append(run.reversibleCurrentValues, value)
					}
				}
				if len(values) > 0 {
					run.readsOK++
				}
			} else if !errors.Is(err, store.ErrNotEnabled) {
				run.readErrs = append(run.readErrs, err)
			}
		}
	}
	// Everything these held is in the rows now; memory assembly still waits for
	// the recall lookup.
	run.reads = prepareTurnReads{recall: run.reads.recall}
	run.vectorRecall = prepareTurnVectorRecallResult{}
}

// keepHistory drops the rows that do not come before the current turn.
func (run *prepareTurnRun) keepHistory() {
	materializedBeforeCurrentTurnFence := len(run.memories) + len(run.kgTriples) + len(run.evidence) + len(run.chatLogs) + len(run.storylines) + len(run.worldRules) + len(run.charStates) + len(run.charEvents) + len(run.pendingThreads) + len(run.activeStates) + len(run.canonicalLayers) + len(run.episodeSums) + len(run.personaEntries) + len(run.characterPrivateMemories) + len(run.characterPerspectiveUnits) + len(run.activeInteractionUnits) + len(run.narrativeCurrentValues) + len(run.storyClockCurrentValues) + len(run.reversibleCurrentValues)
	run.memories = prepareTurnHistoryBeforeCurrent(run.memories, run.currentTurnFence, func(item store.Memory) int { return item.TurnIndex })
	run.evidence = prepareTurnHistoryBeforeCurrent(run.evidence, run.currentTurnFence, func(item store.DirectEvidence) int {
		return maxInt(item.SourceTurnStart, maxInt(item.SourceTurnEnd, item.TurnAnchor))
	})
	run.kgTriples = prepareTurnHistoryBeforeCurrent(run.kgTriples, run.currentTurnFence, func(item store.KGTriple) int { return item.SourceTurn })
	run.chatLogs = prepareTurnHistoryBeforeCurrent(run.chatLogs, run.currentTurnFence, func(item store.ChatLog) int { return item.TurnIndex })
	run.storylines = prepareTurnHistoryBeforeCurrent(run.storylines, run.currentTurnFence, func(item store.Storyline) int {
		return maxInt(item.FirstTurn, maxInt(item.LastTurn, item.LastEvidenceTurn))
	})
	run.worldRules = prepareTurnHistoryBeforeCurrent(run.worldRules, run.currentTurnFence, func(item store.WorldRule) int { return item.SourceTurn })
	run.charStates = prepareTurnHistoryBeforeCurrent(run.charStates, run.currentTurnFence, func(item store.CharacterState) int { return item.TurnIndex })
	run.charEvents = prepareTurnHistoryBeforeCurrent(run.charEvents, run.currentTurnFence, func(item store.CharacterEvent) int { return item.TurnIndex })
	run.pendingThreads = prepareTurnHistoryBeforeCurrent(run.pendingThreads, run.currentTurnFence, func(item store.PendingThread) int {
		return maxInt(item.SourceTurn, maxInt(item.CreatedTurn, item.ResolvedTurn))
	})
	run.activeStates = prepareTurnHistoryBeforeCurrent(run.activeStates, run.currentTurnFence, func(item store.ActiveState) int { return item.TurnIndex })
	run.canonicalLayers = prepareTurnHistoryBeforeCurrent(run.canonicalLayers, run.currentTurnFence, func(item store.CanonicalStateLayer) int {
		return maxInt(item.TurnIndex, item.SourceTurn)
	})
	run.episodeSums = prepareTurnHistoryBeforeCurrent(run.episodeSums, run.currentTurnFence, func(item store.EpisodeSummary) int { return item.ToTurn })
	attachedCharacterPrivateMemories := append([]store.ProtagonistEntityMemory(nil), run.characterPrivateMemories[:run.attachedCharacterPrivateMemoryCount]...)
	sessionCharacterPrivateMemories := prepareTurnHistoryBeforeCurrent(run.characterPrivateMemories[run.attachedCharacterPrivateMemoryCount:], run.currentTurnFence, func(item store.ProtagonistEntityMemory) int { return item.SourceTurn })
	run.characterPrivateMemories = append(attachedCharacterPrivateMemories, sessionCharacterPrivateMemories...)
	run.characterPerspectiveUnits = prepareTurnHistoryBeforeCurrent(run.characterPerspectiveUnits, run.currentTurnFence, func(item store.PreciseMemoryUnit) int { return item.SourceTurnEnd })
	run.activeInteractionUnits = prepareTurnHistoryBeforeCurrent(run.activeInteractionUnits, run.currentTurnFence, func(item store.PreciseMemoryUnit) int { return item.SourceTurnEnd })
	run.narrativeCurrentValues = prepareTurnHistoryBeforeCurrent(run.narrativeCurrentValues, run.currentTurnFence, func(item store.StatusCurrentValue) int { return item.SourceTurn })
	run.storyClockCurrentValues = prepareTurnHistoryBeforeCurrent(run.storyClockCurrentValues, run.currentTurnFence, func(item store.StatusCurrentValue) int { return item.SourceTurn })
	run.bodyTrackingCurrentValues = prepareTurnHistoryBeforeCurrent(run.bodyTrackingCurrentValues, run.currentTurnFence, store.StatusCurrentObservationTurn)
	run.reversibleCurrentValues = prepareTurnHistoryBeforeCurrent(run.reversibleCurrentValues, run.currentTurnFence, func(item store.StatusCurrentValue) int { return item.SourceTurn })
	materializedAfterCurrentTurnFence := len(run.memories) + len(run.kgTriples) + len(run.evidence) + len(run.chatLogs) + len(run.storylines) + len(run.worldRules) + len(run.charStates) + len(run.charEvents) + len(run.pendingThreads) + len(run.activeStates) + len(run.canonicalLayers) + len(run.episodeSums) + len(run.personaEntries) + len(run.characterPrivateMemories) + len(run.characterPerspectiveUnits) + len(run.activeInteractionUnits) + len(run.narrativeCurrentValues) + len(run.storyClockCurrentValues) + len(run.reversibleCurrentValues)
	run.materializationTrace["current_turn_fence_applied"] = run.currentTurnFence > 0
	run.materializationTrace["current_turn_fence_dropped_rows"] = materializedBeforeCurrentTurnFence - materializedAfterCurrentTurnFence
	var supersededOpenGoalTrace map[string]any
	run.storylines, run.pendingThreads, run.activeStates, run.canonicalLayers, supersededOpenGoalTrace = filterPrepareTurnSupersededOpenGoals(
		run.narrativeCurrentValues,
		run.storylines,
		run.pendingThreads,
		run.activeStates,
		run.canonicalLayers,
	)
	run.materializationTrace["superseded_open_goals"] = supersededOpenGoalTrace
	run.materializationTrace["memory_rows"] = len(run.memories)
	run.materializationTrace["kg_rows"] = len(run.kgTriples)
	run.materializationTrace["evidence_rows"] = len(run.evidence)
	run.materializationTrace["chat_log_rows"] = len(run.chatLogs)
	run.materializationTrace["character_state_rows"] = len(run.charStates)
	run.materializationTrace["active_state_rows"] = len(run.activeStates)
	run.materializationTrace["canonical_state_rows"] = len(run.canonicalLayers)
	run.materializationTrace["character_event_rows"] = len(run.charEvents)
	run.materializationTrace["active_interaction_rows"] = len(run.activeInteractionUnits)
	run.materializationTrace["total_history_rows"] = len(run.memories) + len(run.kgTriples) + len(run.evidence) + len(run.chatLogs)
	run.materializationTrace["total_materialized_rows"] = len(run.memories) + len(run.kgTriples) + len(run.evidence) + len(run.chatLogs) + len(run.charStates) + len(run.activeStates) + len(run.canonicalLayers) + len(run.charEvents)
	run.supportRecallLimit = len(run.memories) + len(run.kgTriples) + len(run.evidence) + len(run.chatLogs) + len(run.storylines) + len(run.worldRules) + len(run.charStates) + len(run.pendingThreads) + len(run.canonicalLayers) + len(run.episodeSums) + len(run.personaEntries) + len(run.characterPrivateMemories)
	run.timing.addElapsed("store_reads", run.storeReadsStartedAt)
}

// selectLorebook looks up the lorebook entries the scene calls for.
func (run *prepareTurnRun) selectLorebook() (answered bool) {
	run.previousCompletedContextLogs, run.previousCompletedContextSource = prepareTurnInputContextChatLogs(run.request, run.currentInputDecision, run.chatLogs)
	lorebookSelectionQuery := buildPrepareTurnLorebookSelectionQuery(run.rawUserInput, run.previousCompletedContextLogs, run.maxInputContextChars)
	lorebookReferenceStartedAt := time.Now()
	run.lorebookReference = run.s.prepareTurnLorebookReferenceSearch(
		run.r.Context(),
		run.sid,
		lorebookSelectionQuery,
		stringPtrValue(run.req.Settings.LorebookReferenceMode, prepareTurnLorebookModeReferenceAssist),
		run.request.LorebookReferenceScope,
	)
	run.timing.addElapsed("lorebook_reference", lorebookReferenceStartedAt)
	if run.s.prepareTurnClientGone(run.r, run.workflowRequestID, turnWorkflowStageRecall) {
		return true
	}
	if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
		hostTurn, hostTurnObserved := prepareTurnWorkflowHostOrdinal(run.request, run.currentInputDecision)
		run.s.TurnWorkflows.setHostTurn(run.workflowRequestID, hostTurn, hostTurnObserved)
		run.s.TurnWorkflows.setEstimatedLogicalTurn(run.workflowRequestID, resolvePrepareTurnWorkflowLogicalTurn(run.request, run.currentInputDecision, run.chatLogs))
		run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageRecall, "succeeded", "")
		run.s.TurnWorkflows.startStage(run.workflowRequestID, turnWorkflowStageContext)
	}
	run.multiConfig, run.multiConfigErr = run.s.loadMultiAgentSettings()
	preprocessingMode := "disabled"
	if run.multiConfigErr != nil {
		preprocessingMode = "unavailable"
	} else if run.multiConfig.Enabled {
		preprocessingMode = "enabled"
	}
	run.s.TurnWorkflows.setFact(run.workflowRequestID, turnWorkflowHUDFact{
		Key: "preprocessing_mode", Owner: "go", Scope: "current_request",
		Status: preprocessingMode, Severity: turnWorkflowHUDSeverityNormal,
	})
	return false
}

// filterRecollections unites the names of the same character and keeps the private
// memories that belong to the scene.
func (run *prepareTurnRun) filterRecollections() {
	recollectionStartedAt := time.Now()
	var personaRoleTrace map[string]any
	run.characterPrivateMemories, personaRoleTrace = excludeRisuPersonaFromStoredNPCMemories(run.characterPrivateMemories, run.req.ClientMeta)
	// These four read identities from the store one surface at a time. Each
	// reads only the values above and none uses another's result, so they
	// run concurrently and are assigned in the original order afterwards.
	var (
		canonicalCharacterMemories []store.ProtagonistEntityMemory
		canonicalKGTriples         []store.KGTriple
		characterProjection        characterReadProjection
		recollectionReads          sync.WaitGroup
	)
	recollectionReads.Add(4)
	go func() {
		defer recollectionReads.Done()
		run.entityIdentityAliases = buildPrepareTurnEntityIdentityAliases(run.r.Context(), run.s.Store, run.sid, run.charStates, run.characterPrivateMemories)
	}()
	go func() {
		defer recollectionReads.Done()
		canonicalCharacterMemories = run.s.canonicalizeSubjectiveEntityMemoriesForRead(run.r.Context(), run.sid, run.characterPrivateMemories)
	}()
	go func() {
		defer recollectionReads.Done()
		canonicalKGTriples = run.s.canonicalizeCharacterKGTriplesForRead(run.r.Context(), run.sid, run.kgTriples)
	}()
	go func() {
		defer recollectionReads.Done()
		characterProjection = run.s.canonicalCharacterReadProjection(run.r.Context(), run.sid, run.charStates, run.charEvents)
	}()
	recollectionReads.Wait()
	run.characterPrivateMemories = canonicalCharacterMemories
	run.kgTriples = canonicalKGTriples
	run.charStates = characterProjection.States
	run.charEvents = characterProjection.Events
	var personaRelevanceTrace map[string]any
	run.personaEntries, personaRelevanceTrace = filterPrepareTurnPersonaRecollections(run.rawUserInput, run.memories, run.activeStates, run.canonicalLayers, run.pendingThreads, run.personaEntries, run.chatLogs)
	run.recollectionRelevance = filterPrepareTurnEntityRecollectionsWithAliases(run.rawUserInput, run.memories, run.activeStates, run.canonicalLayers, run.pendingThreads, run.personaEntries, &run.characterPrivateMemories, run.entityIdentityAliases, run.chatLogs)
	run.recollectionRelevance["risu_persona_role_resolution"] = personaRoleTrace
	run.recollectionRelevance["persona_recollection_relevance"] = personaRelevanceTrace
	run.recollectionRelevance["candidate_read_policy"] = run.entityMemoryReadPolicy
	run.recollectionRelevance["candidate_count_limit"] = nil
	run.recollectionRelevance["relevance_before_delivery_cap"] = true
	run.recollectionRelevance["owner_index_count"] = run.entityOwnerIndexCount
	run.recollectionRelevance["relevant_owner_scope_match_count"] = run.entityOwnerScopeMatchCount
	run.recollectionRelevance["scoped_owner_memory_read_count"] = run.entityMemoryReadCount
	run.recollectionRelevance["scoped_owner_batch_query"] = run.entityOwnerScopeMatchCount > 0
	run.timing.addElapsed("recollection_filter", recollectionStartedAt)
}

// selectState chooses storylines, interactions, perspective and changing states.
func (run *prepareTurnRun) selectState() {
	run.degraded = run.readsOK == 0
	run.referenceOperationalEnabled = run.referenceInjectionSettingEnabled && !run.degraded
	if run.degraded {
		run.fallbackReason = "store_unavailable"
	} else if len(run.readErrs) > 0 {
		run.fallbackReason = "partial_reads"
	}

	var storylineReferenceTurn *int
	if run.turnIndex > 0 {
		value := run.turnIndex
		storylineReferenceTurn = &value
	}
	run.storylineSelection = selectStorylinesForSupervisor(run.storylines, storylineReferenceTurn, run.supportRecallLimit)
	run.selectedStorylines = selectedStorylineItems(run.storylineSelection)

	run.profile = strings.TrimSpace(clientMetaString(run.req.ClientMeta, "context_window_profile"))
	if run.profile == "" {
		run.profile = "default"
	}
	run.guideStrength = normalizeNarrativeGuideStrength(stringPtrValue(run.req.Settings.GuideStrength, "weak"))
	run.guideMode = resolveNarrativeGuideMode(stringPtrValue(run.req.Settings.GuideMode, "off"), nil, "", run.rawUserInput)
	run.guideDisabled = run.guideStrength == "none"
	if run.guideDisabled {
		run.guideMode = "off"
	}
	run.currentStoryClock19 = resolveCurrentStoryClock(run.activeStates, run.chatLogs, run.canonicalLayers, run.storyClockCurrentValues)
	reversibleKnownNames := make([]string, 0, len(run.reversibleCurrentValues))
	for _, current := range run.reversibleCurrentValues {
		if label := strings.TrimSpace(current.OwnerLabel); label != "" &&
			!prepareTurnRelationshipNameInList(label, reversibleKnownNames) {
			reversibleKnownNames = append(reversibleKnownNames, label)
		}
	}
	reversibleRecollectionContext := buildPrepareTurnRecollectionContext(
		run.rawUserInput, run.memories, run.activeStates, run.canonicalLayers, run.pendingThreads, run.chatLogs,
	)
	run.activeInteractionPacket, run.activeInteractionPublicCandidateText, run.activeInteractionGuardedCandidateText = buildPrepareTurnActiveInteractionProjection(
		run.activeInteractionUnits,
		run.perspectiveContext,
		run.rawUserInput,
		nonEmptyStrings(strings.Split(reversibleRecollectionContext.currentEntities, "\n")),
		run.turnIndex,
		run.injectionEnabled,
	)
	reversibleScope := buildPrepareTurnRequestEntityScopeWithAliases(
		run.rawUserInput,
		reversibleRecollectionContext.currentEntities,
		reversibleKnownNames,
		run.entityIdentityAliases,
		reversibleRecollectionContext.currentAssistantContext,
		extractionStringFromAny(run.perspectiveContext["current_pov"]),
	)
	characterPerspectiveBudget := run.maxInjectionChars
	if !run.injectionEnabled {
		characterPerspectiveBudget = 0
	}
	run.characterPerspectivePacket, run.characterPerspectiveCandidateText = buildCharacterPerspectivePacket(
		run.characterPerspectiveUnits, run.perspectiveContext, characterPerspectiveBudget,
	)
	reversibleStateBudget := run.maxInjectionChars
	run.reversibleStatePacket, run.reversibleStateText = buildReversibleStatePacket(
		run.reversibleCurrentValues, run.currentStoryClock19, reversibleStateBudget, reversibleScope,
	)
	reversibleStateUsedChars := intFromAny(run.reversibleStatePacket["used_chars"], 0)
	run.memoryInjectionBudget = reversibleStateBudget - reversibleStateUsedChars
	if run.reversibleStateText != "" && run.memoryInjectionBudget > 0 {
		run.memoryInjectionBudget -= 2
	}
	if run.memoryInjectionBudget < 0 {
		run.memoryInjectionBudget = 0
	}
}

// assembleMemory writes the memory text within its budget.
func (run *prepareTurnRun) assembleMemory() {
	run.injectionAssembly = prepareTurnInjectionAssembly{}
	run.retrievalDocuments = func() []map[string]any { return []map[string]any{} }
	injectionStartedAt := time.Now()
	assemblyTiming := newBackendTimingTrace("prepare_turn.memory_assembly_timing.v1")
	assemblyStageStarted := time.Now()
	if !run.degraded {
		run.retrievalDocuments = startPrepareTurnRetrievalDocuments(run.sid, run.memories, run.evidence, run.kgTriples, run.episodeSums, run.resumePack)
		if run.injectionEnabled && run.memoryInjectionBudget > 0 {
			priorityMemoryMaxItems := 5
			if run.req.Settings.CoreObjectiveMemoryMaxItems != nil {
				priorityMemoryMaxItems = *run.req.Settings.CoreObjectiveMemoryMaxItems
			}
			characterSeeds, _ := run.characterPerspectivePacket["_character_perspective_fact_seeds"].([]prepareTurnPriorityFactSeed)
			characterProtectedUnits, _ := run.characterPerspectivePacket["_character_perspective_protected_units"].(map[string]store.PreciseMemoryUnit)
			assemblyPerspectiveContext := &prepareTurnAssemblyPerspective{
				Public: run.perspectiveContext, NarrativeValues: run.narrativeCurrentValues, ActiveStates: run.activeStates,
				ReversibleValues: run.reversibleCurrentValues, StoryClock: run.currentStoryClock19,
				BodyTracking:  &prepareTurnBodyTrackingContext{SessionID: run.sid, Config: run.bodyConfig, Values: run.bodyTrackingCurrentValues},
				CharacterText: run.characterPerspectiveCandidateText, CharacterSeeds: characterSeeds,
				CharacterProtectedUnits: characterProtectedUnits,
				CharacterCount:          intFromAny(run.characterPerspectivePacket["candidate_count"], 0),
				InteractionPublicText:   run.activeInteractionPublicCandidateText, InteractionGuardedText: run.activeInteractionGuardedCandidateText,
				InteractionCount: intFromAny(run.activeInteractionPacket["candidate_count"], 0),
				InteractionItems: outputFidelityLineageSlice(run.activeInteractionPacket["items"]),
				CharacterMemory:  run.characterMemoryReadContext, EntityAliases: run.entityIdentityAliases,
				Selection: prepareTurnMemorySelectionContext{
					PriorityEnabled: true, MaxItems: priorityMemoryMaxItems, CoreObjectiveLimit: run.req.Settings.CoreObjectiveMemoryMaxItems,
					Query: run.priorityMemoryQuery, QuerySource: run.priorityMemoryQuerySource, QuerySet: run.priorityMemoryQuerySet,
					CurrentTurn: maxInt(run.turnIndex, run.currentTurnFence), SemanticFacts: run.prioritySemanticFacts, PreciseVectorTrace: run.prioritySemanticTrace,
				},
			}
			assemblyInput := prepareTurnAssemblyInput{
				Memories:                   run.memories,
				Triples:                    run.kgTriples,
				Evidence:                   run.evidence,
				ChatLogs:                   run.chatLogs,
				Storylines:                 run.selectedStorylines,
				WorldRules:                 run.worldRules,
				CharacterStates:            run.charStates,
				PendingThreads:             run.pendingThreads,
				CanonicalLayers:            run.canonicalLayers,
				EpisodeSummaries:           run.episodeSums,
				ResumePack:                 run.resumePack,
				PersonaEntries:             run.personaEntries,
				CharacterPrivateMemories:   run.characterPrivateMemories,
				TopK:                       run.memoryTopK,
				MaxChars:                   run.memoryInjectionBudget,
				UserInput:                  run.rawUserInput,
				Profile:                    run.profile,
				Documents:                  run.retrievalDocuments,
				VectorTrace:                run.vectorShadow,
				LanguageContext:            run.languageContext,
				BudgetMode:                 stringPtrValue(run.req.Settings.MemoryDeliveryBudgetMode, "auto"),
				Budgets:                    run.req.Settings.MemoryDeliveryBudgets,
				ProtectedSecretBudgetChars: intPtrValue(run.req.Settings.ProtectedSecretBudgetChars, 0),
				Perspective:                assemblyPerspectiveContext,
				RawTurnsInRequestFrom:      prepareTurnRawTurnsInRequestFrom(run.chatLogs, run.req.Messages),
				ResolvedThreads:            run.s.prepareTurnResolvedThreads(run.r.Context(), run.sid, run.currentTurnFence),
				OverflowMinRelevance:       run.s.runtimeConfigSnapshot().MemoryOverflowMinRelevance,
			}
			assemblyInput.Measurement = run.measurement
			assemblyInput.LeanItems = queryEmbeddingCacheAllowed(run.r.Context())
			assemblyInput.SingleSelection = run.multiConfigErr != nil || !run.multiConfig.Enabled && !run.multiConfig.Jev.Enabled
			if run.reads.recall != nil {
				assemblyInput.RecallMemories, _, _ = run.reads.recall.wait()
			}
			assemblyInput.Common = prepareTurnCommonAssemblySources(assemblyInput)
			assemblyTiming.addElapsed("source_preparation", assemblyStageStarted)
			assemblyStageStarted = time.Now()
			run.injectionAssembly = buildPrepareTurnInjectionAssemblyWithBudget(assemblyInput)
			assemblyTiming.addElapsed("initial_candidates", assemblyStageStarted)
			// The detailed collector covers initial candidates only. Subsequent
			// preprocessing/final delivery retain their separate existing clocks.
			if run.injectionAssembly.preparation != nil {
				run.injectionAssembly.preparation.metrics = nil
			}
			assemblyStageStarted = time.Now()
			if run.multiConfigErr != nil {
				run.injectionAssembly.MemoryDeliveryPlan["preprocessing_config_error"] = run.multiConfigErr.Error()
			} else if run.multiConfig.Enabled || run.multiConfig.Jev.Enabled {
				facts, summaries := multiAgentCandidatePool(&run.injectionAssembly)
				laneCaps, _ := prepareTurnPriorityDeliveryCaps(run.memoryInjectionBudget, stringPtrValue(run.req.Settings.MemoryDeliveryBudgetMode, "auto"), run.req.Settings.MemoryDeliveryBudgets)
				// Retrieval overlaps; candidate assembly retains its existing shared-input
				// ownership inside this request, without a service-wide lock.
				var searchAssemblyMu sync.Mutex
				assemblyTiming.addElapsed("preprocessing_setup", assemblyStageStarted)
				preprocessingStarted := time.Now()
				selection := run.s.runMultiAgent(context.WithValue(run.r.Context(), multiAgentHUDRequestKey{}, run.workflowRequestID), run.multiConfig, run.priorityMemoryRequest, facts, summaries, run.memoryInjectionBudget, priorityMemoryMaxItems, laneCaps, func(question string) ([]prepareTurnPriorityMemoryCandidate, []prepareTurnPriorityTurnSummaryCandidate, map[string]any) {
					searchReq := run.req
					searchReq.RawUserInput, searchReq.ContinuityQuery, searchReq.Messages = &question, &question, nil
					searchReq.ClientMeta = map[string]any{}
					for key, value := range run.req.ClientMeta {
						if key != "chroma_query_vector" {
							searchReq.ClientMeta[key] = value
						}
					}
					searchRecall := run.s.prepareTurnVectorShadowWithPreciseCandidateLimits(run.r.Context(), searchReq, run.memoryTopK, run.priorityPreciseCandidateLimits, run.historyScope)
					shadow := searchRecall.Trace
					shadow["candidate_policy"] = "memory_budget_comparison_windows.v1"
					shadow["candidate_budget_chars"] = run.maxInjectionChars
					// Hydration reads only this search's hits and the request's
					// preloaded units, so it runs before waiting for the assembly.
					hydrationStarted := time.Now()
					reader, hydrate := run.s.Store.(store.GeneralVectorPreciseMemoryReader)
					var additional []prepareTurnPrioritySemanticFact
					var hydration map[string]any
					if hydrate {
						additional, hydration = prepareTurnHydratePreciseMemoryVectorFacts(run.r.Context(), reader, searchRecall, run.historyScope, run.priorityPreciseUnits)
						for i := range additional {
							additional[i].SupplementalQueryMatched = true
						}
					}
					hydrationMS := durationMilliseconds(time.Since(hydrationStarted))
					assemblyWaitStarted := time.Now()
					searchAssemblyMu.Lock()
					defer searchAssemblyMu.Unlock()
					assemblyWaitMS := durationMilliseconds(time.Since(assemblyWaitStarted))
					searchPerspective := *assemblyPerspectiveContext
					searchPerspective.Selection.QuerySet = append(append([]string{}, run.priorityMemoryQuerySet...), question)
					trace := prepareTurnPreprocessingSearchTrace(shadow)
					breakdown := trace["breakdown_ms"].(map[string]float64)
					breakdown["assembly_wait"] = assemblyWaitMS
					if hydrate {
						searchPerspective.Selection.SemanticFacts = append(append([]prepareTurnPrioritySemanticFact{}, run.prioritySemanticFacts...), additional...)
						trace["precise_hydration"] = hydration["status"]
					}
					breakdown["hydration"] = hydrationMS
					assemblyStarted := time.Now()
					projected := run.injectionAssembly.supplementProjection(shadow, searchPerspective.Selection)
					// The projection is this search's own copy and is dropped here,
					// so its pool is handed on without copying it again.
					found, sums := projected.priorityCandidates, projected.priorityTurnSummaries
					breakdown["assembly"] = durationMilliseconds(time.Since(assemblyStarted))
					trace["candidate_count"] = len(found)
					return found, sums, trace
				}, map[string]any{
					"perspective": run.injectionAssembly.PerspectiveContext, "protected_memory_guidance": run.injectionAssembly.ProtectedMemoryText,
					"lorebook_candidates": prepareTurnLorebookPreprocessingCandidates(run.lorebookReference), "lorebook_budget_chars": run.lorebookReferenceMaxChars,
					"recent_conversation_reading": multiAgentRecentReading(run.priorityMemoryRequest, run.chatLogs, assemblyInput.Common.GeneralMemories),
					"story_time_note":             storyTimePromptNote(assemblyInput.Perspective.StoryClock),
					"go_baseline_plan":            run.injectionAssembly.MemoryDeliveryPlan,
					"lexical_text":                prepareTurnPreparationLexicalText(run.injectionAssembly.preparation),
				})
				if len(selection.Searches) > 0 {
					run.timing.addMilliseconds("preprocessing_search", selection.SearchDurationMS)
				}
				assemblyTiming.addElapsed("preprocessing_wall", preprocessingStarted)
				assemblyStageStarted = time.Now()
				run.lorebookReference.preprocessingRefs = selection.LorebookRefs
				run.lorebookReference.preprocessingRanked = selection.usesJev("world_state")
				selection.CandidateSources = map[string]any{
					"pending_threads_materialized": len(run.pendingThreads), "pending_threads_read_failed": run.pendingThreadReadErr != nil,
					"storylines_materialized": len(run.storylines), "storylines_selected_for_assembly": len(run.selectedStorylines),
					"pending_thread_irrelevant_dropped": run.injectionAssembly.Counts["pending_thread_irrelevant_dropped"],
					"pending_thread_suppressed_dropped": run.injectionAssembly.Counts["pending_thread_suppressed_dropped"],
					"storyline_irrelevant_dropped":      run.injectionAssembly.Counts["storyline_irrelevant_dropped"],
				}
				selection.captureBaseline(run.injectionAssembly.MemoryDeliveryPlan)
				run.injectionAssembly.Preprocessing = selection
				run.injectionAssembly.MemoryDeliveryPlan = finalizePrepareTurnPriorityMemoryDeliveryPlan(&run.injectionAssembly, run.memoryInjectionBudget, priorityMemoryMaxItems, stringPtrValue(run.req.Settings.MemoryDeliveryBudgetMode, "auto"), run.req.Settings.MemoryDeliveryBudgets, assemblyPerspectiveContext.Selection)
				run.injectionAssembly.MemoryDeliveryLineage = finalizePrepareTurnMemoryDeliveryLineage(run.injectionAssembly.MemoryDeliveryLineage, run.injectionAssembly.MemoryDeliveryPlan)
				run.injectionAssembly.CharacterMemorySupport = finalizePrepareTurnCharacterMemorySupport(run.injectionAssembly.CharacterMemorySupport, run.injectionAssembly.MemoryDeliveryPlan)
				assemblyTiming.addElapsed("final_memory_delivery", assemblyStageStarted)
			}
		}
	}
	methods := mapFromAny(run.injectionAssembly.Counts["retrieval_methods"])
	if len(methods) == 0 {
		inactiveStatus := "skipped"
		inactiveReason := "assembly_not_run"
		switch {
		case run.degraded:
			inactiveStatus = "unavailable"
			inactiveReason = "store_unavailable"
		case !run.injectionEnabled:
			inactiveReason = "injection_disabled"
		case run.memoryInjectionBudget <= 0:
			inactiveReason = "injection_budget_empty"
		}
		methods = map[string]any{
			"exact_phrase": map[string]any{"status": inactiveStatus, "reason_code": inactiveReason, "candidate_count": 0, "selected_count": 0},
			"lexical":      map[string]any{"status": inactiveStatus, "reason_code": inactiveReason, "candidate_count": 0, "selected_count": 0},
			"vector":       prepareTurnVectorRetrievalMethodStatus(run.vectorShadow, 0),
			"relationship": map[string]any{
				"status": inactiveStatus, "reason_code": inactiveReason,
				"source_row_count": len(run.kgTriples) + len(run.charStates) + len(run.canonicalLayers), "selected_count": 0,
			},
			"unresolved_thread": map[string]any{
				"status": inactiveStatus, "reason_code": inactiveReason,
				"candidate_count": len(run.pendingThreads), "selected_count": 0,
			},
		}
		if run.injectionAssembly.Counts == nil {
			run.injectionAssembly.Counts = map[string]any{}
		}
		run.injectionAssembly.Counts["retrieval_methods"] = methods
	}
	if len(methods) > 0 {
		for _, methodName := range []string{"exact_phrase", "lexical"} {
			methodStatus := mapFromAny(methods[methodName])
			if run.memoryReadErr != nil {
				if errors.Is(run.memoryReadErr, store.ErrNotEnabled) {
					methodStatus["status"] = "unavailable"
					methodStatus["reason_code"] = "not_enabled"
				} else {
					methodStatus["status"] = "failed"
					methodStatus["reason_code"] = "source_read_failed"
				}
			}
			methods[methodName] = methodStatus
		}

		relationshipStatus := mapFromAny(methods["relationship"])
		failedSources := []string{}
		unavailableSources := []string{}
		for _, source := range []struct {
			name string
			err  error
		}{
			{name: "kg", err: run.kgReadErr},
			{name: "character_state", err: run.characterStateReadErr},
			{name: "canonical_state", err: run.canonicalStateReadErr},
		} {
			if source.err == nil {
				continue
			}
			if errors.Is(source.err, store.ErrNotEnabled) {
				unavailableSources = append(unavailableSources, source.name)
				continue
			}
			failedSources = append(failedSources, source.name)
		}
		if len(failedSources) > 0 || len(unavailableSources) > 0 {
			if intFromAny(relationshipStatus["selected_count"], 0) > 0 || intFromAny(relationshipStatus["source_row_count"], 0) > 0 {
				relationshipStatus["status"] = "partial"
			} else if len(failedSources) > 0 {
				relationshipStatus["status"] = "failed"
			} else {
				relationshipStatus["status"] = "unavailable"
			}
			if len(failedSources) > 0 {
				relationshipStatus["reason_code"] = "source_read_failed"
				relationshipStatus["failed_sources"] = failedSources
			}
			if len(unavailableSources) > 0 {
				relationshipStatus["unavailable_sources"] = unavailableSources
			}
		}
		methods["relationship"] = relationshipStatus

		unresolvedThreadStatus := mapFromAny(methods["unresolved_thread"])
		if run.pendingThreadReadErr != nil {
			if errors.Is(run.pendingThreadReadErr, store.ErrNotEnabled) {
				unresolvedThreadStatus["status"] = "unavailable"
				unresolvedThreadStatus["reason_code"] = "not_enabled"
			} else {
				unresolvedThreadStatus["status"] = "failed"
				unresolvedThreadStatus["reason_code"] = "source_read_failed"
			}
		}
		methods["unresolved_thread"] = unresolvedThreadStatus
		run.injectionAssembly.Counts["retrieval_methods"] = methods
	}
	run.memoryDeliveryText = extractionStringFromAny(run.injectionAssembly.MemoryDeliveryPlan["final_text"])
	run.activeInteractionPacket, run.activeInteractionPublicText, run.activeInteractionGuardedText = finalizePrepareTurnActiveInteractionProjection(
		run.activeInteractionPacket,
		run.activeInteractionPublicCandidateText,
		run.activeInteractionGuardedCandidateText,
		run.memoryDeliveryText,
	)
	run.characterPerspectivePacket, run.characterPerspectiveText = finalizeCharacterPerspectivePacket(
		run.characterPerspectivePacket, run.characterPerspectiveCandidateText, run.memoryDeliveryText,
		run.injectionAssembly.protectedKnownDuplicates,
	)
	run.timing.addElapsed("injection_assembly", injectionStartedAt)
	run.memoryAssemblyTiming = assemblyTiming.snapshot()
	measuredAssemblyMS := 0.0
	for _, elapsed := range assemblyTiming.stagesMS {
		measuredAssemblyMS += elapsed
	}
	// Residual wall time includes final support projections and disabled/degraded paths.
	assemblyTiming.addMilliseconds("other_assembly", max(0, floatFromAny(run.memoryAssemblyTiming["total_ms"])-measuredAssemblyMS))
	run.memoryAssemblyTiming = assemblyTiming.snapshot()
	if run.injectionAssembly.Preprocessing != nil {
		run.memoryAssemblyTiming["preprocessing_stages_ms"] = run.injectionAssembly.Preprocessing.TimingMS
		run.memoryAssemblyTiming["jev"] = jevTimingView(run.injectionAssembly.Preprocessing)
		run.injectionAssembly.Preprocessing.AssemblyTiming = run.memoryAssemblyTiming
	}
	run.reads.recall, run.priorityPreciseUnits, run.prioritySemanticFacts = nil, nil, nil
	run.injectionAssembly.releaseSources()
}

// recallReferences adds what the original work says about the scene.
func (run *prepareTurnRun) recallReferences() {
	referenceRecallStartedAt := time.Now()
	referenceSceneContext := buildReferenceCoverageSceneContext(run.chatLogs, run.activeStates, run.canonicalLayers, run.worldRules, run.supportRecallLimit)
	referenceSceneContext.ActiveRules = referenceCoverageRenderedActiveRules(run.injectionAssembly.WorldRulesText)
	run.referenceRecall = run.s.buildSessionReferenceRecallWithSceneContext(run.r.Context(), run.sid, run.rawUserInput, run.referenceRecallLimit, run.req.ClientMeta, run.req.Messages, referenceSceneContext)
	run.referenceBudgetPolicy = resolveReferenceInjectionBudget(run.maxInjectionChars, run.referenceBudgetBasisChars, run.referenceOperationalEnabled, run.referenceRecall.BindingCount, run.referenceRecall.ReferenceModes, run.req.Settings.PrimaryCanonBaseMaxChars)
	run.primaryCanonBase = newPrimaryCanonBaseResult("not_applicable")
	switch {
	case run.referenceRecall.ReferenceModes[referenceModePrimary] > 0:
		run.primaryCanonBase = run.s.buildPrimaryCanonBase(run.r.Context(), run.sid, run.rawUserInput, run.req.Settings.PrimaryCanonBaseMaxChars, run.referenceBudgetPolicy.TotalCapChars, run.referenceOperationalEnabled, run.req.ClientMeta)
	case run.referenceRecall.Status == "failed":
		run.primaryCanonBase.Status = "failed"
		run.primaryCanonBase.MissingFields = append(run.primaryCanonBase.MissingFields, "reference_recall")
	case run.referenceRecall.BindingCount == 0:
		run.primaryCanonBase.Status = "empty"
	}
	run.referenceCandidateRecall = run.referenceRecall
	run.referenceCandidateRecall.InjectionItems = append([]referenceInjectionItem(nil), run.referenceRecall.InjectionItems...)
	run.referenceRecall.InjectionItems = removePrimaryCanonBaseDuplicates(run.referenceRecall.InjectionItems, run.primaryCanonBase.selectedSourceKeys)
	run.referenceBudgetPolicy.PrimaryCanonBase.UsedChars = run.primaryCanonBase.UsedChars
	run.referenceInjectionEnabled = run.referenceBudgetPolicy.Status == "resolved" && run.referenceBudgetPolicy.TotalCapChars > 0 && run.referenceRecall.LiveBindingCount > 0
	if run.referenceInjectionEnabled {
		remaining := run.referenceBudgetPolicy.TotalCapChars - run.primaryCanonBase.UsedChars
		if run.primaryCanonBase.Text != "" && remaining > 0 {
			remaining -= 2
		}
		if remaining > 0 {
			formatted := formatReferenceRecallInjection(run.referenceRecall, remaining)
			run.referenceInjectionText = formatted.Text
			run.referenceInjectedCount = formatted.IncludedCount
		}
	}
	run.timing.addElapsed("reference_recall", referenceRecallStartedAt)
	run.referenceSceneUsedChars = utf8.RuneCountInString(run.referenceInjectionText)
	referenceSeparatorChars := 0
	if run.primaryCanonBase.Text != "" && run.referenceInjectionText != "" {
		referenceSeparatorChars = 2
	}
	run.referenceBudgetPolicy.UsedChars = run.primaryCanonBase.UsedChars + referenceSeparatorChars + run.referenceSceneUsedChars
	run.referenceBudgetPolicy.RemainingChars = run.referenceBudgetPolicy.TotalCapChars - run.referenceBudgetPolicy.UsedChars
	run.referenceBudgetPolicy.Truncated = run.primaryCanonBase.Truncated || (run.referenceInjectionEnabled && run.referenceInjectedCount < len(run.referenceRecall.InjectionItems))
	run.referenceText = strings.Join(nonEmptyStrings([]string{run.primaryCanonBase.Text, run.referenceInjectionText}), "\n\n")
	run.memoryAndStateText = strings.Join(nonEmptyStrings([]string{run.memoryDeliveryText, run.reversibleStateText}), "\n\n")
	run.bodyMemoryBudget = mapFromAny(run.injectionAssembly.MemoryDeliveryPlan["body_tracking_budget"])
	run.bodyMemoryText = stringFromMap(run.bodyMemoryBudget, "final_text")
	run.secretMemoryBudget = mapFromAny(run.injectionAssembly.MemoryDeliveryPlan["protected_secret_budget"])
	run.secretMemoryText = stringFromMap(run.secretMemoryBudget, "final_text")
	mainMemoryText := strings.TrimSpace(strings.TrimSuffix(run.memoryDeliveryText, run.bodyMemoryText))
	if _, present := run.injectionAssembly.MemoryDeliveryPlan["main_memory_text"]; present {
		mainMemoryText = stringFromMap(run.injectionAssembly.MemoryDeliveryPlan, "main_memory_text")
	}
	run.mainMemoryAndStateText = strings.Join(nonEmptyStrings([]string{mainMemoryText, run.reversibleStateText}), "\n\n")
	run.injectionTruncated = run.injectionAssembly.Truncated
}

// selectInputContext adds the previous turn and joins the injected text.
func (run *prepareTurnRun) selectInputContext() {
	run.inputContextSource = "disabled"
	if run.inputContextEnabled && !run.degraded {
		run.inputContextSource = run.previousCompletedContextSource
		run.inputContextText, run.inputContextTruncated = buildInputContextText(run.previousCompletedContextLogs, run.maxInputContextChars)
	}
	finalizePrepareTurnLorebookReference(
		&run.lorebookReference,
		run.rawUserInput,
		run.req.Messages,
		[]string{
			run.memoryDeliveryText,
			run.reversibleStateText,
			run.inputContextText,
			run.referenceText,
		},
		run.injectionEnabled,
		run.lorebookReferenceMaxChars,
	)
	run.injectionText = strings.Join(nonEmptyStrings([]string{run.referenceText, run.memoryAndStateText, run.lorebookReference.deliveryText}), "\n\n")
	if run.injectionAssembly.Counts == nil {
		run.injectionAssembly.Counts = map[string]any{}
	}
	run.injectionAssembly.Counts["input_context_source"] = run.inputContextSource
	run.injectionAssembly.Counts["input_context_previous_completed_turn_only"] = true
	run.injectionAssembly.Counts["input_context_active_state_delivery"] = "excluded_use_dedicated_delivery_classes"
}

// buildInputPacks describes the inputs of the Publisher and the Critic.
func (run *prepareTurnRun) buildInputPacks() {
	run.responseAssemblyStartedAt = time.Now()
	run.temporalRelationLedger19 = buildTemporalRelationLedger(run.activeStates)
	run.temporalSupportPacket = buildTemporalSupportPacket(run.currentStoryClock19, run.temporalRelationLedger19)
	run.requestType = stringPtrValue(run.req.RequestType, "model")
	run.applyMode = stringPtrValue(run.req.Settings.ApplyMode, "shadow")
	run.promptAssembly = buildPromptAssemblyTrace(run.s.Cfg.PromptDir)
	run.evidenceCounts = prepareTurnEvidenceCounts(run.memories, run.kgTriples, run.evidence, run.chatLogs, run.resumePack, run.storylines, run.worldRules, run.charStates, run.pendingThreads, run.activeStates, run.canonicalLayers, run.episodeSums)
	run.evidenceCounts["storyline_selected_count"] = len(run.storylineSelection.Selected)
	run.evidenceCounts["storyline_dropped_count"] = len(run.storylineSelection.Dropped)
	run.evidenceCounts["storyline_stale_dropped_count"] = storylineSelectionSummary(run.storylineSelection)["stale_dropped_count"]
	run.sectionSummary = prepareTurnSectionSummary(run.memoryDeliveryText, run.inputContextText, run.injectionTruncated, run.inputContextTruncated)
	run.supervisorInputPack = buildSupervisorInputPack(
		run.sid,
		run.turnIndex,
		run.rawUserInput,
		run.guideMode,
		run.guideStrength,
		"",
		"",
		"",
		run.promptAssembly,
		run.evidenceCounts,
		run.sectionSummary,
		run.storylineSelection,
		run.degraded,
		run.fallbackReason,
		run.languageContext,
	)
	run.criticInputPack = buildCriticInputPack(run.sid, run.turnIndex, run.rawUserInput, run.promptAssembly, run.evidenceCounts, run.sectionSummary, run.degraded)
	run.injectionPack = buildInjectionPack(run.rawUserInput, run.inputContextText, run.injectionEnabled, run.inputContextEnabled, run.inputContextTruncated, run.injectionAssembly, run.temporalSupportPacket)
	run.injectionPack["lorebook_reference_recall"] = run.lorebookReference
	run.injectionPack["character_perspective_packet"] = run.characterPerspectivePacket
	run.injectionPack["character_perspective_text"] = nilIfEmpty(run.characterPerspectiveText)
	run.injectionPack["active_interaction_packet"] = run.activeInteractionPacket
	run.injectionPack["active_interaction_public_text"] = nilIfEmpty(run.activeInteractionPublicText)
	run.injectionPack["active_interaction_guarded_text"] = nilIfEmpty(run.activeInteractionGuardedText)
	run.injectionPack["reversible_state_packet"] = run.reversibleStatePacket
	run.injectionPack["reversible_state_text"] = nilIfEmpty(run.reversibleStateText)
	run.injectionPack["reference_text"] = nilIfEmpty(run.referenceInjectionText)
	run.injectionPack["reference_applied"] = run.referenceInjectionText != ""
	run.injectionPack["reference_selected_count"] = run.referenceInjectedCount
	run.injectionPack["primary_canon_base_text"] = nilIfEmpty(run.primaryCanonBase.Text)
	run.injectionPack["primary_canon_base_status"] = run.primaryCanonBase.Status
	run.injectionPack["injection_text"] = nilIfEmpty(run.injectionText)

	queryPreview := run.rawUserInput

	run.recallResult = map[string]any{}
	if run.responseProjection != prepareTurnProductionProjectionV1 {
		run.recallResult = buildRecallResult(
			run.sid,
			queryPreview,
			run.degraded,
			run.memories,
			run.evidence,
			run.kgTriples,
			run.episodeSums,
			run.chatLogs,
			run.resumePack,
			run.vectorShadow,
			run.storylines,
			run.worldRules,
			run.pendingThreads,
			run.profile,
			run.memoryTopK,
			run.injectionAssembly.MemoryRecallQuery,
		)
	}

	run.packetMode = "store_backed_shadow"
	if run.degraded {
		run.packetMode = "off"
	}

	if run.injectionText != "" {
		run.injectionOut = run.injectionText
	}
	if run.inputContextText != "" {
		run.inputContextOut = run.inputContextText
	}

	run.sessionState = map[string]any{}
	run.narrativeControl = map[string]any{}
	run.continuityPack = map[string]any{}
	run.progressionLedger = buildProgressionLedger(run.sid, run.degraded, run.storylines, run.worldRules, run.pendingThreads, run.episodeSums, run.supportRecallLimit)
	run.personaRecollection = map[string]any{}
	run.characterPrivateRecollection = map[string]any{}
	if run.responseProjection != prepareTurnProductionProjectionV1 {
		run.sessionState = buildSessionState(run.sid, run.degraded, run.activeStates, run.storylines, run.charStates, run.charEvents, run.chatLogs, run.worldRules, run.pendingThreads, run.sessionStateReads)
		run.narrativeControl = buildNarrativeControl(run.degraded, run.storylines, run.worldRules, run.pendingThreads, run.charStates)
		run.continuityPack = buildContinuityPack(run.sid, queryPreview, run.degraded, run.resumePack, run.episodeSums, run.chatLogs, run.activeStates, run.canonicalLayers, run.supportRecallLimit)
		run.personaRecollection = buildPersonaRecollectionSurface(run.sid, run.personaEntries, run.injectionAssembly.PersonaText)
		run.characterPrivateRecollection = buildCharacterPrivateRecollectionSurface(run.sid, run.characterPrivateMemories, run.injectionAssembly.CharacterPrivateText)
	}
}

// describeRetrieval fills the retrieval descriptions only the full answer shows.
func (run *prepareTurnRun) describeRetrieval() {
	// Historical migration/debug surfaces are excluded from the production
	// compact projection. They remain available to explicit legacy callers.

	var indexSnapshot map[string]any
	if run.responseProjection != prepareTurnProductionProjectionV1 {
		run.retrievalRoleBoundary = buildRetrievalRoleBoundary(run.sid, run.storylines, run.worldRules, run.charStates, run.activeStates, run.pendingThreads, run.chatLogs)
		run.retrievalIndexIR = buildRetrievalIndexIRSupportOnly(run.recallResult, run.memories, run.evidence, run.kgTriples, run.chatLogs, run.resumePack)
		run.retrievalExtendAuthority = buildRetrievalExtendAuthority(run.retrievalRoleBoundary)
		run.temporalReadValidityFirst = buildTemporalReadValidityFirst(run.chatLogs, run.episodeSums, len(run.chatLogs))
		run.sessionMemoryBoundary = buildSessionMemoryBoundary(run.sid, run.activeStates, run.pendingThreads, run.chatLogs, run.storylines, run.worldRules, run.charStates)
		run.bridgePromotionEntry = buildBridgePromotionEntry(run.sid, run.pendingThreads, run.canonicalLayers)
		run.sessionFirstPermanentFallbackReadRule = buildSessionFirstPermanentFallbackReadRule(run.sid, run.sessionMemoryBoundary, run.retrievalRoleBoundary)
		run.promotionWaitVisibility = buildPromotionWaitVisibility(run.sid, run.pendingThreads, run.canonicalLayers, run.chatLogs)
		run.retrievalUnitsIR = buildRetrievalUnitsIR(run.sid, run.memories, run.evidence, run.kgTriples, run.chatLogs, run.resumePack)
		run.directEvidenceDualRepresentation = buildDirectEvidenceDualRepresentation(run.evidence)
		run.sourceTaggedRetrievalUnitSurface = buildSourceTaggedRetrievalUnitSurface(run.memories, run.evidence, run.kgTriples, run.chatLogs, run.resumePack)
		run.rawTurnSpanMetadata = buildRawTurnSpanMetadata(run.chatLogs, run.episodeSums, run.memories, run.evidence, run.resumePack)
		run.signalMixContract = buildSignalMixContract(run.sid, run.memories, run.evidence, run.kgTriples, run.chatLogs, run.episodeSums)
		run.queryClassRouting = buildQueryClassRouting(run.sid, run.memories, run.evidence, run.kgTriples, run.chatLogs, run.episodeSums)
		run.retrievalResultInspection = buildRetrievalResultInspection(run.sid, run.memories, run.evidence, run.kgTriples, run.chatLogs, run.episodeSums, run.supportRecallLimit)
		run.sparseTailRecall = buildSparseTailRecall(run.sid, run.memories, run.evidence, run.kgTriples, run.chatLogs, run.episodeSums)
		run.validityWindowReading = buildValidityWindowReading(run.sid, run.chatLogs, run.episodeSums, run.evidence, run.memories)
		run.truthCoexistenceRules = buildTruthCoexistenceRules(run.sid, run.evidence, run.memories, run.chatLogs)
		run.temporalDisambiguationContract = buildTemporalDisambiguationContract(run.sid, run.chatLogs, run.episodeSums, run.evidence, run.memories)
		run.promotionLagInvisibilitySplit = buildPromotionLagInvisibilitySplit(run.sid, run.pendingThreads, run.canonicalLayers, run.chatLogs, run.evidence)
		run.sessionPermanentAuthorityReplay = buildSessionPermanentAuthorityReplay(run.sid, run.retrievalRoleBoundary)
		run.normalizedUnitSupportOnlyReplay = buildNormalizedUnitSupportOnlyReplay(run.sid, run.retrievalUnitsIR)
		run.multiSignalRetrievalInspectionReplay = buildMultiSignalRetrievalInspectionReplay(run.sid, run.signalMixContract, run.retrievalResultInspection)
		run.validityWindowTemporalReplay = buildValidityWindowTemporalReplay(run.sid, run.temporalReadValidityFirst, run.validityWindowReading)
		run.sourceTaggedAuthorityAwareAssemblyReplay = buildSourceTaggedAuthorityAwareAssemblyReplay(run.sid, run.sourceTaggedRetrievalUnitSurface, run.retrievalRoleBoundary)
		run.criticTruncationSpilloverReplay = buildCriticTruncationSpilloverReplay(run.sid, run.rawTurnSpanMetadata, run.sparseTailRecall, run.retrievalUnitsIR)
		documents := run.retrievalDocuments()
		indexSnapshot = retrievalIndexSnapshotFromDocuments(run.sid, documents)
		run.sessionPartitionedIndex = buildSessionPartitionedIndex(run.sid, documents, indexSnapshot)
		run.indexLifecycle = buildIndexLifecycle(run.sid, run.vectorShadow)
		run.sourceLookupAudit = buildSourceLookupAudit(run.sid, run.evidence, run.memories, run.kgTriples, run.chatLogs)
		run.runtimeToggle = buildRuntimeToggle(run.sid, run.degraded, run.injectionEnabled, run.inputContextEnabled, run.maxInjectionChars, run.maxInputContextChars)
	}
}

// prepareGuidance decides whether the Publisher may guide this turn.
func (run *prepareTurnRun) prepareGuidance() (answered bool) {
	run.inputAnchorGovernor = buildInputAnchorGovernor(run.rawUserInput, run.inputContextText, run.inputContextTruncated, run.maxInputContextChars, run.chatLogs, run.resumePack, run.activeStates, run.canonicalLayers, run.episodeSums, run.pendingThreads, run.storylines)
	run.boundedMemoryDeliveryLineage = boundedPrepareTurnMemoryDeliveryLineage(run.sid, run.injectionAssembly.MemoryDeliveryLineage, run.chatLogs)
	run.responseExecutionContract = buildResponseExecutionContractWithMemoryLineage(run.sid, run.inputAnchorGovernor, run.selectedStorylines, run.pendingThreads, run.activeStates, run.canonicalLayers, run.worldRules, run.injectionAssembly, run.languageContext, run.currentInputDecision, run.hostContextReferenceEvidence, run.inputContextText)
	supervisorSupportPacket := buildSupervisorSupportPacket(run.sid, run.rawUserInput, run.responseExecutionContract, run.injectionAssembly.MemoryDeliveryLineage, run.inputContextText, run.injectionAssembly.CharacterMemorySupport, run.injectionAssembly.MemoryDeliveryPlan)
	attachPrepareTurnLorebookPublisherSupport(run.responseExecutionContract, supervisorSupportPacket, &run.lorebookReference)
	run.preprocessingNotes = buildPrepareTurnPreprocessingNotes(run.injectionAssembly.Preprocessing, run.injectionAssembly.MemoryDeliveryPlan, &run.lorebookReference)
	if run.preprocessingNotes != nil {
		run.injectionAssembly.MemoryDeliveryPlan["preprocessing_notes"] = run.preprocessingNotes
		supervisorSupportPacket["delivered_preprocessing_notes"] = run.preprocessingNotes["items"]
		supervisorSupportPacket["preprocessing_source_catalog"] = run.preprocessingNotes["source_catalog"]
	}
	run.guideEligibility = buildPrepareTurnGuideEligibility(run.guideMode, run.guideStrength, run.injectionEnabled, run.narrativeSupportMaxChars, run.responseExecutionContract)
	run.responseExecutionContract["guide_eligibility"] = run.guideEligibility
	run.supervisorInputPack["guide_eligibility"] = run.guideEligibility
	run.guideEligible = extractionStringFromAny(run.guideEligibility["status"]) == "eligible"
	run.supervisorInputPack["response_execution_contract"] = run.responseExecutionContract
	run.supervisorInputPack["support_packet"] = supervisorSupportPacket
	run.guidanceItems = []prepareTurnGuidanceItem{}
	run.supervisorCallStatus = "disabled"

	run.supervisorEnabled = run.req.Settings.SupervisorEnabled == nil || *run.req.Settings.SupervisorEnabled
	run.executionContractReady, _ = supervisorExecutionContractReady(run.supervisorInputPack)
	run.executionContractReady = run.executionContractReady && run.guideEligible
	if run.s.prepareTurnClientGone(run.r, run.workflowRequestID, turnWorkflowStageContext) {
		return true
	}
	if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
		run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStageContext, "succeeded", "")
	}
	return false
}

// callPublisher asks the Publisher for guidance, if it is on.
func (run *prepareTurnRun) callPublisher() (answered bool) {
	switch {
	case run.guideDisabled || run.guideMode == "off" || !run.supervisorEnabled:
		run.supervisorCallStatus = "disabled"
		if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
			run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStagePublisherLLM, "skipped", run.supervisorCallStatus)
		}
	case extractionStringFromAny(run.guideEligibility["status"]) == "injection_disabled":
		run.supervisorCallStatus = "deferred_injection_disabled"
		if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
			run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStagePublisherLLM, "skipped", run.supervisorCallStatus)
		}
	case extractionStringFromAny(run.guideEligibility["status"]) == "budget_disabled":
		run.supervisorCallStatus = "deferred_budget_disabled"
		if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
			run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStagePublisherLLM, "skipped", run.supervisorCallStatus)
		}
	case !run.guideEligible:
		run.supervisorCallStatus = "deferred_no_guide_support"
		if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
			run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStagePublisherLLM, "skipped", run.supervisorCallStatus)
		}
	case !run.executionContractReady:
		run.supervisorCallStatus = "deferred_no_execution_evidence"
		if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
			run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStagePublisherLLM, "skipped", run.supervisorCallStatus)
		}
	default:
		llmCfg := run.s.supervisorLLMConfig()
		if !llmCfg.hasConfig() {
			run.supervisorCallStatus = "not_configured"
			if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
				run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStagePublisherLLM, "skipped", run.supervisorCallStatus)
				run.s.TurnWorkflows.addWarning(run.workflowRequestID, "PUBLISHER_LLM_NOT_CONFIGURED", "turn_hud.warning.publisher_llm_not_configured", turnWorkflowStagePublisherLLM)
			}
		} else {
			if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
				run.s.TurnWorkflows.startStage(run.workflowRequestID, turnWorkflowStagePublisherLLM)
			}
			supervisorStartedAt := time.Now()
			result, llmTrace, err := run.s.runSupervisorLLM(run.r.Context(), run.sid, run.supervisorInputPack, llmCfg)
			run.timing.addElapsed("supervisor_llm", supervisorStartedAt)
			run.supervisorInputPack["llm_trace"] = llmTrace
			if err != nil {
				run.supervisorCallStatus = "failed_open"
				run.supervisorCallReason = extractionFirstNonEmpty(
					extractionStringFromAny(llmTrace["failure_code"]),
					"publisher_llm_failed_open",
				)
				run.supervisorInputPack["llm_error"] = scrubProxySecret(err.Error(), llmCfg.APIKey)
				if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
					run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStagePublisherLLM, "failed", run.supervisorCallReason)
					run.s.TurnWorkflows.addWarning(run.workflowRequestID, "PUBLISHER_LLM_FAILED_OPEN", "turn_hud.warning.publisher_llm_failed_open", turnWorkflowStagePublisherLLM)
				}
			} else {
				run.supervisorResult = result
				proposal := mapFromAny(mapFromAny(result["directive"])["supervisor_scene_proposal"])
				proposalStatus := extractionStringFromAny(proposal["status"])
				switch proposalStatus {
				case "publisher_response_container_invalid", "publisher_llm_empty_content", "publisher_json_malformed", "publisher_json_truncated", "publisher_schema_invalid":
					run.supervisorCallStatus = proposalStatus
					run.supervisorCallReason = extractionFirstNonEmpty(
						extractionStringFromAny(proposal["reason_code"]),
						proposalStatus,
					)
					if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
						run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStagePublisherLLM, "failed", run.supervisorCallReason)
						run.s.TurnWorkflows.addWarning(run.workflowRequestID, "PUBLISHER_LLM_MALFORMED_FAILED_OPEN", "turn_hud.warning.publisher_llm_malformed_failed_open", turnWorkflowStagePublisherLLM)
					}
				case "valid_empty":
					run.supervisorCallStatus = "valid_empty"
					run.supervisorCallReason = "publisher_valid_empty"
					if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
						run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStagePublisherLLM, "succeeded", "publisher_valid_empty")
					}
				case "publisher_plan_no_valid_items":
					run.supervisorCallStatus = "publisher_plan_no_valid_items"
					run.supervisorCallReason = "publisher_plan_no_valid_items"
					if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
						run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStagePublisherLLM, "succeeded", "publisher_plan_no_valid_items")
						run.s.TurnWorkflows.addWarning(run.workflowRequestID, "PUBLISHER_PLAN_NO_VALID_ITEMS", "turn_hud.warning.publisher_llm_malformed_failed_open", turnWorkflowStagePublisherLLM)
					}
				case "ready", "partial":
					publisherPlan := mapFromAny(proposal["publisher_plan"])
					planStatus := extractionStringFromAny(publisherPlan["status"])
					if extractionStringFromAny(publisherPlan["contract_version"]) == "publisher_plan.v2" &&
						(planStatus == "ready" || planStatus == "partial") {
						run.supervisorCallStatus = "applied"
						if planStatus == "partial" {
							run.supervisorCallStatus = "applied_partial"
							run.supervisorCallReason = "publisher_plan_partial"
						}
						if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
							run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStagePublisherLLM, "succeeded", run.supervisorCallReason)
						}
					} else {
						run.supervisorCallStatus = "proposal_0"
						run.supervisorCallReason = extractionFirstNonEmpty(
							extractionStringFromAny(publisherPlan["reason_code"]),
							"publisher_plan_zero",
						)
						if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
							run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStagePublisherLLM, "succeeded", run.supervisorCallReason)
						}
					}
				default:
					run.supervisorCallStatus = "proposal_0"
					run.supervisorCallReason = "publisher_proposal_not_ready"
					if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
						run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStagePublisherLLM, "failed", run.supervisorCallReason)
					}
				}
				run.guidanceItems = append(run.guidanceItems, supervisorSceneProposalGuidanceItems(result, run.publisherGuidanceFormat)...)
			}
		}
	}
	if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
		run.s.TurnWorkflows.setFact(run.workflowRequestID, buildTurnWorkflowHUDNarrativeGuidanceFact(run.supervisorCallStatus, run.supervisorCallReason))
	}
	if run.supervisorCallStatus == "failed_open" {
		run.guidanceItems = append(run.guidanceItems, prepareTurnGuidanceItem{
			Key:        "publisher_plan",
			Title:      "Publisher Guidance",
			Status:     "failed",
			ReasonCode: run.supervisorCallReason,
		})
	}
	if run.s.prepareTurnClientGone(run.r, run.workflowRequestID, turnWorkflowStagePublisherLLM) {
		return true
	}
	if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
		run.s.TurnWorkflows.startStage(run.workflowRequestID, turnWorkflowStagePayload)
	}
	return false
}

// planPayload decides what goes into the request to the model, and where.
func (run *prepareTurnRun) planPayload() {
	effectiveNarrativeSupportMaxChars := 0
	if run.guideEligible {
		effectiveNarrativeSupportMaxChars = run.narrativeSupportMaxChars
	}
	run.payloadApplicationPlan = buildPrepareTurnPayloadApplicationPlan(
		run.rawUserInput,
		run.referenceText,
		run.mainMemoryAndStateText,
		run.inputContextText,
		run.injectionEnabled,
		run.inputContextEnabled,
		run.maxInjectionChars,
		run.referenceBudgetPolicy.TotalCapChars,
		effectiveNarrativeSupportMaxChars,
		run.guidanceItems,
		run.supervisorCallStatus,
		run.preprocessingNotes,
	)
	if cap := intFromAny(run.secretMemoryBudget["cap_chars"], 0); cap > 0 {
		attachPrepareTurnAdditionalPayloadLane(run.payloadApplicationPlan, "protected_secret", "Protected Memory Guidance", run.secretMemoryText, cap, run.injectionEnabled, nil)
	}
	if cap := intFromAny(run.bodyMemoryBudget["cap_chars"], 0); cap > 0 {
		attachPrepareTurnAdditionalPayloadLane(run.payloadApplicationPlan, "body_tracking", "Body State Context", run.bodyMemoryText, cap, run.injectionEnabled, nil)
	}
	if run.lorebookReference.Mode == prepareTurnLorebookModeReferenceAssist {
		attachPrepareTurnLorebookReferenceLane(
			run.payloadApplicationPlan,
			run.lorebookReference.deliveryText,
			run.lorebookReference.BudgetChars,
			run.injectionEnabled,
			run.lorebookReference.deliveredSourceRefs(),
		)
	}
	run.payloadApplicationPlan["guide_eligibility"] = run.guideEligibility
	guidanceApplicationTrace := mapFromAny(run.payloadApplicationPlan["guidance_application_trace"])
	guidanceApplicationTrace["eligibility"] = run.guideEligibility["status"]
	guidanceApplicationTrace["eligibility_reason"] = run.guideEligibility["reason_code"]
	guidanceApplicationTrace["guide_mode"] = run.guideEligibility["guide_mode"]
	guidanceApplicationTrace["guide_strength"] = run.guideEligibility["guide_strength"]
	guidanceApplicationTrace["publisher_guidance_format"] = run.publisherGuidanceFormat
	guidanceApplicationTrace["requested_budget_chars"] = run.narrativeSupportMaxChars
	guidanceApplicationTrace["guide_eligibility"] = run.guideEligibility
	run.payloadApplicationPlan["guidance_application_trace"] = guidanceApplicationTrace
	attachPrepareTurnPayloadBudgetLedger(
		run.payloadApplicationPlan,
		map[string]int{
			"long_term_memory":   run.maxInjectionChars,
			"body_tracking":      intFromAny(run.bodyMemoryBudget["cap_chars"], 0),
			"protected_secret":   intFromAny(run.secretMemoryBudget["cap_chars"], 0),
			"original_work":      run.referenceBudgetBasisChars,
			"lorebook_reference": run.lorebookReferenceMaxChars,
			"output_guidance":    run.narrativeSupportMaxChars,
		},
		map[string]prepareTurnPayloadBudgetLaneStats{
			"long_term_memory": prepareTurnMemoryPayloadBudgetStats(run.injectionAssembly.MemoryDeliveryPlan, run.reversibleStateText),
			"protected_secret": {CandidateCount: intFromAny(run.secretMemoryBudget["candidate_count"], 0), CandidateChars: intFromAny(run.secretMemoryBudget["candidate_chars"], 0), SelectedCount: intFromAny(run.secretMemoryBudget["selected_count"], 0), SelectedChars: len([]rune(run.secretMemoryText)), FinalCount: intFromAny(run.secretMemoryBudget["selected_count"], 0), EffectiveCap: prepareTurnPayloadBudgetEnabledCap(run.injectionEnabled, intFromAny(run.secretMemoryBudget["cap_chars"], 0)), ExclusionReason: map[string]int{"protected_secret_char_budget_reached": intFromAny(run.secretMemoryBudget["budget_deferred_count"], 0), "protected_secret_not_scene_related": intFromAny(run.secretMemoryBudget["unrelated_count"], 0)}},
			"body_tracking":    {CandidateCount: intFromAny(run.bodyMemoryBudget["candidate_count"], 0), CandidateChars: intFromAny(run.bodyMemoryBudget["candidate_chars"], 0), SelectedCount: intFromAny(run.bodyMemoryBudget["selected_count"], 0), SelectedChars: len([]rune(run.bodyMemoryText)), FinalCount: intFromAny(run.bodyMemoryBudget["selected_count"], 0), EffectiveCap: prepareTurnPayloadBudgetEnabledCap(run.injectionEnabled, intFromAny(run.bodyMemoryBudget["cap_chars"], 0)), ExclusionReason: map[string]int{"body_tracking_char_budget_reached": intFromAny(prepareTurnPayloadBudgetReasonCounts(run.injectionAssembly.MemoryDeliveryPlan["exclusion_reasons"])["body_tracking_char_budget_reached"], 0)}},
			"original_work": prepareTurnOriginalWorkPayloadBudgetStats(
				run.referenceCandidateRecall,
				run.referenceRecall,
				run.primaryCanonBase,
				run.referenceInjectedCount,
				run.referenceBudgetPolicy,
				run.referenceInjectionEnabled,
			),
			"lorebook_reference": prepareTurnLorebookPayloadBudgetStats(run.lorebookReference),
			"output_guidance":    prepareTurnGuidancePayloadBudgetStats(run.payloadApplicationPlan),
			"preprocessing_notes": {
				CandidateCount: intFromAny(run.preprocessingNotes["count"], 0), CandidateChars: intFromAny(run.preprocessingNotes["used_chars"], 0),
				SelectedCount: intFromAny(run.preprocessingNotes["count"], 0), SelectedChars: intFromAny(run.preprocessingNotes["used_chars"], 0),
				FinalCount: intFromAny(run.preprocessingNotes["count"], 0), EffectiveCap: intFromAny(run.preprocessingNotes["used_chars"], 0),
			},
		},
	)
	run.payloadApplicationPlan["recomposer_enhancement_contract"] = buildPrepareTurnRecomposerEnhancementContract(
		run.sid,
		run.turnIndex,
		run.injectionAssembly.MemoryDeliveryPlan,
		run.boundedMemoryDeliveryLineage,
		run.payloadApplicationPlan,
		run.supervisorCallStatus,
	)
	requestCorrelationID := stringPtrValue(run.prepareSourceContract.LaneStatus.RequestCorrelationID, "")
	if strings.TrimSpace(requestCorrelationID) == "" {
		requestCorrelationID = extractionStringFromAny(run.req.ClientMeta["archive_center_request_correlation_id"])
	}
	run.memoryTransportPlan, run.memoryTransportPayload = buildPrepareTurnMemoryTransport(
		run.memoryTransportMode,
		run.payloadApplicationPlan,
		requestCorrelationID,
		pdfmemory.Generate,
	)
	memoryRecallBindings := map[string]any{
		"chat_session_id": run.sid,
	}
	if run.req.TurnIndex != nil {
		memoryRecallBindings["turn_index"] = *run.req.TurnIndex
	}
	if sourceObservationRef := stringPtrValue(run.currentInputDecision.SelectedObservationRef, ""); strings.TrimSpace(sourceObservationRef) != "" {
		memoryRecallBindings["source_observation_ref"] = sourceObservationRef
	}
	if strings.TrimSpace(requestCorrelationID) != "" {
		memoryRecallBindings["request_correlation_id"] = requestCorrelationID
	}
	memoryRecallPlan := buildPrepareTurnMemoryRecallPlan(run.sid, memoryRecallBindings, run.injectionAssembly)
	run.sourceToPayloadLineage = attachPrepareTurnOutputFidelityLineage(
		requestCorrelationID,
		run.payloadApplicationPlan,
		run.responseExecutionContract,
		run.boundedMemoryDeliveryLineage,
	)
	run.memoryInjectionBaseline = buildMemoryInjectionBaseline41(
		run.sid, requestCorrelationID, run.rawUserInput,
		run.memories, run.evidence, run.kgTriples, run.worldRules, run.charStates, run.activeStates, run.canonicalLayers,
		run.personaEntries, run.characterPrivateMemories, run.storylines, run.pendingThreads, run.episodeSums, run.chatLogs,
		run.reversibleStateText, run.injectionAssembly, run.boundedMemoryDeliveryLineage,
	)
	run.sourceToPayloadLineage["memory_injection_baseline_id"] = run.memoryInjectionBaseline["baseline_id"]
	run.sourceToPayloadLineage["memory_injection_baseline"] = run.memoryInjectionBaseline
	run.injectionPack["payload_application_plan"] = run.payloadApplicationPlan
	run.injectionPack["memory_recall_plan"] = memoryRecallPlan
	run.injectionPack["memory_delivery_lineage"] = run.boundedMemoryDeliveryLineage
	run.injectionPack["source_to_payload_lineage"] = run.sourceToPayloadLineage
	run.injectionPack["memory_injection_baseline"] = run.memoryInjectionBaseline
	run.injectionPack["memory_transport_plan"] = run.memoryTransportPlan
	run.injectionPack["memory_budget_resolution"] = run.memoryBudgetResolution
	run.injectionPack["lorebook_reference_recall"] = run.lorebookReference
	run.injectionText = extractionStringFromAny(run.payloadApplicationPlan["auxiliary_text"])
	run.injectionPack["injection_text"] = nilIfEmpty(run.injectionText)
	if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
		memorySelection := buildTurnWorkflowHUDMemorySelection(run.injectionAssembly.MemoryDeliveryLineage, run.injectionAssembly.MemoryDeliveryPlan)
		if !clientDebugRequested(run.r) {
			// Every progress event repeats this list, which nothing displays.
			memorySelection.Items = []turnWorkflowHUDMemoryItem{}
		}
		run.s.TurnWorkflows.setMemorySelection(run.workflowRequestID, memorySelection)
	}
	if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
		selectedChars := len([]rune(run.injectionText)) + len([]rune(run.inputContextText))
		contextFact := turnWorkflowHUDFact{
			Key:      "context_selection",
			Owner:    "go_backend",
			Scope:    "current_request",
			Status:   "empty",
			Severity: turnWorkflowHUDSeverityNormal,
			Count:    intValuePtr(selectedChars),
		}
		switch {
		case selectedChars > 0:
			contextFact.Status = "selected"
			contextFact.Disposition = "selected"
			contextFact.ReasonCode = "payload_plan_context_selected"
		case !run.injectionEnabled && !run.inputContextEnabled:
			contextFact.Status = "disabled"
			contextFact.Disposition = "dropped"
			contextFact.ReasonCode = "context_delivery_disabled"
		default:
			contextFact.Status = "empty"
			contextFact.Disposition = "deferred"
			contextFact.ReasonCode = "no_context_selected"
			contextFact.Severity = turnWorkflowHUDSeverityNotice
		}
		run.s.TurnWorkflows.setFact(run.workflowRequestID, contextFact)
		run.s.TurnWorkflows.setFact(run.workflowRequestID, turnWorkflowHUDFact{
			Key:         "payload_delivery",
			Owner:       "risu_host",
			Scope:       "current_request",
			Status:      "awaiting_host_application",
			Disposition: "deferred",
			ReasonCode:  "awaiting_risu_host_payload_application",
			Severity:    turnWorkflowHUDSeverityNotice,
			Count:       intValuePtr(selectedChars),
		})
	}
}

// describeAnswer builds the previews and timings that go with the answer.
func (run *prepareTurnRun) describeAnswer() {
	if run.injectionText == "" {
		run.injectionOut = nil
	} else {
		run.injectionOut = run.injectionText
	}
	if run.inputContextText == "" {
		run.inputContextOut = nil
	} else {
		run.inputContextOut = run.inputContextText
	}
	run.helperBudgetGovernorTrace = buildHelperBudgetGovernorTrace(run.injectionAssembly, run.maxInjectionChars)

	run.tracePreview = map[string]any{
		"source":          "go_r1_read_shadow",
		"would_call_llm":  false,
		"would_write":     false,
		"prompt_source":   run.promptAssembly["prompt_source"],
		"evidence_counts": run.evidenceCounts,
		"section_summary": run.sectionSummary,
		"vector_recall_query": map[string]any{
			"query_text_source":                   stringFromMap(run.vectorShadow, "query_text_source"),
			"query_text_count":                    intFromAny(run.vectorShadow["query_text_count"], 0),
			"recent_conversation_query_limit":     intFromAny(run.vectorShadow["recent_conversation_query_limit"], 0),
			"recent_conversation_query_count":     intFromAny(run.vectorShadow["recent_conversation_query_count"], 0),
			"query_vector_count":                  intFromAny(run.vectorShadow["query_vector_count"], 0),
			"query_history_embedding_error_count": intFromAny(run.vectorShadow["query_history_embedding_error_count"], 0),
		},
		"supervisor_status":   run.supervisorInputPack["status"],
		"critic_status":       run.criticInputPack["status"],
		"storyline_selection": run.supervisorInputPack["storyline_selection"],
		"materialization":     run.materializationTrace,
		"lorebook_reference":  run.lorebookReference,
	}
	run.tracePreview["compact_orchestration"] = buildPrepareTurnCompactOrchestrationProjection(
		run.supervisorCallStatus,
		countPrepareTurnSupervisorDirectiveItems(run.guidanceItems),
		run.boundedMemoryDeliveryLineage,
		mapFromAny(mapFromAny(run.supervisorInputPack["llm_trace"])["provider_call_budget_ledger"]),
	)
	for k, v := range progressionLedgerTracePreviewFields(run.progressionLedger) {
		run.tracePreview[k] = v
	}
	run.writebackPreview = buildWritebackPreview(run.degraded)
	run.shadowCompareRecord = buildGenerationPacketShadowCompareRecord(run.injectionAssembly, run.inputContextText)
	run.inputTransparencyModel = buildPrepareTurnInputTransparencyRenderModel(run.sid, run.turnIndex, run.rawUserInput, run.inputContextText, run.injectionEnabled, run.inputContextEnabled, run.inputContextTruncated, run.degraded, run.fallbackReason, run.injectionAssembly)
	run.inputTransparencyModel["payload_application_plan"] = run.payloadApplicationPlan
	run.inputTransparencyModel["memory_transport_plan"] = run.memoryTransportPlan
	if counts := mapFromAny(run.inputTransparencyModel["counts"]); len(counts) > 0 {
		counts["auxiliary_context_chars"] = intFromAny(run.payloadApplicationPlan["auxiliary_chars"], 0)
		counts["input_context_chars"] = intFromAny(run.payloadApplicationPlan["input_context_chars"], 0)
	}
	run.effectiveInputPreview = buildPrepareTurnEffectiveInputPreview(run.sid, run.turnIndex, run.rawUserInput, stringPtrValue(run.currentInputDecision.SelectedObservationRef, "go_current_input_decision"), run.requestType, run.applyMode, run.inputContextText, run.injectionEnabled, run.inputContextEnabled, run.inputContextTruncated, run.degraded, run.fallbackReason, run.injectionAssembly)
	run.effectiveInputPreview["capture_stage"] = "prepare_turn_before_request"
	run.effectiveInputPreview["post_generation_data_included"] = false
	run.effectiveInputPreview["input_context_source"] = run.inputContextSource
	run.effectiveInputPreview["payload_application_plan"] = run.payloadApplicationPlan
	run.effectiveInputPreview["memory_transport_plan"] = run.memoryTransportPlan
	run.effectiveInputPreview["auxiliary_context_chars"] = len([]rune(run.injectionText))
	run.effectiveInputPreview["input_context_chars"] = len([]rune(run.inputContextText))
	run.timing.addElapsed("response_assembly", run.responseAssemblyStartedAt)
	run.backendTiming = run.timing.snapshot()
	run.backendTiming["memory_preparation"] = run.measurement.snapshot()
	run.backendTiming["vector_recall"] = map[string]any{
		"breakdown_ms": run.vectorShadow["breakdown_ms"], "query_observations": run.vectorShadow["query_observations"],
		"query_count": run.vectorShadow["query_vector_count"], "session_count": len(prepareTurnVectorHistorySessionIDs(run.sid, []prepareTurnHistoryScope{run.historyScope})),
		"precise_pass_attempted": run.vectorShadow["precise_memory_search_attempted"], "precise_pass_status": run.vectorShadow["precise_memory_search_result"],
		"query_includes_embeddings": run.vectorShadow["query_includes_embeddings"], "response_bytes_basis": run.vectorShadow["query_response_bytes_basis"],
	}
	run.backendTiming["memory_assembly"] = run.memoryAssemblyTiming
	if run.s.TurnWorkflows != nil && run.workflowRequestID != "" {
		run.s.TurnWorkflows.finishStage(run.workflowRequestID, turnWorkflowStagePayload, "succeeded", "")
		run.s.TurnWorkflows.awaitFinal(run.workflowRequestID)
	}
	run.turnWorkflowHUD = run.s.turnWorkflowHUDSnapshot(run.workflowRequestID)
	run.publisherCallBudgetLedger = nilIfEmptyMap(mapFromAny(mapFromAny(run.supervisorInputPack["llm_trace"])["provider_call_budget_ledger"]))
}

// writeCompactAnswer answers the plugin.
func (run *prepareTurnRun) writeCompactAnswer() (answered bool) {
	if run.responseProjection == prepareTurnProductionProjectionV1 {
		compactEffectiveInputPreview := make(map[string]any, len(run.effectiveInputPreview))
		for key, value := range run.effectiveInputPreview {
			compactEffectiveInputPreview[key] = value
		}
		delete(compactEffectiveInputPreview, "payload_application_plan")
		delete(compactEffectiveInputPreview, "memory_transport_plan")
		responseMemoryDeliveryPlan := compactPrepareTurnMemoryQueryText(mapFromAny(run.injectionPack["memory_delivery_plan"]))
		responseInputTransparencyModel := run.inputTransparencyModel
		responseMemoryRecallPlan := mapFromAny(run.injectionPack["memory_recall_plan"])
		if !clientDebugRequested(run.r) {
			// Normal mode: keep the LLM payload and decisions, drop diagnostic
			// texts the plugin never reads (see prepare_turn_lean_response.go).
			responseMemoryDeliveryPlan = leanPrepareTurnMemoryDeliveryPlan(responseMemoryDeliveryPlan)
			languageTrace := []string{"counts", "language_aware_injection"}
			compactEffectiveInputPreview = withoutNestedKey(compactEffectiveInputPreview, languageTrace, "memory_language_trace")
			responseInputTransparencyModel = withoutNestedKey(responseInputTransparencyModel, languageTrace, "memory_language_trace")
			responseInputTransparencyModel = withoutNestedKey(responseInputTransparencyModel, []string{"language_injection_trace"}, "memory_language_trace")
			characterMemory := []string{"counts", "character_memory_delivery"}
			compactEffectiveInputPreview = withoutNestedKey(compactEffectiveInputPreview, characterMemory, "eligible_items")
			responseInputTransparencyModel = withoutNestedKey(responseInputTransparencyModel, characterMemory, "eligible_items")
			responseInputTransparencyModel = withoutRenderBlockTexts(responseInputTransparencyModel)
			responseMemoryRecallPlan = withoutNestedKey(responseMemoryRecallPlan, []string{"selection"}, "selected_lineage_items")
		}
		run.tracePreview["response_projection"] = map[string]any{
			"contract_version": prepareTurnProductionProjectionV1,
			"status":           "ready",
			"legacy_surfaces":  "omitted",
		}
		compactInjectionPack := map[string]any{
			"contract_version": "prepare_turn.compact_injection_pack.v1",
			"counts": map[string]any{
				"retrieval_methods": run.injectionAssembly.Counts["retrieval_methods"],
			},
			"payload_application_plan":        run.payloadApplicationPlan,
			"memory_recall_plan":              responseMemoryRecallPlan,
			"memory_delivery_plan":            responseMemoryDeliveryPlan,
			"memory_delivery_lineage":         run.boundedMemoryDeliveryLineage,
			"source_to_payload_lineage":       run.sourceToPayloadLineage,
			"memory_injection_baseline":       run.memoryInjectionBaseline,
			"memory_transport_plan":           run.memoryTransportPlan,
			"turn_finalization_policy":        run.turnFinalizationPolicy,
			"temporal_packet":                 run.injectionPack["temporal_packet"],
			"temporal_packet_text":            run.injectionPack["temporal_packet_text"],
			"character_perspective_packet":    run.injectionPack["character_perspective_packet"],
			"character_perspective_text":      run.injectionPack["character_perspective_text"],
			"active_interaction_packet":       run.injectionPack["active_interaction_packet"],
			"active_interaction_public_text":  run.injectionPack["active_interaction_public_text"],
			"active_interaction_guarded_text": run.injectionPack["active_interaction_guarded_text"],
			"reversible_state_packet":         run.injectionPack["reversible_state_packet"],
			"reversible_state_text":           run.injectionPack["reversible_state_text"],
			"lorebook_reference_recall":       run.lorebookReference,
		}
		response := map[string]any{
			"status":                          "ok",
			"backend_instance_id":             run.s.backendInstanceID(),
			"source":                          "shadow",
			"response_projection":             prepareTurnProductionProjectionV1,
			"chat_session_id":                 run.sid,
			"generated_at":                    time.Now().UTC().Format(time.RFC3339),
			"request_type":                    run.requestType,
			"fallback_reason":                 run.fallbackReason,
			"supervisor_result":               run.supervisorResult,
			"publisher_call_budget_ledger":    run.publisherCallBudgetLedger,
			"injection_pack":                  compactInjectionPack,
			"payload_application_plan":        run.payloadApplicationPlan,
			"source_to_payload_lineage":       run.sourceToPayloadLineage,
			"memory_injection_baseline":       run.memoryInjectionBaseline,
			"memory_transport_plan":           run.memoryTransportPlan,
			"turn_finalization_policy":        run.turnFinalizationPolicy,
			"memory_transport_payload":        run.memoryTransportPayload,
			"memory_budget_resolution":        run.memoryBudgetResolution,
			"language_context":                run.languageContext,
			"input_transparency_model":        responseInputTransparencyModel,
			"effective_input_preview":         compactEffectiveInputPreview,
			"backend_timing":                  run.backendTiming,
			"turn_workflow_hud":               run.turnWorkflowHUD,
			"source_contract":                 run.prepareSourceContract,
			"current_input_decision":          run.currentInputDecision,
			"message_source_envelope":         run.currentInputDecision.Envelope,
			"session_bootstrap":               run.sessionBootstrap,
			"host_context_reference_evidence": run.hostContextReferenceEvidence,
			"response_execution_contract":     run.responseExecutionContract,
			"trace_preview":                   run.tracePreview,
			"reference_injection": map[string]any{
				"enabled":          run.referenceInjectionEnabled,
				"applied":          run.referenceText != "",
				"selected_count":   len(run.referenceRecall.InjectionItems),
				"injected_count":   run.referenceInjectedCount,
				"scene_used_chars": run.referenceSceneUsedChars,
				"budget_policy":    run.referenceBudgetPolicy,
			},
			"lorebook_reference": run.lorebookReference,
		}
		if !clientDebugRequested(run.r) {
			response = withoutRepeatedPlans(response)
		}
		writeLargeJSON(run.w, http.StatusOK, response)
		return true
	}
	return false
}

package httpapi

import (
	"strings"
	"unicode/utf8"

	"github.com/risulongmemory/archive-center-go/internal/pdfmemory"
)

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
	run.addPayloadLanes()
	run.explainPayloadGuidance()
	run.accountForPayloadBudgets()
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
	run.sourceToPayloadLineage = attachPrepareTurnOutputFidelityLineage(
		requestCorrelationID,
		run.payloadApplicationPlan,
		run.responseExecutionContract,
		run.boundedMemoryDeliveryLineage,
	)
	run.recordInjectionBaseline(requestCorrelationID)
	run.injectionPack["payload_application_plan"] = run.payloadApplicationPlan
	run.injectionPack["memory_delivery_lineage"] = run.boundedMemoryDeliveryLineage
	run.injectionPack["source_to_payload_lineage"] = run.sourceToPayloadLineage
	run.injectionPack["memory_injection_baseline"] = run.memoryInjectionBaseline
	run.injectionPack["memory_transport_plan"] = run.memoryTransportPlan
	run.injectionPack["memory_budget_resolution"] = run.memoryBudgetResolution
	run.injectionPack["lorebook_reference_recall"] = run.lorebookReference
	run.injectionText = extractionStringFromAny(run.payloadApplicationPlan["auxiliary_text"])
	run.injectionPack["injection_text"] = nilIfEmpty(run.injectionText)
	run.reportPayloadPlan()
}

// addPayloadLanes adds the memories that have a budget of their own.
func (run *prepareTurnRun) addPayloadLanes() {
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
}

// explainPayloadGuidance records why there is guidance or not.
func (run *prepareTurnRun) explainPayloadGuidance() {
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
}

// accountForPayloadBudgets records what each kind of content was allowed and
// what it used.
func (run *prepareTurnRun) accountForPayloadBudgets() {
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
			"protected_secret": prepareTurnReservedLaneStats(run.secretMemoryBudget, run.secretMemoryText, run.injectionEnabled, map[string]int{
				"protected_secret_char_budget_reached": intFromAny(run.secretMemoryBudget["budget_deferred_count"], 0),
				"protected_secret_not_scene_related":   intFromAny(run.secretMemoryBudget["unrelated_count"], 0),
			}),
			"body_tracking": prepareTurnReservedLaneStats(run.bodyMemoryBudget, run.bodyMemoryText, run.injectionEnabled, map[string]int{
				"body_tracking_char_budget_reached": prepareTurnPayloadBudgetReasonCounts(run.injectionAssembly.MemoryDeliveryPlan["exclusion_reasons"])["body_tracking_char_budget_reached"],
			}),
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
}

// prepareTurnReservedLaneStats describes a kind of memory that has a budget of
// its own.
func prepareTurnReservedLaneStats(budget map[string]any, text string, enabled bool, excluded map[string]int) prepareTurnPayloadBudgetLaneStats {
	selected := intFromAny(budget["selected_count"], 0)
	return prepareTurnPayloadBudgetLaneStats{
		CandidateCount: intFromAny(budget["candidate_count"], 0), CandidateChars: intFromAny(budget["candidate_chars"], 0),
		SelectedCount: selected, SelectedChars: utf8.RuneCountInString(text), FinalCount: selected,
		EffectiveCap:    prepareTurnPayloadBudgetEnabledCap(enabled, intFromAny(budget["cap_chars"], 0)),
		ExclusionReason: excluded,
	}
}

// recordInjectionBaseline records how many rows of each kind were found and
// delivered.
func (run *prepareTurnRun) recordInjectionBaseline(requestCorrelationID string) {
	run.memoryInjectionBaseline = buildMemoryInjectionBaseline41(memoryInjectionBaselineInput{
		sessionID: run.sid, requestCorrelationID: requestCorrelationID, rawUserInput: run.rawUserInput,
		memories:                 run.memories,
		evidence:                 run.evidence,
		kgTriples:                run.kgTriples,
		worldRules:               run.worldRules,
		charStates:               run.charStates,
		activeStates:             run.activeStates,
		canonicalLayers:          run.canonicalLayers,
		personaEntries:           run.personaEntries,
		characterPrivateMemories: run.characterPrivateMemories,
		storylines:               run.storylines,
		pendingThreads:           run.pendingThreads,
		episodeSums:              run.episodeSums,
		chatLogs:                 run.chatLogs,
		reversibleStateText:      run.reversibleStateText, assembly: run.injectionAssembly, memoryLineage: run.boundedMemoryDeliveryLineage,
	})
	run.sourceToPayloadLineage["memory_injection_baseline_id"] = run.memoryInjectionBaseline["baseline_id"]
	run.sourceToPayloadLineage["memory_injection_baseline"] = run.memoryInjectionBaseline
}

// reportPayloadPlan shows the selection in the progress display.
func (run *prepareTurnRun) reportPayloadPlan() {
	if run.s.TurnWorkflows == nil || run.workflowRequestID == "" {
		return
	}
	memorySelection := buildTurnWorkflowHUDMemorySelection(run.injectionAssembly.MemoryDeliveryLineage, run.injectionAssembly.MemoryDeliveryPlan)
	if !clientDebugRequested(run.r) {
		// Every progress event repeats this list, which nothing displays.
		memorySelection.Items = []turnWorkflowHUDMemoryItem{}
	}
	run.s.TurnWorkflows.setMemorySelection(run.workflowRequestID, memorySelection)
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

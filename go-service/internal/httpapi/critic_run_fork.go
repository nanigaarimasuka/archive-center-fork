package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/dto"
)

// criticRun asks the critic what a turn changed and checks its answer.
type criticRun struct {
	// The request.
	s                      *Server
	ctx                    context.Context
	sid                    string
	turnIndex              int
	userInput              string
	assistantContent       string
	contextMessages        []map[string]any
	outputLanguageOverride *map[string]any
	cfg                    completeTurnLLMConfig
	canonicalChatLogs      bool
	inputPolicy            completeTurnCriticInputPolicy
	replay                 completeTurnCriticInputReplay
	languageContextArg     []map[string]any

	// From readTurn.
	languageContext        map[string]any
	systemPrompt           string
	promptSource           string
	criticUserInput        string
	criticAssistantContent string
	criticInputMode        string
	criticUserInputState   string

	// From prepareInput.
	criticContextMessages          []map[string]any
	criticArchiveLedgerPromptInput map[string]any
	contextSelectionTrace          map[string]any
	criticArchiveLedgerTrace       map[string]any
	activeWorldRuleTrace           map[string]any
	snapshotTrace                  map[string]any

	// From buildPrompt.
	userPrompt       string
	inputBudgetTrace map[string]any
	callLedger       map[string]any

	// From askCritic.
	providerResponse  map[string]any
	outputObservation map[string]any
	upstream          map[string]any
	upstreamStatus    int
	content           string

	// From readAnswer.
	parsed                    map[string]any
	schemaQuarantineTrace     map[string]any
	quarantineTrace           map[string]any
	interactionAdmissionTrace map[string]any
}

// readTurn takes the texts of the turn.
func (run *criticRun) readTurn() (failure map[string]any, err error) {
	if len(run.languageContextArg) > 0 {
		run.languageContext = normalizeCompleteTurnLanguageContext(run.languageContextArg[0])
	}
	run.systemPrompt, run.promptSource = readCriticSystemPrompt(run.s.Cfg.PromptDir)
	sanitizedUserInput := ""
	sanitizedAssistantContent := ""
	if run.canonicalChatLogs {
		sanitizedUserInput = sanitizeCriticStorageText(run.userInput)
		sanitizedAssistantContent = sanitizeCriticStorageText(run.assistantContent)
	} else {
		sanitizedUserInput = sanitizeTextForCriticInput(run.userInput)
		sanitizedAssistantContent = sanitizeTextForCriticInput(run.assistantContent)
	}
	run.criticUserInput = boundCompleteTurnCriticInput(sanitizedUserInput, 0)
	run.criticAssistantContent = boundCompleteTurnCriticInput(sanitizedAssistantContent, 0)
	run.criticInputMode = "paired"
	run.criticUserInputState = "observed"
	if strings.TrimSpace(run.criticUserInput) == "" && strings.TrimSpace(run.criticAssistantContent) != "" {
		run.criticInputMode = "assistant_only"
		run.criticUserInputState = "missing"
	}
	if strings.TrimSpace(run.criticUserInput+"\n"+run.criticAssistantContent) == "" {
		err := newCriticPipelineError("CRITIC_INPUT_EMPTY", "input", false, 0, errors.New("critic_input_empty_after_sanitize"))
		trace := criticFailureTrace(run.promptSource, run.cfg, 0, err, "")
		trace["source_aware_ingest_guard"] = !run.canonicalChatLogs
		trace["canonical_chat_logs"] = run.canonicalChatLogs
		return trace, err
	}
	return nil, nil
}

// prepareInput gathers the context, or takes the stored one of an earlier try.
func (run *criticRun) prepareInput() (failure map[string]any, err error) {
	run.criticContextMessages = []map[string]any{}
	run.criticArchiveLedgerPromptInput = nil
	run.contextSelectionTrace = map[string]any{}
	run.criticArchiveLedgerTrace = map[string]any{}
	run.activeWorldRuleTrace = map[string]any{}
	run.snapshotTrace = map[string]any{"status": "not_required"}
	if run.replay.Required {
		return run.replayInput()
	}
	run.gatherInput()
	return nil, nil
}

// replayInput takes the input an earlier try stored.
func (run *criticRun) replayInput() (failure map[string]any, err error) {
	snapshot, snapshotHash, err := decodeCompleteTurnCriticInputSnapshot(run.replay, run.sid, run.turnIndex, run.criticUserInput, run.criticAssistantContent)
	if err != nil {
		snapshotErr := newCriticPipelineError("CRITIC_INPUT_SNAPSHOT_INVALID", "input_snapshot", false, 0, err)
		trace := criticFailureTrace(run.promptSource, run.cfg, 0, snapshotErr, "")
		trace["input_snapshot"] = map[string]any{"status": "invalid", "source_revision": run.replay.SourceRevision}
		return trace, snapshotErr
	}
	currentSystemPromptHash := criticSystemPromptHash(run.systemPrompt)
	if snapshot.PipelineVersion != completeTurnCriticPipelineVersion ||
		snapshot.SystemPromptSHA256 != currentSystemPromptHash {
		snapshotErr := newCriticPipelineError(
			"CRITIC_INPUT_SNAPSHOT_INVALID",
			"input_snapshot",
			false,
			0,
			errors.New("critic_input_snapshot_prompt_contract_mismatch"),
		)
		trace := criticFailureTrace(run.promptSource, run.cfg, 0, snapshotErr, "")
		trace["input_snapshot"] = map[string]any{
			"status":           "invalid",
			"source_revision":  run.replay.SourceRevision,
			"pipeline_version": snapshot.PipelineVersion,
		}
		return trace, snapshotErr
	}
	run.criticUserInput = snapshot.UserInput
	run.criticAssistantContent = snapshot.AssistantContent
	run.criticContextMessages = snapshot.ContextMessages
	run.languageContext = completeTurnCriticLanguageContextFromAssistantOutput(snapshot.LanguageContext, run.criticAssistantContent)
	run.criticArchiveLedgerPromptInput = cloneMapAny(snapshot.ArchiveLedger)
	if run.criticArchiveLedgerPromptInput != nil {
		ledgerLanguage := cloneMapAny(mapFromAny(run.criticArchiveLedgerPromptInput["language"]))
		if ledgerLanguage == nil {
			ledgerLanguage = map[string]any{}
		}
		ledgerLanguage["assistant_final_language"] = extractionStringFromAny(run.languageContext["session_output_language"])
		ledgerLanguage["source"] = "request_assistant_final_language"
		ledgerLanguage["override_applied"] = false
		run.criticArchiveLedgerPromptInput["language"] = ledgerLanguage
	}
	run.inputPolicy = snapshot.InputPolicy
	run.contextSelectionTrace = map[string]any{
		"mode":                  "durable_critic_input_snapshot",
		"snapshot_contract":     snapshot.ContractVersion,
		"context_message_count": len(run.criticContextMessages),
	}
	run.criticArchiveLedgerTrace = map[string]any{
		"status":              "snapshot_replay",
		"selected_item_count": len(sliceFromAny(mapFromAny(run.criticArchiveLedgerPromptInput)["items"])),
	}
	run.activeWorldRuleTrace = map[string]any{
		"status":         "snapshot_replay",
		"selected_count": len(snapshot.ActiveWorldRules),
	}
	run.snapshotTrace = map[string]any{
		"status":            "replayed",
		"contract_version":  snapshot.ContractVersion,
		"source_revision":   snapshot.SourceRevision,
		"snapshot_hash":     snapshotHash,
		"prompt_hash_match": true,
	}
	return nil, nil
}

// gatherInput collects context, ledger, names and world rules, and stores them
// for a later try.
func (run *criticRun) gatherInput() {
	run.languageContext = completeTurnCriticLanguageContextFromAssistantOutput(run.languageContext, run.criticAssistantContent)
	run.criticContextMessages = sanitizeContextMessagesForCriticInput(run.contextMessages)
	run.contextSelectionTrace = map[string]any{"mode": "host_context", "host_messages_used": len(run.criticContextMessages)}
	relevantMemoryContext := []map[string]any{}
	if run.canonicalChatLogs {
		run.criticContextMessages, relevantMemoryContext, run.contextSelectionTrace = run.s.buildCompleteTurnCriticCanonicalContext(run.ctx, run.sid, run.turnIndex, run.criticUserInput+"\n"+run.criticAssistantContent, len(run.criticContextMessages))
	}
	run.criticArchiveLedgerPromptInput, run.criticArchiveLedgerTrace = run.s.buildCompleteTurnCriticArchiveLedgerInput(run.ctx, run.sid, run.turnIndex, run.criticAssistantContent, extractionStringFromAny(run.languageContext["session_output_language"]))
	nameQuery := run.criticUserInput + "\n" + run.criticAssistantContent
	for index, message := range run.criticContextMessages {
		if stringFromMap(message, "source") == "previous_canonical_turn" ||
			(!run.canonicalChatLogs && index >= len(run.criticContextMessages)-2) {
			nameQuery += "\n" + stringFromMap(message, "content")
		}
	}
	characterNames, nameTrace := run.s.buildCompleteTurnCriticCharacterNames(run.ctx, run.sid, run.turnIndex, nameQuery)
	run.criticArchiveLedgerTrace["character_names"] = nameTrace
	if len(characterNames) > 0 {
		if run.criticArchiveLedgerPromptInput == nil {
			run.criticArchiveLedgerPromptInput = map[string]any{"language": map[string]any{
				"assistant_final_language": extractionStringFromAny(run.languageContext["session_output_language"]),
				"source":                   "request_assistant_final_language", "override_applied": false,
			}}
		}
		run.criticArchiveLedgerPromptInput["character_names"] = characterNames
	}
	if bodyContext := run.s.bodyTrackingCriticContext(run.ctx, run.sid); len(bodyContext) > 0 {
		if run.criticArchiveLedgerPromptInput == nil {
			run.criticArchiveLedgerPromptInput = map[string]any{}
		}
		run.criticArchiveLedgerPromptInput["body_tracking"] = bodyContext
	}
	activeWorldRules, activeTrace := run.s.buildCompleteTurnActiveWorldRuleInput(run.ctx, run.sid)
	run.activeWorldRuleTrace = activeTrace
	if run.canonicalChatLogs {
		activeWorldRules = run.fitContext(relevantMemoryContext, activeWorldRules)
	} else {
		run.addHostContext(nameQuery, characterNames, relevantMemoryContext, activeWorldRules)
	}
	if strings.TrimSpace(run.replay.SourceRevision) != "" {
		run.storeInput(activeWorldRules)
	}
}

// fitContext keeps what fits into the budget and returns the rules that did.
func (run *criticRun) fitContext(relevantMemoryContext, activeWorldRules []map[string]any) []map[string]any {
	var auxiliaryTrace map[string]any
	run.criticContextMessages, run.criticArchiveLedgerPromptInput, auxiliaryTrace = applyCompleteTurnCriticAuxiliaryBudget(
		run.criticContextMessages,
		relevantMemoryContext,
		run.criticArchiveLedgerPromptInput,
		activeWorldRules,
		run.criticUserInput+"\n"+run.criticAssistantContent,
		run.inputPolicy,
	)
	run.contextSelectionTrace["auxiliary_input"] = auxiliaryTrace
	run.criticArchiveLedgerTrace["selected_item_count"] = len(sliceFromAny(mapFromAny(run.criticArchiveLedgerPromptInput)["items"]))
	selectedActiveWorldRules := []map[string]any{}
	for _, raw := range sliceFromAny(mapFromAny(run.criticArchiveLedgerPromptInput)["active_world_rules"]) {
		if item := mapFromAny(raw); len(item) > 0 {
			selectedActiveWorldRules = append(selectedActiveWorldRules, item)
		}
	}
	run.activeWorldRuleTrace["selected_count"] = len(selectedActiveWorldRules)
	return selectedActiveWorldRules
}

// addHostContext adds the names that fit, and all memories and rules.
func (run *criticRun) addHostContext(nameQuery string, characterNames []any, relevantMemoryContext, activeWorldRules []map[string]any) {
	// Host-context callers retain their existing context policy. The new
	// name support still uses the same whole-item auxiliary budget owner.
	if len(characterNames) > 0 {
		_, nameLedger, nameSelection := applyCompleteTurnCriticAuxiliaryBudget(nil, nil,
			map[string]any{"character_names": characterNames, "language": run.criticArchiveLedgerPromptInput["language"]},
			nil, nameQuery, run.inputPolicy)
		delete(run.criticArchiveLedgerPromptInput, "character_names")
		if selectedNames := sliceFromAny(nameLedger["character_names"]); len(selectedNames) > 0 {
			run.criticArchiveLedgerPromptInput["character_names"] = selectedNames
		}
		run.criticArchiveLedgerTrace["character_name_selection"] = nameSelection
	}
	if len(relevantMemoryContext) > 0 {
		if run.criticArchiveLedgerPromptInput == nil {
			run.criticArchiveLedgerPromptInput = map[string]any{}
		}
		run.criticArchiveLedgerPromptInput["relevant_turn_memories"] = relevantMemoryContext
	}
	if len(activeWorldRules) > 0 {
		if run.criticArchiveLedgerPromptInput == nil {
			run.criticArchiveLedgerPromptInput = map[string]any{}
		}
		run.criticArchiveLedgerPromptInput["active_world_rules"] = activeWorldRules
	}
}

// storeInput keeps the input, so that a later try reads the same.
func (run *criticRun) storeInput(activeWorldRules []map[string]any) {
	snapshotHash, err := run.s.persistCompleteTurnCriticInputSnapshot(run.ctx, completeTurnCriticInputSnapshot{
		ContractVersion:    completeTurnCriticInputSnapshotContract,
		SourceRevision:     strings.TrimSpace(run.replay.SourceRevision),
		ChatSessionID:      strings.TrimSpace(run.sid),
		TurnIndex:          run.turnIndex,
		UserInput:          run.criticUserInput,
		AssistantContent:   run.criticAssistantContent,
		ContextMessages:    run.criticContextMessages,
		ArchiveLedger:      run.criticArchiveLedgerPromptInput,
		ActiveWorldRules:   activeWorldRules,
		LanguageContext:    run.languageContext,
		InputPolicy:        run.inputPolicy,
		PipelineVersion:    completeTurnCriticPipelineVersion,
		SystemPromptSHA256: criticSystemPromptHash(run.systemPrompt),
	})
	if err != nil {
		run.snapshotTrace = map[string]any{
			"status":          "persist_failed",
			"source_revision": run.replay.SourceRevision,
			"reason":          "critic_input_snapshot_persist_failed",
		}
	} else {
		run.snapshotTrace = map[string]any{
			"status":           "persisted",
			"contract_version": completeTurnCriticInputSnapshotContract,
			"source_revision":  run.replay.SourceRevision,
			"snapshot_hash":    snapshotHash,
		}
	}
}

// buildPrompt writes the prompt and measures it.
func (run *criticRun) buildPrompt() (failure map[string]any, err error) {
	// A deferred first call still needs its original input for the recovery
	// worker. Preparing/persisting that input does not require provider settings.
	if !run.cfg.hasConfig() {
		err := newCriticPipelineError("CRITIC_CONFIG_MISSING", "configuration", false, 0, errors.New("critic_config_missing"))
		trace := criticFailureTrace(run.promptSource, run.cfg, 0, err, "")
		trace["input_snapshot"] = run.snapshotTrace
		return trace, err
	}
	run.userPrompt = buildCompleteTurnCriticPromptWithLanguageContext(run.sid, run.turnIndex, run.criticUserInput, run.criticAssistantContent, run.criticContextMessages, run.outputLanguageOverride, run.languageContext, run.criticArchiveLedgerPromptInput)
	contextMessagesJSON, _ := json.Marshal(run.criticContextMessages)
	archiveLedgerJSON, _ := json.Marshal(run.criticArchiveLedgerPromptInput)
	languageContextJSON, _ := json.Marshal(normalizeCompleteTurnLanguageContext(run.languageContext))
	run.inputBudgetTrace = map[string]any{
		"contract_version":             completeTurnCriticInputBudgetObservationContract,
		"input_mode":                   run.criticInputMode,
		"user_input_state":             run.criticUserInputState,
		"user_input_chars":             len([]rune(run.criticUserInput)),
		"assistant_content_chars":      len([]rune(run.criticAssistantContent)),
		"current_turn_chars":           len([]rune(run.criticUserInput)) + len([]rune(run.criticAssistantContent)),
		"current_turn_bounded":         false,
		"current_turn_content_changed": false,
		"context_messages_chars":       len([]rune(string(contextMessagesJSON))),
		"archive_ledger_chars":         len([]rune(string(archiveLedgerJSON))),
		"system_prompt_chars":          len([]rune(run.systemPrompt)),
		"user_prompt_chars":            len([]rune(run.userPrompt)),
		"final_prompt_chars":           len([]rune(run.systemPrompt)) + len([]rune(run.userPrompt)),
	}
	run.callLedger = newProviderCallBudgetLedger("critic", run.systemPrompt, run.userPrompt, providerCallBudgetComponents{
		CurrentTurnChars:                      len([]rune(run.criticUserInput)) + len([]rune(run.criticAssistantContent)),
		AuxiliaryMemoryChars:                  providerCallJSONComponentChars(run.criticContextMessages) + providerCallJSONComponentChars(run.criticArchiveLedgerPromptInput),
		OriginalWorkReferenceStatus:           "not_in_call_contract",
		LorebookReferenceStatus:               "not_in_call_contract",
		LanguageContextChars:                  len([]rune(string(languageContextJSON))),
		JSONSchemaOutputRequirementAccounting: "embedded_in_system_prompt_not_separable",
	})
	return nil, nil
}

// attachInputBudgetTrace adds what was sent and received to a trace.
//

func (run *criticRun) attachInputBudgetTrace(trace map[string]any) map[string]any {
	if trace == nil {
		trace = map[string]any{}
	}
	trace["input_budget"] = run.inputBudgetTrace
	trace["provider_call_budget_ledger"] = run.callLedger
	trace["context_selection"] = run.contextSelectionTrace
	trace["critic_archive_ledger"] = run.criticArchiveLedgerTrace
	trace["active_world_rule_contract"] = run.activeWorldRuleTrace
	trace["input_snapshot"] = run.snapshotTrace
	if len(run.providerResponse) > 0 {
		trace["provider_response"] = run.providerResponse
	}
	if len(run.outputObservation) > 0 {
		trace["output_observation"] = run.outputObservation
	}
	return trace
}

// askCritic sends the prompt.
func (run *criticRun) askCritic() (failure map[string]any, err error) {
	run.providerResponse = map[string]any{}
	run.outputObservation = map[string]any{}

	maxTokens := run.cfg.MaxTokens
	if maxTokens <= 0 {
		maxTokens = completeTurnExtractionConfigFromMeta(nil).Critic.MaxTokens
	}
	maxCompletionTokens := run.cfg.MaxCompletionTokens
	if maxCompletionTokens <= 0 {
		maxCompletionTokens = maxTokens
	}
	run.callLedger["requested_max_tokens"] = maxTokens
	run.callLedger["requested_max_completion_tokens"] = maxCompletionTokens
	temp := run.cfg.Temperature
	req := dto.ProxyPluginMainRequest{
		APIKey:              &run.cfg.APIKey,
		Endpoint:            &run.cfg.Endpoint,
		Model:               &run.cfg.Model,
		Provider:            &run.cfg.Provider,
		Messages:            []any{map[string]any{"role": "system", "content": run.systemPrompt}, map[string]any{"role": "user", "content": run.userPrompt}},
		MaxTokens:           &maxTokens,
		MaxCompletionTokens: &maxCompletionTokens,
		Temperature:         &temp,
		TimeoutMs:           &run.cfg.TimeoutMs,
	}
	applyProxyReasoningFromLLMConfig(&req, run.cfg)
	applyProxyOverridesFromLLMConfig(&req, run.cfg)
	jsonPolicy := proxyRequestPolicy{JSONResponse: true, Purpose: "complete_turn_critic", SessionID: run.sid, Backup: run.s.backupLLMFor(backupRoleCritic)}

	run.upstream, run.upstreamStatus, err = performProxyPluginMainWithRetryBudgetAndPolicy(run.ctx, req, nil, jsonPolicy)
	run.providerResponse = mapFromAny(run.upstream[proxyResponseMetadataKey])
	if err != nil {
		providerErr := classifyCriticProviderError(err, run.upstreamStatus)
		observeProviderCallBudgetResult(run.callLedger, run.providerResponse, run.upstreamStatus, "failed", providerErr.Stage)
		run.callLedger["failure_code"] = providerErr.Code
		firstFailureTrace := criticFailureTrace(run.promptSource, run.cfg, run.upstreamStatus, providerErr, "")
		if requestOverrides := mapFromAny(run.upstream["_proxy_request_overrides"]); len(requestOverrides) > 0 {
			firstFailureTrace["request_overrides"] = requestOverrides
		}
		return run.attachInputBudgetTrace(firstFailureTrace), providerErr
	}
	run.content = chatCompletionText(run.upstream)
	run.outputObservation = map[string]any{
		"contract_version": "critic_output_observation.v1",
		"response_bytes":   len([]byte(run.content)),
		"response_chars":   len([]rune(run.content)),
	}
	if strings.TrimSpace(run.content) == "" {
		emptyErr := newCriticPipelineError("CRITIC_EMPTY_RESPONSE", "provider_response", true, run.upstreamStatus, errors.New("critic provider returned no assistant content"))
		observeProviderCallBudgetResult(run.callLedger, run.providerResponse, run.upstreamStatus, "failed", "provider_response")
		run.callLedger["failure_code"] = emptyErr.Code
		trace := criticFailureTrace(run.promptSource, run.cfg, run.upstreamStatus, emptyErr, "")
		if requestOverrides := mapFromAny(run.upstream["_proxy_request_overrides"]); len(requestOverrides) > 0 {
			trace["request_overrides"] = requestOverrides
		}
		return run.attachInputBudgetTrace(trace), emptyErr
	}
	return nil, nil
}

// readAnswer parses the answer and drops what is not allowed.
func (run *criticRun) readAnswer() (failure map[string]any, err error) {
	run.parsed, err = parseJSONFromLLMContent(run.content)
	if err != nil {
		code := "CRITIC_JSON_PARSE_FAILED"
		if strings.Contains(err.Error(), "critic_json_missing") {
			code = "CRITIC_JSON_MISSING"
		} else if strings.Contains(err.Error(), "critic_json_incomplete") && stringFromMap(run.providerResponse, "termination_kind") == "length" {
			code = "CRITIC_JSON_TRUNCATED"
		}
		parseErr := newCriticPipelineError(code, "json_parse", true, run.upstreamStatus, err)
		observeProviderCallBudgetResult(run.callLedger, run.providerResponse, run.upstreamStatus, "failed", "json_parse")
		run.callLedger["failure_code"] = code
		parseTrace := criticFailureTrace(run.promptSource, run.cfg, run.upstreamStatus, parseErr, run.content)
		if requestOverrides := mapFromAny(run.upstream["_proxy_request_overrides"]); len(requestOverrides) > 0 {
			parseTrace["request_overrides"] = requestOverrides
		}
		return run.attachInputBudgetTrace(parseTrace), parseErr
	}
	wireFieldCount := len(run.parsed)
	wireItemCount := 0
	for _, value := range run.parsed {
		switch typed := value.(type) {
		case []any:
			wireItemCount += len(typed)
		case map[string]any:
			wireItemCount++
		}
	}
	run.outputObservation["wire_field_count"] = wireFieldCount
	run.outputObservation["wire_item_count"] = wireItemCount
	run.parsed, run.schemaQuarantineTrace, err = validateCriticExtractionSchema(run.parsed)
	if err != nil {
		schemaErr := newCriticPipelineError("CRITIC_SCHEMA_INVALID", "schema_validation", true, run.upstreamStatus, err)
		observeProviderCallBudgetResult(run.callLedger, run.providerResponse, run.upstreamStatus, "failed", "schema_validation")
		run.callLedger["failure_code"] = schemaErr.Code
		schemaTrace := criticFailureTrace(run.promptSource, run.cfg, run.upstreamStatus, schemaErr, run.content)
		if len(run.schemaQuarantineTrace) > 0 {
			schemaTrace["schema_quarantine"] = run.schemaQuarantineTrace
		}
		if requestOverrides := mapFromAny(run.upstream["_proxy_request_overrides"]); len(requestOverrides) > 0 {
			schemaTrace["request_overrides"] = requestOverrides
		}
		return run.attachInputBudgetTrace(schemaTrace), schemaErr
	}
	run.outputObservation["canonical_field_count"] = len(run.parsed)
	if len(run.schemaQuarantineTrace) > 0 {
		run.outputObservation["quarantined_field_count"] = intFromAny(run.schemaQuarantineTrace["dropped_field_count"], 0)
		run.outputObservation["quarantined_item_count"] = intFromAny(run.schemaQuarantineTrace["dropped_item_count"], 0)
	} else {
		run.outputObservation["quarantined_field_count"] = 0
		run.outputObservation["quarantined_item_count"] = 0
	}
	run.parsed, run.quarantineTrace = quarantineCriticProtectedCandidates(run.parsed, run.criticUserInput, run.criticAssistantContent)
	trustedRPIdentities := run.s.resolveTrustedRPCharacterIdentities(run.ctx, run.sid, run.parsed)
	run.parsed, run.interactionAdmissionTrace = admitCriticInteractionLanesWithTrustedIdentities(run.parsed, run.criticUserInput, run.criticAssistantContent, trustedRPIdentities)
	return nil, nil
}

// finish describes the call and normalizes the result.
func (run *criticRun) finish() (map[string]any, map[string]any, error) {
	observeProviderCallBudgetResult(run.callLedger, run.providerResponse, run.upstreamStatus, "succeeded", "")
	trace := map[string]any{
		"prompt_source":               run.promptSource,
		"model":                       extractionFirstNonEmpty(extractionStringFromAny(run.upstream["model"]), run.cfg.Model),
		"provider":                    strings.TrimSpace(run.cfg.Provider),
		"http_status":                 run.upstreamStatus,
		"usage":                       run.upstream["usage"],
		"input_budget":                run.inputBudgetTrace,
		"provider_call_budget_ledger": run.callLedger,
		"pipeline": map[string]any{
			"policy_version": completeTurnCriticPipelineVersion,
			"stages": map[string]any{
				"evidence_extractor": map[string]any{
					"status": "ok",
					"owner":  "complete_turn.configured_critic_extract",
				},
				"deterministic_reducer": map[string]any{
					"status": "ok",
					"owner":  "complete_turn.normalizeCriticExtraction",
				},
				"focused_recall_enricher": map[string]any{
					"status": "ok",
					"owner":  "complete_turn.enrichNormalizedCriticExtractionForFocusedRecall",
				},
				"summary_compactor_background": map[string]any{
					"status": "handoff",
					"owner":  "complete_turn.maintenance_handoff",
				},
			},
		},
	}
	if len(run.providerResponse) > 0 {
		trace["provider_response"] = run.providerResponse
	}
	trace["output_observation"] = run.outputObservation
	if len(run.schemaQuarantineTrace) > 0 {
		trace["schema_quarantine"] = run.schemaQuarantineTrace
	}
	if len(run.quarantineTrace) > 0 {
		trace["protected_candidate_quarantine"] = run.quarantineTrace
	}
	if len(run.interactionAdmissionTrace) > 0 {
		trace["interaction_admission"] = run.interactionAdmissionTrace
	}
	if requestOverrides := mapFromAny(run.upstream["_proxy_request_overrides"]); len(requestOverrides) > 0 {
		trace["request_overrides"] = requestOverrides
	}
	trace["critic_archive_ledger"] = run.criticArchiveLedgerTrace
	trace["input_mode"] = run.criticInputMode
	trace["user_input_state"] = run.criticUserInputState
	trace["context_selection"] = run.contextSelectionTrace
	trace["active_world_rule_contract"] = run.activeWorldRuleTrace
	trace["input_snapshot"] = run.snapshotTrace
	if len(run.languageContext) > 0 {
		trace["language_context"] = run.languageContext
		trace["memory_write_contract"] = completeTurnMemoryWriteContract(run.languageContext)
	}
	normalized := normalizeCriticExtraction(run.parsed)
	normalized["input_mode"] = run.criticInputMode
	normalized["user_input_state"] = run.criticUserInputState
	worldRuleCount := len(worldRuleItemsForSave(normalized))
	if worldRuleCount > 0 {
		trace["world_rule_audit"] = map[string]any{
			"status":           "ok",
			"reason":           "single_critic_call_extracted_world_rules",
			"llm_call_attempt": false,
			"world_rule_count": worldRuleCount,
		}
	} else if run.cfg.ForceWorldRuleAudit || shouldRunFocusedWorldRuleAudit(normalized) {
		trace["world_rule_audit"] = map[string]any{
			"status":           "incomplete",
			"reason":           "single_critic_call_returned_no_world_rules",
			"llm_call_attempt": false,
			"world_rule_count": 0,
		}
	} else {
		trace["world_rule_audit"] = map[string]any{
			"status":           "skipped",
			"reason":           "single_critic_call_found_no_durable_world_rule",
			"llm_call_attempt": false,
			"world_rule_count": 0,
		}
	}
	normalized = enrichNormalizedCriticExtractionForFocusedRecall(normalized, run.criticUserInput, run.criticAssistantContent, run.turnIndex)
	normalized = applyLanguageMemoryWriteContract(normalized, run.languageContext)
	return normalized, trace, nil
}

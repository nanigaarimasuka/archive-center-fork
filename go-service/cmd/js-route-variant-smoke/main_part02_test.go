package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/config"
)

func TestArchiveCenterJSSameTurnOverlayDoesNotPersistSupervisorProposals(t *testing.T) {
	src := readArchiveCenterJS(t)
	required := []string{}
	for _, needle := range required {
		if !strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js missing same-turn sync isolation marker %q", needle)
		}
	}
	if strings.Contains(src, "sourceAcceptanceActiveChatQueueDrain") {
		t.Fatal("native afterRequest confirmation must persist from the confirmed RisuAI chat, not retry the premature queue item")
	}
	for _, officialAPI := range []string{"getCurrentCharacterIndex", "getCurrentChatIndex", "getChatFromIndex"} {
		if !strings.Contains(src, `typeof R.`+officialAPI+` === "function"`) {
			t.Fatalf("active-chat confirmation must require official RisuAI API %s", officialAPI)
		}
	}
	for _, forbidden := range []string{
		"async function postStorylineSync(",
		"async function postWorldRulesSync(",
		`bridgeFetch("/storylines/sync"`,
		`bridgeFetch("/world-rules/sync"`,
		`postStorylineSync(supervisorResult, chatSessionId, predictedTurnIndex, "apply").catch`,
		"postWorldRulesSync(supervisorResult, chatSessionId, predictedTurnIndex).catch",
	} {
		if strings.Contains(src, forbidden) {
			t.Fatalf("Archive Center.js still persists supervisor proposal through %q", forbidden)
		}
	}
}

func TestArchiveCenterJSPromptEnglishOnlyBoundaryMarkers(t *testing.T) {
	src := readArchiveCenterJS(t)
	forbidden := []string{
		"function tp(",
		"tp(",
		"promptLanguage",
		"settings.label.promptLanguage",
		"settings.desc.promptLanguage",
		`"prompt.`,
	}
	for _, needle := range forbidden {
		if strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js should not contain F-3 retired prompt-language marker %q", needle)
		}
	}

	root := filepath.Join(archiveCenterRoot(t), "prompts")
	for _, dir := range []string{"ko", "ja", "en"} {
		if _, err := os.Stat(filepath.Join(root, dir)); !os.IsNotExist(err) {
			t.Fatalf("prompt language dir %q should not exist under root prompts", dir)
		}
	}
	for _, name := range []string{"supervisor_system.txt", "critic_system.txt"} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Fatalf("root prompt file %q missing: %v", name, err)
		}
	}
}

func TestArchiveCenterJSSeq04SessionTurnTransitionProof(t *testing.T) {
	src := readArchiveCenterJS(t)
	required := []string{
		"const _sessionTurnIndices = new Map()",
		"const SESSION_TURN_MAP_MAX = 50",
		"function getSessionTurnIndex(sessionId)",
		"function setSessionTurnIndex(sessionId, idx)",
		"const idx = Math.max(loadTurnCounter(sessionId), getSessionTurnIndex(sessionId), 0) + 1",
	}
	for _, needle := range required {
		if !strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js missing SEQ-04 session turn marker %q", needle)
		}
	}

	stored := map[string]int{}
	tracked := map[string]int{}
	next := func(sessionID string) int {
		max := stored[sessionID]
		if tracked[sessionID] > max {
			max = tracked[sessionID]
		}
		idx := max + 1
		stored[sessionID] = idx
		return idx
	}
	track := func(sessionID string, idx int) {
		tracked[sessionID] = idx
	}

	track("char_1_cid_A", 15)
	if got := next("char_2_cid_B"); got != 1 {
		t.Fatalf("new session B next turn = %d, want 1", got)
	}
	track("char_2_cid_B", 1)
	if got := next("char_1_cid_A"); got != 16 {
		t.Fatalf("returning session A next turn = %d, want 16", got)
	}
	if got := next("char_2_cid_B"); got != 2 {
		t.Fatalf("session B second turn = %d, want 2", got)
	}
}

func TestArchiveCenterJSFinalPayloadParityMarkers(t *testing.T) {
	src := readArchiveCenterJS(t)
	required := []string{
		"function buildFinalPayloadParityTrace(originalPayload, finalPayload, meta)",
		"function attachFinalPayloadParityTrace(trace, originalPayload, finalPayload, meta)",
		`source: "js_host_adapter"`,
		"finalPayloadParity",
		"payloadMutated",
		"beforeMessageCount",
		"afterMessageCount",
		"finalUserInputPreview",
		"assembledPreview",
		"capturedBeforeRequestReturn",
		"effectiveInputHash",
		"outboundPayloadHash",
		"payloadContentMatch",
		"attachFinalPayloadParityTrace(lastOrchResult && lastOrchResult._trace, payload, outgoingPayload",
		"attachFinalPayloadParityTrace(lastOrchResult && lastOrchResult._trace, payload, payload",
	}
	for _, needle := range required {
		if !strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js missing final payload parity marker %q", needle)
		}
	}
}

func TestArchiveCenterJSBackendOwnsPayloadPlanAndDoesNotReinjectHostRecentChat(t *testing.T) {
	src := readArchiveCenterJS(t)
	for _, needle := range []string{
		"return applyGoPayloadApplicationPlan(payload, orchResult, emptyResult);",
		`plan.owner === "go"`,
		`plan.apply_rule === "apply_exact_text_without_reassembly"`,
		"pre_request_payload_verification_missing_or_mismatch",
	} {
		if !strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js missing backend-owned input/parity marker %q", needle)
		}
	}
	if strings.Contains(src, "injectInputContextBeforeUser") || strings.Contains(src, "[Archive Center — Input Context]") {
		t.Fatal("Archive Center.js still reinjects host recent chat")
	}
}

func TestArchiveCenterJSMemoryDeliveryBudgetsUseSynchronizedSliders(t *testing.T) {
	src := readArchiveCenterJS(t)
	ids := []string{
		"mo-memoryBudgetEventRecent",
		"mo-memoryBudgetCharacterObjective",
		"mo-memoryBudgetSubjectiveRelationship",
		"mo-memoryBudgetWorldState",
		"mo-memoryBudgetUnresolvedGoal",
		"mo-memoryBudgetDirectEvidence",
	}
	for _, id := range ids {
		if !strings.Contains(src, `data-sync-input="`+id+`"`) {
			t.Fatalf("missing synchronized range for %s", id)
		}
	}
	for _, marker := range []string{
		"function syncMemoryDeliveryBudgetControls()",
		`document.querySelectorAll("[data-memory-budget-control]")`,
		`el.disabled = !custom`,
	} {
		if !strings.Contains(src, marker) {
			t.Fatalf("missing memory budget slider mode marker %q", marker)
		}
	}
}

func TestArchiveCenterJSW1FinalPayloadParityRewriteEvidence(t *testing.T) {
	src := readArchiveCenterJS(t)
	required := []string{
		"attachFinalPayloadParityTrace(lastOrchResult && lastOrchResult._trace, payload, outgoingPayload",
		"attachFinalPayloadParityTrace(lastOrchResult && lastOrchResult._trace, payload, payload",
		"payloadMutated",
		"finalUserInputPreview",
		"inputImprovementApplied",
		"rewriteAllowed",
	}
	for _, needle := range required {
		if !strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js missing W-1 final payload parity rewrite marker %q", needle)
		}
	}
}

func TestArchiveCenterJSPrepareTurnInjectionPackMarkers(t *testing.T) {
	src := readArchiveCenterJS(t)
	required := []string{
		"function applyContextInjection(payload, orchResult)",
		"return applyGoPayloadApplicationPlan(payload, orchResult, emptyResult);",
		"function applyGoPayloadApplicationPlan(payload, orchResult, emptyResult)",
		"plan.apply_rule === \"apply_exact_text_without_reassembly\"",
		"injectionTextSource: \"go_payload_application_plan.v1\"",
		"payloadApplicationPlan: result.payload_application_plan",
		"narrative_support_max_chars:",
		"const injectionPack = orchResult && orchResult._injectionPack",
		`response_projection: "prepare_turn.production_compact.v1"`,
		`responseProjection: result.response_projection || ""`,
		`preparedBundle.tracePreview.compact_orchestration`,
		`trace.search = compactSearchResult`,
		`trace.supervisor = compactSupervisorTrace`,
	}
	for _, needle := range required {
		if !strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js missing prepare-turn injection pack marker %q", needle)
		}
	}
	if strings.Contains(src, "await runSupervisor(") {
		t.Fatal("Archive Center.js still performs a separate supervisor call after /prepare-turn")
	}
	for _, forbidden := range []string{"compactMemoryLineage", "compactMemoryCount", "compactSupervisorProposal", "compactSupervisorStatus"} {
		if strings.Contains(src, forbidden) {
			t.Fatalf("Archive Center.js still derives Go-owned compact status/count %q", forbidden)
		}
	}
}

func TestArchiveCenterJSStructuredOutputSanitizeRuntime(t *testing.T) {
	nodePath := strings.TrimSpace(os.Getenv("ARCHIVE_CENTER_NODE_BINARY"))
	if nodePath == "" {
		var err error
		nodePath, err = exec.LookPath("node")
		if err != nil {
			t.Skip("node is required for JS output sanitizer runtime behavior")
		}
	}
	src := readArchiveCenterJS(t)
	names := []string{
		"normalizeReasoningEnvelopeName",
		"isReasoningEnvelopeName",
		"stripHiddenReasoningEnvelopes",
		"sanitizeForCritic",
		"sanitizeNarrativeOutputForDisplay",
	}
	functions := make([]string, 0, len(names))
	for _, name := range names {
		functions = append(functions, extractArchiveCenterJSFunction(t, src, name))
	}
	script := strings.Join(functions, "\n\n") + `
function assertEqual(actual, expected, label) {
  if (actual !== expected) throw new Error(label + ": got=" + JSON.stringify(actual) + " want=" + JSON.stringify(expected));
}
assertEqual(sanitizeNarrativeOutputForDisplay("<analysis>private plan</analysis>Visible narrative."), "Visible narrative.", "closed structured envelope");
assertEqual(sanitizeNarrativeOutputForDisplay("<internal-deliberation>private plan</internal-deliberation>Visible narrative."), "Visible narrative.", "provider-neutral structured envelope");
assertEqual(sanitizeNarrativeOutputForDisplay("<Thoughts\nprivate plan only"), "", "malformed unclosed structured envelope");
assertEqual(sanitizeNarrativeOutputForDisplay("<scene>I need the user to see this ordinary narrative.</scene>"), "<scene>I need the user to see this ordinary narrative.</scene>", "ordinary creator output is not prose-classified");
assertEqual(sanitizeNarrativeOutputForDisplay("I need to decide what happens next in this scene."), "I need to decide what happens next in this scene.", "ordinary prose remains output");
assertEqual(sanitizeForCritic("<reasoning>private</reasoning>Final text"), "Final text", "critic receives the same structured output boundary");
for (const tag of ["inner_monologue", "character_thoughts", "reasons_for_visit", "cotton", "mascot", "filtercomplete_scene"]) {
  const story = "<" + tag + ">The traveler remembered her promise.</" + tag + ">";
  assertEqual(sanitizeNarrativeOutputForDisplay(story), story, "creator tag is not a reasoning substring: " + tag);
  assertEqual(sanitizeForCritic(story), story, "critic preserves creator-tagged narrative: " + tag);
}
for (const tag of ["think", "thinking", "thought", "thoughts", "analysis", "reasoning", "scratchpad", "internal-deliberation", "hidden_reasoning", "private-analysis"]) {
  assertEqual(sanitizeNarrativeOutputForDisplay("<"+tag+">private plan</"+tag+">Visible narrative."), "Visible narrative.", "explicit reasoning envelope: " + tag);
}
`
	cmd := exec.Command(nodePath, "-e", script)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("structured output sanitizer runtime fixture failed: %v\n%s", err, output)
	}
}

func TestArchiveCenterJSRG1jRisuLifecycleOutputBoundaryMarkers(t *testing.T) {
	src := readArchiveCenterJS(t)
	required := []string{
		"function stripHiddenReasoningEnvelopes(text)",
		"function sanitizeForCritic(text)",
		"function sanitizeNarrativeOutputForDisplay(text)",
		`responseReturnContent = typeof displayContent === "string" ? displayContent : content;`,
		`await R.addRisuReplacer("beforeRequest", onBeforeRequest);`,
		`await R.addRisuReplacer("afterRequest", onAfterRequest);`,
		"sanitizeForCritic(rawSeed)",
	}
	for _, needle := range required {
		if !strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js missing RG-1j lifecycle output boundary marker %q", needle)
		}
	}
	for _, forbidden := range []string{
		"function looksLikeHiddenReasoningBody(text)",
		"function looksLikePromptTemplateScaffold(text)",
		"function isPromptTemplateScaffoldLine(line)",
		"function findVisibleOutputBoundaryAfterReasoningPreamble(text)",
		"function isLikelyEffectiveInputScaffoldText(text)",
	} {
		if strings.Contains(src, forbidden) {
			t.Fatalf("Archive Center.js must not classify RisuAI output from creator-specific prose: %q", forbidden)
		}
	}
}

func TestArchiveCenterJSPluginVersionMarkers(t *testing.T) {
	src := readArchiveCenterJS(t)
	// The fork's version is the upstream release it is based on followed by
	// the fork revision (4.9.0.N), the same in the plugin and the backend.
	version := config.Default().BuildVersion
	channel := "stable"
	if strings.Contains(version, "-") {
		channel = "test"
	}
	if !regexp.MustCompile(`^\d+\.\d+\.\d+\.[1-9]\d*$`).MatchString(version) {
		t.Fatalf("backend version %q is not <upstream release>.<fork revision>", version)
	}
	required := []string{
		"//@name Archive Center Fork",
		"//@display-name Archive Center Fork " + version,
		"//@version " + version + "\n",
		`const VERSION = "` + version + `";`,
		`const BUILD_ID = VERSION;`,
		`const BUILD_CHANNEL = "` + channel + `";`,
		`"settings.title": ` + "`Archive Center ${VERSION}`",
		`<h2>Archive Center</h2>`,
		`<span class="mo-hdr-ver">${VERSION}</span>`,
		`bridgeFetch("/update/check", {`,
		"const body = {};",
	}
	for _, needle := range required {
		if !strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js missing plugin version marker %q", needle)
		}
	}
	for _, staleClientVersion := range []string{
		`params.set("current_version", VERSION)`,
		`const body = { current_version: VERSION }`,
	} {
		if strings.Contains(src, staleClientVersion) {
			t.Fatalf("Archive Center.js must not override backend update version with %q", staleClientVersion)
		}
	}
}

func TestArchiveCenterJSRenderRegression47Markers(t *testing.T) {
	src := readArchiveCenterJS(t)
	required := []string{
		"function renderTurnTraceRows()",
		"function renderInputTransparencySection()",
		"function renderExplorerDirectEvidence()",
		"function renderExplorerEntities()",
		"function renderExplorerWorldGraph()",
		"function renderTimelinePanel()",
		"function renderPromptEditorSection()",
		"async function renderSettingsPanel(options)",
		`renderItBlockRaw("3.5. Hybrid Retrieval Inspection"`,
		`renderItBlockRaw("7.5. Protection Patterns"`,
		`renderItBlockRaw("8. Context Injection (`,
	}
	for _, needle := range required {
		if !strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js missing render regression marker %q", needle)
		}
	}
}

func TestArchiveCenterJSSeq08P703UIDetailModeMarkers(t *testing.T) {
	src := readArchiveCenterJS(t)
	required := []string{
		`const UI_DETAIL_MODE_OPTIONS = Object.freeze(["full", "reduced_info", "status_only"])`,
		`uiDetailMode: "full"`,
		`"settings.uiDetailMode.reduced_info"`,
		`"settings.uiDetailMode.status_only"`,
		`const detailMode = sanitizeEnumValue(settings.uiDetailMode, DEFAULT_SETTINGS.uiDetailMode, UI_DETAIL_MODE_OPTIONS)`,
		`<select id="mo-uiDetailMode">`,
		`<option value="reduced_info"`,
		`<option value="status_only"`,
		`uiDetailMode: $("mo-uiDetailMode").value`,
		`$("mo-uiDetailMode").value = settings.uiDetailMode || "full"`,
	}
	for _, needle := range required {
		if !strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js missing SEQ-08-P703 UI detail mode marker %q", needle)
		}
	}
}

func TestArchiveCenterJSTurnWorkflowHUDSettingMarkers(t *testing.T) {
	src := readArchiveCenterJS(t)
	required := []string{
		`turnWorkflowHUDEnabled: true`,
		`merged.turnWorkflowHUDEnabled = merged.turnWorkflowHUDEnabled !== false`,
		`<input type="checkbox" id="mo-turnWorkflowHUDEnabled"`,
		`turnWorkflowHUDEnabled: readChecked("mo-turnWorkflowHUDEnabled", true)`,
		`setCheckedIfPresent("mo-turnWorkflowHUDEnabled", settings.turnWorkflowHUDEnabled !== false)`,
		`if (prevTurnWorkflowHUDEnabled && settings.turnWorkflowHUDEnabled === false)`,
		`function turnWorkflowHUDIsEnabled()`,
		`if (!turnWorkflowHUDIsEnabled())`,
		`function consumeTurnWorkflowHUDNotice(view)`,
		`"turn_hud.stage.publisher_llm": "출판사 LLM 호출"`,
		`"turn_hud.stage.raw_persist": "입력 저장"`,
		`"turn_hud.stage.critic_llm": "평론가 호출"`,
		`"turn_hud.count.knowledge_graph": "관계 지식"`,
		`"turn_hud.count.relationship_state": "관계 상태"`,
		`"explorer.tabs.kg_triples.label": "관계 지식"`,
		`"turn_hud.stage.publisher_llm": "Publisher LLM call"`,
		`"turn_hud.stage.raw_persist": "Saving input"`,
		`"turn_hud.stage.critic_llm": "Critic call"`,
		`"turn_hud.stage.publisher_llm": "Publisher LLM 呼び出し"`,
		`"turn_hud.stage.raw_persist": "入力を保存"`,
		`"turn_hud.stage.critic_llm": "批評家を呼び出し"`,
	}
	for _, needle := range required {
		if !strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js missing turn workflow HUD setting marker %q", needle)
		}
	}
	for _, forbidden := range []string{
		"function showTurnWorkflowHUDOOCRecognition(",
		`kind: "ooc_input_cancelled"`,
		`"turn_hud.count.relationship_knowledge"`,
		"`ooc-observation:${sessionId}:",
		`"turn_hud.stage.publisher_llm": "감독관 LLM 호출"`,
		`"turn_hud.stage.raw_persist": "사용자·Assistant 원문 저장"`,
		`"turn_hud.stage.critic_llm": "평론가 LLM 호출"`,
		`"turn_hud.stage.publisher_llm": "Supervisor LLM call"`,
		`"turn_hud.stage.raw_persist": "Saving user and Assistant source"`,
		`"turn_hud.stage.critic_llm": "Critic LLM call"`,
	} {
		if strings.Contains(src, forbidden) {
			t.Fatalf("Archive Center.js must not fabricate an OOC decision or notice: %q", forbidden)
		}
	}
}

func TestArchiveCenterJSRetiredLocalInitiativePolicyIsAbsent(t *testing.T) {
	src := readArchiveCenterJS(t)
	forbidden := []string{
		`storyNarrativeStance: "balanced"`,
		"merged.storyNarrativeStance = sanitizeEnumValue(",
		"NARRATIVE_STANCE_MODES",
		`<select id="mo-storyNarrativeStance"`,
		`storyNarrativeStance: $("mo-storyNarrativeStance").value`,
		"function buildInitiativeModeSuffix(mode)",
		"function buildInitiativeModeBounds(mode)",
		`narrative_stance: settings.storyNarrativeStance || "balanced"`,
		"extractNarrativeStanceSummary(_narrativeStance)",
		"initiativeSummaryRaw",
		"initiativeSuffixRaw",
		"initiativeBoundsRaw",
		`debugLog("initiative:", _initiativeSummary.mode`,
		"storyInitiativeMode",
	}
	for _, needle := range forbidden {
		if strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js still contains retired local initiative policy %q", needle)
		}
	}
}

func TestArchiveCenterJSContinuityPackLatestEquivalentMarkers(t *testing.T) {
	src := readArchiveCenterJS(t)
	required := []string{
		"async function resolveContinuityTriggerInfo(userInput, messages, chatSessionId, options = {})",
		`"empty_input"`,
		`"manual_resume"`,
		`"idle_reentry"`,
		"if (cont.packUsedAsQuery) contParts.push(\"packQuery",
		"if (cont.packUsedAsWakeUp) contParts.push(\"wakeUp",
		"if (cont.debugForced) contParts.push(\"debugForced\")",
		"[DEBUG] Current Turn Input",
		"[DEBUG] Current Turn Source",
		"const _rawInputBySession = new Map();",
		"async function onInputHook(rawInput)",
		"cacheRawInputForSession(sessionId, rawInput)",
		"function buildPrepareTurnHostObservations(sessionId, requestId, type, rawInputObservation",
		`source_kind: String(sourceKind || "host")`,
		`currentInputDecision.selected_observation_ref`,
		`policy: "go_current_input_decision.v1"`,
		"recoverCurrentUserInputFromActiveChatTail",
		"metaOnlyInput: !!userInputInfo.metaOnly",
		"t('settings.debug.forceIdleBtn')",
		"debugForced: true",
	}
	for _, needle := range required {
		if !strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js missing H-4 continuity marker %q", needle)
		}
	}
}

func TestArchiveCenterJSSeq07PersistentGuidanceMaintenanceMarkers(t *testing.T) {
	src := readArchiveCenterJS(t)
	required := []string{
		"function fireMaintenancePass(turnIdx, chatSessionId, assistantContent, traceRef, recentResponses, supervisorResult)",
		"`/maintenance/enqueue`",
		"shadow_only: true",
		"recent_responses: Array.isArray(recentResponses)",
		"[DEBUG] Guidance Transition (K-4d)",
		"[DEBUG] Auto-advance Hint (L-4b)",
		"continuity_trigger_mode: (continuityInfo && continuityInfo.triggerMode)",
	}
	for _, needle := range required {
		if !strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js missing SEQ-07 persistent guidance/maintenance marker %q", needle)
		}
	}
	if strings.Contains(src, "await fireMaintenancePass(") {
		t.Fatal("maintenance pass must stay fire-and-forget and must not block chat flow")
	}
}

func TestArchiveCenterJSSeq08BackendTurnEngineFailOpenMarkers(t *testing.T) {
	src := readArchiveCenterJS(t)
	required := []string{
		"async function tryPrepareTurn(sessionId, userInput, messages, continuityInfo, type, languageContext, options = {})",
		`bridgeFetch("/prepare-turn"`,
		`return { source: "backend-off", fallback_reason: "backend_off", status: "error" }`,
		`return { source: "backend-error", fallback_reason: "backend_error", status: "error" }`,
		`let currentInputDecision = sourceDecisionResult && sourceDecisionResult.currentInputDecision`,
		`const fullCurrentInputDecision = preparedTurnResult && preparedTurnResult.currentInputDecision`,
		`current_user_input_backend_unavailable`,
		`original_payload_preserved: true`,
		`updateRuntimeState("lastBridgeHealth", "ok"`,
		"async function tryCompleteTurn(turnIdx, userInput, assistantContent, contextMessages, chatSessionId, improvementTrace, prebuiltBody)",
		`bridgeFetchWithRetry("/complete-turn"`,
		"function fireMaintenancePass(turnIdx, chatSessionId, assistantContent, traceRef, recentResponses, supervisorResult)",
		"`/maintenance/enqueue`",
		"ShadowCmp",
		"divergence_injection",
		"default_takeover",
		"packetMode",
		"degraded",
		"fallbackReason",
	}
	for _, needle := range required {
		if !strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js missing SEQ-08 backend turn-engine marker %q", needle)
		}
	}
	for _, forbidden := range []string{
		"trace.autonomyPlan",
		"trace.microBeatProposal",
		"trace.sceneStepProposal",
		"trace.combinedProposal",
	} {
		if strings.Contains(src, forbidden) {
			t.Fatalf("Archive Center.js retains removed story-control trace marker %q", forbidden)
		}
	}
	if strings.Contains(src, "return buildBlockedPayload(payload, backendBlock.userMessage || backendBlock.reason)") {
		t.Fatal("backend-off prepare-turn path must remain fail-open and must not return a blocked payload")
	}
	if strings.Contains(src, "await fireMaintenancePass(") {
		t.Fatal("maintenance pass must stay fire-and-forget and must not block chat flow")
	}
}

func TestArchiveCenterJSOnlyModelTypeEntersPersistence(t *testing.T) {
	src := readArchiveCenterJS(t)
	required := []string{
		"function isNarrativeType(type)",
		"function isSaveType(type)",
		"function isContextInjectionType(type)",
		`return !type || type === "model";`,
		`request_type: String(type || "model")`,
	}
	for _, needle := range required {
		if !strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js missing Gemini AI Studio OtherAx persistence marker %q", needle)
		}
	}
}

func TestArchiveCenterJSModelSourceOwnershipComesFromGo(t *testing.T) {
	src := readArchiveCenterJS(t)
	for _, marker := range []string{
		`let currentInputDecision = sourceDecisionResult && sourceDecisionResult.currentInputDecision`,
		`const fullCurrentInputDecision = preparedTurnResult && preparedTurnResult.currentInputDecision`,
		`allowed: !!currentInputDecision.context_injection_eligible`,
		`policy: "go_current_input_decision.v1"`,
		`hostObservations,`,
		`bootstrapObservation,`,
	} {
		if !strings.Contains(src, marker) {
			t.Fatalf("Archive Center.js missing Go-owned source contract %q", marker)
		}
	}
	for _, obsolete := range []string{
		"function buildMainRequestOwnershipDecision(",
		"function matchAuxiliaryModuleRequestMarker(",
		"function isSubstantiveUserPayloadText(",
		"function refreshMainRequestActiveChatForNewUser(",
	} {
		if strings.Contains(src, obsolete) {
			t.Fatalf("Archive Center.js retains obsolete JavaScript source policy %q", obsolete)
		}
	}
}

func TestArchiveCenterJSPersistenceRequestsDoNotBlindRetry(t *testing.T) {
	src := readArchiveCenterJS(t)
	for _, marker := range []string{
		`bridgeFetchWithRetry("/complete-turn", { method: "POST", body, timeoutMs: 0 }, 1)`,
		`/complete-turn/request-status?idempotency_key=`,
		`idempotency_key: idempotencyKey`,
		`contract_version: "effective_input_observation.v1"`,
		`Number(result.effective_input_saved || 0) > 0`,
	} {
		if !strings.Contains(src, marker) {
			t.Fatalf("Archive Center.js missing persistence idempotency marker %q", marker)
		}
	}
	if strings.Contains(src, `bridgeFetchWithRetry("/effective-inputs"`) {
		t.Fatal("Archive Center.js retains the duplicate effective-input persistence request")
	}
}

func TestBackendOwnedLongOperationsDoNotUsePluginRequestTimeout(t *testing.T) {
	src := readArchiveCenterJS(t)
	cases := []struct {
		functionName string
		pathFragment string
	}{
		{`applyReadySessionMigration`, `/admin/session-migrate`},
		{`referenceLibraryDeleteWork`, `bridgeFetch(path`},
		{`referenceLibraryImportFile`, `/documents`},
		{`referenceLibrarySearchVectors`, `/vector/search`},
		{`referenceCanonPreviewFile`, `/canon-packs/preview/v1`},
		{`referenceCanonInstallFile`, `/canon-packs/install/v1`},
		{`referenceCanonLifecycle`, `/lifecycle/v1`},
		{`referenceDiscoveryRunFromUI`, `/source-discovery/jobs/v1`},
		{`referenceDiscoveryAdmitFromUI`, `/admit/v1`},
		{`applyArchiveCenterUpdate`, `/update/apply`},
		// tryPrepareTurn has short source-only and long full-preparation modes;
		// TestTurnPreparationTransportAndRetryReplay executes both policies.
		{`drainOneFailedQueueItem`, `bridgeFetchWithRetry("/complete-turn"`},
		{`queuePendingCompleteTurnPayload`, `result = await bridgeFetchWithRetry(`},
		{`tryCompleteTurn`, `/complete-turn`},
		{`resetArchiveDatabaseFromDebugUI`, `/admin/database-reset`},
		{`runEpisodeBackfillOnlyForSession`, `/admin/rescan`},
		{`runDerivedArtifactBackfillOnlyForSession`, `/admin/rescan`},
		{`explorerRepairChatLogs`, `/turns/repair-replay`},
		{`importHypaMemory`, `/import/hypamemory`},
		{`explorerRegenerateMemory`, `/explorer/memories/regenerate`},
		{`explorerRegenerateEpisode`, `/episodes/regenerate`},
		{`explorerMergeEpisodes`, `/episodes/merge`},
		{`deleteTimelineSessionFromBackend`, `req_source=timeline_manual_delete`},
		{`runTimelineSessionCopy`, `/sessions/migrate-preview`},
		{`runTimelineSessionMigration`, `/sessions/migrate-preview`},
		{`runTimelineSessionMigrationRollback`, `/sessions/migrate-rollback`},
		{`runTimelineSessionMigrationCleanup`, `/sessions/migrate-cleanup-source`},
		{`loadSubjectiveEntityBundlesForPersonaCapsule`, `/subjective-entity-memories/entities`},
		{`createPersonaCapsuleFromSelectedEntityBundle`, `/subjective-entity-memories/capsule`},
		{`createPersonaCapsuleFromSelectedEntityMemories`, `/subjective-entity-memories/capsule`},
	}
	for _, tc := range cases {
		block := extractArchiveCenterJSAsyncFunction(t, src, tc.functionName)
		pathIndex := strings.Index(block, tc.pathFragment)
		if pathIndex < 0 {
			t.Fatalf("%s missing long-operation path %s", tc.functionName, tc.pathFragment)
		}
		end := pathIndex + 2000
		if end > len(block) {
			end = len(block)
		}
		if !strings.Contains(block[pathIndex:end], `timeoutMs: 0`) {
			t.Fatalf("%s still applies Plugin Timeout to %s", tc.functionName, tc.pathFragment)
		}
	}
	rollback := extractArchiveCenterJSAsyncFunction(t, src, "executeAutoRollback")
	rollbackPath := strings.Index(rollback, "/rollback/")
	if rollbackPath < 0 || !strings.Contains(rollback[rollbackPath:min(len(rollback), rollbackPath+2000)], `timeoutMs: getRequestTimeoutSettingMs()`) {
		t.Fatal("executeAutoRollback must terminate on the configured request deadline so HUD can become retryable")
	}
}

func TestArchiveCenterJSImmediateUpdateUsesOneServerAuthoritativeApplyCall(t *testing.T) {
	src := readArchiveCenterJS(t)
	check := extractArchiveCenterJSAsyncFunction(t, src, "checkArchiveCenterUpdate")
	if strings.Count(check, `bridgeFetch("/update/check"`) != 1 || !strings.Contains(check, `timeoutMs: 0`) {
		t.Fatal("checkArchiveCenterUpdate must allow the backend to finish verified package preflight")
	}
	apply := extractArchiveCenterJSAsyncFunction(t, src, "applyArchiveCenterUpdate")
	if strings.Count(apply, `bridgeFetch("/update/apply"`) != 1 {
		t.Fatal("applyArchiveCenterUpdate must issue exactly one POST /update/apply request")
	}
	for _, forbidden := range []string{"checkArchiveCenterUpdate", "/update/check", "/update/download", "asset_name", "expected_sha256", "current_version", "platform"} {
		if strings.Contains(apply, forbidden) {
			t.Fatalf("applyArchiveCenterUpdate retains client-side update selection %q", forbidden)
		}
	}
	start := strings.Index(src, `const updateDownloadBtn = $("mo-update-download");`)
	if start < 0 {
		t.Fatal("immediate update button binding is missing")
	}
	endOffset := strings.Index(src[start:], "void refreshArchiveCenterUpdateStatus();")
	if endOffset < 0 {
		t.Fatal("update button binding end marker is missing")
	}
	binding := src[start : start+endOffset]
	if strings.Contains(binding, "showConfirmModal") {
		t.Fatal("Update Now still requires a second confirmation click")
	}
	if strings.Count(binding, "applyArchiveCenterUpdate(") != 1 {
		t.Fatal("Update Now click must invoke applyArchiveCenterUpdate exactly once")
	}
}

func TestArchiveCenterJSOutputListenerObservesOnlyBoundedWorldlineFacts(t *testing.T) {
	nodePath := strings.TrimSpace(os.Getenv("ARCHIVE_CENTER_NODE_BINARY"))
	if nodePath == "" {
		var err error
		nodePath, err = exec.LookPath("node")
		if err != nil {
			t.Skip("node is required for output-listener worldline smoke")
		}
	}
	src := readArchiveCenterJS(t)
	for _, required := range []string{
		`addRisuChatListener("output", onRisuOutput, { snapshot: false })`,
		`removeRisuChatListener("output", onRisuOutput)`,
		`_risuHookLifecycle.output = "callback_observed"`,
	} {
		if !strings.Contains(src, required) {
			t.Fatalf("Archive Center.js missing output worldline owner %q", required)
		}
	}
	callback := extractJSFunctionBlockForTest(t, src, "function onRisuOutput(snapshot)")
	for _, forbidden := range []string{
		"runCompleteTurn(",
		`bridgeFetch("/complete-turn"`,
		"sourceAcceptanceFinality",
		"_committedOutputPersistenceBySession",
		"continueAcceptedFinalPersistence(",
		"ensureActiveChatCompletedTurnsBackfilled(",
		"recordRisuHookLifecycle(",
		"updateRuntimeState(",
	} {
		if strings.Contains(callback, forbidden) {
			t.Fatalf("output worldline callback invokes finality/persistence symbol %q", forbidden)
		}
	}
	script := strings.Join([]string{
		extractJSFunctionBlockForTest(t, src, "function buildRisuWorldlineObservationFromMessages(messages, observedAtMs, hostSignalSource)"),
		callback,
	}, "\n") + `
const assert = (condition, message) => { if (!condition) throw new Error(message); };
let routed = [];
let sharedFinalityStatus = "preserved";
let rejectRouting = false;
const _risuHookLifecycle = {output: "registration_requested_unconfirmed"};
function debugLog() {}
function forkOnRisuOutputCommitted() {}
function warnLog() {}
function requestBackendSessionRoutingTurnResolution(sessionId, mode, facts) {
  routed.push({sessionId, mode, facts});
  if (rejectRouting) return Promise.reject(new Error("route failed"));
  return Promise.resolve({canonicalSessionId: sessionId, worldline: {state: "confirmed"}});
}
const malformedOrdinary = onRisuOutput({});
assert(malformedOrdinary === undefined, "ordinary malformed callback must return silently");
const ordinary = onRisuOutput({
  char: {chaId: "stable"}, characterIndex: 3, chatIndex: 4, messageIndex: 0,
  chat: {id: "child", message: [{role: "char", chatId: "ordinary", data: "hello"}]}
});
assert(ordinary === undefined, "output callback must return immediately, not a Promise");
assert(sharedFinalityStatus === "preserved", "ordinary output changed shared finality status");
assert(_risuHookLifecycle.output === "registration_requested_unconfirmed", "ordinary output claimed branch callback evidence");
const incompleteBranch = onRisuOutput({
  characterIndex: -1, chatIndex: -1, messageIndex: -1,
  chat: {id: "", message: [
    {role: "user", chatId: "incomplete-source", data: "source"},
    {role: "comment", disabled: true, data: "{{specialcomment::branchedfrom::parent::Parent::incomplete-source::}}"}
  ]}
});
assert(incompleteBranch === undefined && routed.length === 0, "incomplete branch coordinates must not route");
assert(sharedFinalityStatus === "preserved", "incomplete branch changed shared finality status");
assert(_risuHookLifecycle.output === "callback_observed", "marker-bearing callback evidence was not recorded locally");
const observed = onRisuOutput({
  char: {chaId: "stable"}, characterIndex: 3, chatIndex: 4, messageIndex: 5,
  chat: {id: "child", message: [
    {role: "char", chatId: "ancestor-source", data: "ancestor"},
    {role: "comment", disabled: true, data: "{{specialcomment::branchedfrom::ancestor::Ancestor::ancestor-source::}}"},
    {role: "user", chatId: "middle", data: "middle"},
    {role: "char", chatId: "direct-source", data: "direct"},
    {role: "comment", disabled: true, data: "{{specialcomment::branchedfrom::direct-parent::Name::With::Separators::direct-source::}}"},
    {role: "char", chatId: "tail", data: "tail"}
  ]}
});
assert(observed === undefined, "branch output callback must be non-blocking");
Promise.resolve().then(() => Promise.resolve()).then(() => {
  assert(routed.length === 1, "ordinary output should not route; branch output should route exactly once");
  const route = routed[0];
  assert(route.sessionId === "char_3_cid_child", "child route must use callback coordinates");
  assert(route.mode === "identity", "worldline observation must not calculate a logical pair turn");
  const worldline = route.facts.worldlineObservation;
  assert(worldline.contract_version === "risu_worldline_observation.v2" && worldline.host_signal_source === "output", "output observation contract mismatch");
  assert(worldline.branch_shape_contract === "risu_branchedfrom.v1", "parser contract missing");
  assert(worldline.marker_index === 4 && worldline.branch_marker.includes("direct-parent"), "last inherited marker was not selected as direct parent");
  assert(worldline.messages.length === 3, "char branch observation must stay bounded to anchor, source, and marker");
  assert(worldline.messages[0].role === "user" && worldline.messages[0].message_chat_id === "middle", "nearest exact user anchor was not frozen");
  assert(worldline.messages[1].message_chat_id === "direct-source", "immediate branch source was not frozen");
  assert(sharedFinalityStatus === "preserved", "successful branch observation changed shared finality status");
  rejectRouting = true;
  const failed = onRisuOutput({
    char: {chaId: "stable"}, characterIndex: 3, chatIndex: 4, messageIndex: 2,
    chat: {id: "failed-child", message: [
      {role: "user", chatId: "failed-user", data: "user"},
      {role: "char", chatId: "failed-source", data: "source"},
      {role: "comment", disabled: true, data: "{{specialcomment::branchedfrom::failed-parent::Parent::failed-source::}}"}
    ]}
  });
  assert(failed === undefined, "failed branch callback must still return immediately");
  return Promise.resolve().then(() => Promise.resolve());
}).then(() => {
  assert(routed.length === 2, "failed branch should attempt routing exactly once");
  assert(sharedFinalityStatus === "preserved", "failed branch observation changed shared finality status");
}).catch(err => { console.error(err); process.exitCode = 1; });
`
	cmd := exec.Command(nodePath, "-e", script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("output-listener worldline fixture failed: %v\n%s", err, out)
	}
}

func TestArchiveCenterJSAppliesPreparedSectionsAndPlan(t *testing.T) {
	src := readArchiveCenterJS(t)
	required := []string{
		"completeSections: ss.complete_sections",
		`source: "prepare_turn_bundle"`,
		"payloadApplicationPlan: result.payload_application_plan",
		"supervisorResult:   result.supervisor_result",
		"return applyGoPayloadApplicationPlan(payload, orchResult, emptyResult);",
	}
	for _, marker := range required {
		if !strings.Contains(src, marker) {
			t.Fatalf("Archive Center.js missing prepared-section marker %q", marker)
		}
	}
}

func TestArchiveCenterJSEpisodeGenerateOkStatusMarkers(t *testing.T) {
	src := readArchiveCenterJS(t)
	required := []string{
		"const episodeGenerated = !!(result && (",
		`result.code === "episode_generated"`,
		`result.status === "ok" && result.saved === true && result.episode`,
		`if (episodeGenerated) {`,
	}
	for _, needle := range required {
		if !strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js missing episode generated response marker %q", needle)
		}
	}
}

func TestArchiveCenterJSWorldGraphLiteActiveScopeMarkers(t *testing.T) {
	src := readArchiveCenterJS(t)
	required := []string{
		"async function fetchWorldRules",
		"\"/world-rules/\" + encodeURIComponent(sid) + \"/inherited\"",
		"active_scope: fetchWorldRules._lastScopeMeta && fetchWorldRules._lastScopeMeta.active_scope",
		"async function explorerFetchWorldGraph",
		"\"/session/\" + encodeURIComponent(sid) + \"/active-scope\"",
		"async function explorerSetWorldScope",
	}
	for _, needle := range required {
		if !strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js missing I-4 World Graph Lite marker %q", needle)
		}
	}
}

func TestArchiveCenterJSMomentumPacketSupervisorAndTraceMarkers(t *testing.T) {
	src := readArchiveCenterJS(t)
	required := []string{
		"// M-2c: supervisor input pack (persistent guidance + guide/initiative + momentum)",
		"supervisorInputPack: result.supervisor_input_pack",
		"supervisorResult:   result.supervisor_result",
		"payloadApplicationPlan: result.payload_application_plan",
		`rows.push(r("Momentum"`,
	}
	for _, needle := range required {
		if !strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js missing momentum packet supervisor/trace marker %q", needle)
		}
	}
	if strings.Contains(src, "const _mp = await fetchSessionState(sessionId);") {
		t.Fatal("momentum packet path must not perform an extra fetchSessionState round-trip before /momentum-packet")
	}
}

func TestArchiveCenterJSTrustControlExplorerMarkers(t *testing.T) {
	src := readArchiveCenterJS(t)
	required := []string{
		`"explorer.tabs.trust.label"`,
		`activeTab: "chat_logs",   // "chat_logs" | "memories" | "direct_evidence" | "kg_triples" | "episodes" | "trust" | "world" | "entities"`,
		"async function explorerFetchTrust",
		"async function explorerPatchTrust",
		`bridgeFetch("/storylines/" + encodeURIComponent(sid)`,
		`bridgeFetch("/world-rules/" + encodeURIComponent(sid)`,
		`bridgeFetch("/pending-threads/" + encodeURIComponent(sid) + "?status=all"`,
		`"/storylines/"`,
		`"/world-rules/"`,
		`"/pending-threads/"`,
		"function renderExplorerTrust()",
		`const cls = "mo-trust-btn"`,
		`data-trust-field="`,
		`data-trust-val="`,
		`document.querySelectorAll(".mo-trust-btn[data-trust-model]")`,
	}
	for _, needle := range required {
		if !strings.Contains(src, needle) {
			t.Fatalf("Archive Center.js missing Trust Control Explorer marker %q", needle)
		}
	}
}

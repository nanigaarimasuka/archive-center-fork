package main

import (
	"os/exec"
	"strings"
	"testing"
)

// The optional input improvement: the Publisher LLM rewrites the user's
// message, the Critic LLM reviews it, and only the outgoing request changes.
func TestInputImprovementRewritesOnlyReviewedInput(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required for the input improvement fixture")
	}
	src := readArchiveCenterJS(t)
	parts := []string{}
	for _, name := range []string{
		"improvementLlmConfigured", "acceptableImprovedInput", "replaceUserInputInPayload",
		"getPayloadMessageRoleAndText", "isBackendEffectiveInputPreview",
	} {
		parts = append(parts, extractArchiveCenterJSFunction(t, src, name))
	}
	for _, name := range []string{"callImprovementLlm", "requestImprovedInput", "applyInputImprovement"} {
		parts = append(parts, extractArchiveCenterJSAsyncFunction(t, src, name))
	}
	script := strings.Join(parts, "\n") + `
const assert = require("node:assert/strict");
const DEFAULT_SETTINGS = { pluginMainMaxCompletionTokens: 100, subLlmMaxCompletionTokens: 100 };
let settings;
let calls;
let answers;
const warnLog = () => {};
const truncPreview = (text, limit) => String(text).slice(0, limit);
const auxiliaryMessageContentText = content => typeof content === "string" ? content : "";
const extractMessages = payload => ({ messages: payload.messages, rebuild: messages => ({ ...payload, messages }) });
const getPluginMainProviderSetting = () => settings.pluginMainProvider;
const getSubLlmProviderSetting = () => settings.subLlmProvider;
const getPluginMainTimeoutSettingMs = () => 1000;
const getSubLlmTimeoutSettingMs = () => 1000;
const getPluginMainMaxCompletionTokensSetting = () => 100;
const getSubLlmMaxCompletionTokensSetting = () => 200;
const getPluginMainTemperatureSetting = () => 0.7;
const getSubLlmTemperatureSetting = () => 0.3;
const getPluginMainReasoningPresetSetting = () => "auto";
const getSubLlmReasoningPresetSetting = () => "auto";
const getPluginMainReasoningEffortSetting = () => "none";
const getSubLlmReasoningEffortSetting = () => "none";
const getPluginMainReasoningBudgetTokensSetting = () => 0;
const getSubLlmReasoningBudgetTokensSetting = () => 0;
const applyReasoningFieldsToPayload = body => body;
const normalizeLlmGatewayServiceTierSetting = () => "standard";
const normalizeClaudePromptCacheModeSetting = value => value;
const normalizeVertexFlexModeSetting = () => "off";
const sanitizeProviderOverrideJsonSetting = value => value || "";
const forkExtraBodyWithProviderRoute = value => value;
const bridgeFetch = async (path, options) => {
  calls.push({ path, body: options.body });
  const answer = answers.shift();
  if (answer === undefined) throw new Error("unexpected LLM call");
  if (answer === null) return null;
  return { choices: [{ message: { content: typeof answer === "string" ? answer : JSON.stringify(answer) } }] };
};

const original = "I open the door.\n\nThen I wait.";
const improved = "I open the red door.\n\nThen I wait.";
async function run(change) {
  settings = {
    pluginMainApplyMode: "reviewed_apply",
    pluginMainProvider: "openai", pluginMainModel: "writer", pluginMainApiKey: "k1",
    subLlmProvider: "openai", subLlmModel: "critic", subLlmApiKey: "k2",
    ...change.settings,
  };
  calls = [];
  answers = (change.answers || []).slice();
  const payload = change.payload || { model: "main", messages: [
    { role: "user", content: original },
    { role: "assistant", content: "Earlier answer." },
    { role: "user", content: "<input>" + original + "</input>" },
    { role: "user", content: "Template note" },
  ] };
  const before = JSON.stringify(payload);
  const orch = {
    _trace: { _inputTransparency: { backendEffectiveInputPreview: { contract_version: "effective_input_preview.v1", final_user_text: original } } },
    _chatSessionId: "s 1",
    _userInput: original,
    _recomposerBridgeInputCandidates: [original],
    _injectionPack: { payload_application_plan: { lanes: [
      { key: "long_term_memory", applied: true, text: "The door is red." },
      { key: "output_guidance", applied: false, text: "UNUSED GUIDANCE" },
    ] } },
  };
  const result = await applyInputImprovement(payload, orch, change.userInput === undefined ? original : change.userInput);
  assert.equal(JSON.stringify(payload), before, "the given payload was changed");
  assert.equal(orch._userInput, original, "the text to save was changed");
  return { result, orch };
}

(async () => {
  const good = { improved_input: improved, reasoning_summary: "color" };

  let { result, orch } = await run({ answers: [good, { verdict: "approve", final_input: improved }] });
  assert.deepEqual(result.messages.map(m => m.content),
    [original, "Earlier answer.", "<input>" + improved + "</input>", "Template note"]);
  assert.equal(result.model, "main");
  assert.deepEqual(orch._improvedInput, { original, text: improved });
  assert.equal(orch._trace.applyMode.payloadReplaced, true);
  assert.equal(orch._trace._inputTransparency.backendEffectiveInputPreview.final_user_text, improved);
  assert.deepEqual(calls.map(c => c.path), [
    "/proxy/plugin-main?chat_session_id=s%201&backup_role=publisher",
    "/proxy/plugin-main?chat_session_id=s%201&backup_role=critic",
  ]);
  assert.deepEqual(calls.map(c => [c.body.model, c.body.api_key, c.body.max_completion_tokens]),
    [["writer", "k1", undefined], ["critic", "k2", 200]]);
  for (const call of calls) {
    assert.match(call.body.messages[1].content, /The door is red\./);
    assert.doesNotMatch(call.body.messages[1].content, /UNUSED GUIDANCE/);
  }

  ({ result } = await run({ answers: ["` + "```json\\n" + `" + JSON.stringify(good) + "\n` + "```" + `", { verdict: "partial", final_input: "Corrected." }] }));
  assert.equal(result.messages[2].content, "<input>Corrected.</input>");

  // In all of these the original message goes out.
  const kept = [
    ["rejected", { answers: [good, { verdict: "reject", final_input: "" }] }, 2],
    ["unknown verdict", { answers: [good, { verdict: "maybe", final_input: improved }] }, 2],
    ["no review answer", { answers: [good, null] }, 2],
    ["no first answer", { answers: [null] }, 1],
    ["first answer is no JSON", { answers: ["sure!"] }, 1],
    ["nothing to improve", { answers: [{ improved_input: original }] }, 1],
    ["pasted context", { answers: [{ improved_input: "[Memory] a\n[Memory] b" }] }, 1],
    ["far too long", { answers: [{ improved_input: "x".repeat(400) }] }, 1],
    ["off", { settings: { pluginMainApplyMode: "off" } }, 0],
    ["the removed review-only mode", { settings: { pluginMainApplyMode: "shadow" } }, 0],
    ["no critic", { settings: { subLlmApiKey: "" } }, 0],
    ["empty input", { userInput: "  " }, 0],
    ["input not in the payload", { payload: { messages: [{ role: "user", content: "Something else" }] } }, 0],
  ];
  for (const [name, change, expectedCalls] of kept) {
    ({ result, orch } = await run(change));
    assert.equal(result, null, name);
    assert.equal(orch._improvedInput, undefined, name);
    assert.equal(orch._trace.applyMode.payloadReplaced, false, name);
    assert.equal(calls.length, expectedCalls, name);
  }
})().catch(err => { console.error(err); process.exit(1); });
`
	cmd := exec.Command(nodePath, "-")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("input improvement fixture failed: %v\n%s", err, out)
	}
}

func TestInputImprovementIsOffByDefaultWithoutReviewOnlyMode(t *testing.T) {
	src := readArchiveCenterJS(t)
	for _, want := range []string{
		`pluginMainApplyMode: "off",`,
		`PLUGIN_MAIN_APPLY_MODES = Object.freeze(["off", "reviewed_apply"])`,
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("Archive Center.js is missing %q", want)
		}
	}
	if strings.Contains(src, "settings.applyMode.shadow") {
		t.Fatal("the review-only mode is still offered")
	}
}

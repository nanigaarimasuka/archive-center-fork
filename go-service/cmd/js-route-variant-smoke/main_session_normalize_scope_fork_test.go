package main

import (
	"os/exec"
	"strings"
	"testing"
)

// A narrowed normalize runs the real normalizeSession against stand-ins, so
// what reaches the backend is checked, not just the source text.
func TestNormalizeScopeReachesTheBackend(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required for the normalize scope fixture")
	}
	src := readArchiveCenterJS(t)
	functions := []string{}
	for _, name := range []string{
		"forkNarrowNormalizePlan", "forkNormalizeScopeConfirmText", "forkNormalizeVectorResultHtml", "forkReadNormalizeRange",
		"buildSessionNormalizeRepairEntriesFromDryRunPlan", "buildSessionNormalizeTargetTurnsFromDryRunPlan",
		"buildSessionNormalizeEditedTurnsFromDryRunPlan",
	} {
		functions = append(functions, extractArchiveCenterJSFunction(t, src, name))
	}
	script := `
function assert(condition, message) { if (!condition) throw new Error(message); }
function escapeAttr(value) { return String(value); }
function sanitizeChatLogRepairEntry(entry) { return entry; }
function t(key) { return key; }
function tf(key, vars) { return key + " " + JSON.stringify(vars); }
const alerts = [];
function alert(text) { alerts.push(text); }
const fields = {};
const document = { getElementById(id) { return fields[id] || null; } };
const FORK_NORMALIZE_INPUT_IDS = { from: "from", to: "to" };
` + strings.Join(functions, "\n") + `
const pairs = [1, 2, 3, 4, 5].map(n => ({ turnIndex: n, userContent: "u" + n, assistantContent: "a" + n }));
const plan = { ok: true, pairs, processableTurns: [1, 5], rawMissingTurns: [1, 3], rawMismatchTurns: [2, 5], derivedMissingTurns: [1, 4], rows: pairs.map(p => ({ turn_index: p.turnIndex })) };
const narrowed = forkNarrowNormalizePlan(plan, { fromTurn: 2, toTurn: 4 });
assert(JSON.stringify([narrowed.pairs.length, narrowed.rows.length, narrowed.rawMissingTurns, narrowed.rawMismatchTurns, narrowed.derivedMissingTurns]) === "[3,3,[3],[2],[4]]", "narrowed: " + JSON.stringify(narrowed));
assert(plan.pairs.length === 5 && plan.rawMismatchTurns.length === 2, "the full plan is left alone");
assert(forkNarrowNormalizePlan(plan, { fromTurn: 4 }).pairs.length === 2, "open end");
assert(forkNarrowNormalizePlan({ ok: false }, { fromTurn: 4 }).ok === false, "failed plan passes through");
const redo = forkNarrowNormalizePlan(plan, { fromTurn: 2, toTurn: 4, redoTurns: true });
const entries = buildSessionNormalizeRepairEntriesFromDryRunPlan(redo);
assert(entries.map(e => e.turn_index).join() === "2,3,4", "redo sends every turn of the range: " + JSON.stringify(entries));

const read = (from, to) => { fields.from = { value: from }; fields.to = { value: to }; return forkReadNormalizeRange(); };
assert(JSON.stringify(read("", "")) === '{"fromTurn":0,"toTurn":0}', "empty is the whole session");
assert(JSON.stringify(read("3", "")) === '{"fromTurn":3,"toTurn":0}', "open end");
for (const [from, to] of [["5", "4"], ["0", ""], ["1.5", "4"], ["-1", ""]]) assert(read(from, to) === null, "bad range " + from + "~" + to);
assert(alerts.length === 4, "each bad range says why");
fields.from = { value: "", validity: { badInput: true } };
assert(forkReadNormalizeRange() === null, "text that is no number is not the whole session");

assert(forkNormalizeScopeConfirmText({ vectorOnly: true }).includes("vector.all"), "whole session vectors");
assert(forkNormalizeScopeConfirmText({ vectorOnly: true, fromTurn: 2 }).includes("vector.range"), "vectors of a range");
assert(forkNormalizeScopeConfirmText({ fromTurn: 2, toTurn: 4 }).startsWith("sessionNormalize.range.confirm "), "range");

const failed = forkNormalizeVectorResultHtml({ vector_only: true, reindex: { upserted: 3, errors: ["404: gone"], orphan_vectors_deleted: 2 }, vector_delivery: { completed: 4 } });
assert(failed.includes('"saved":7') && failed.includes('"failed":1') && failed.includes('"removed":2') && failed.includes("404: gone"), "vector result: " + failed);
assert(forkNormalizeVectorResultHtml({ reindex: {} }) === "", "nothing extra on a clean full normalize");
process.stdout.write("ok");
`
	cmd := exec.Command(nodePath, "-")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("normalize scope fixture failed: %v\n%s", err, out)
	}
	normalize := extractJSFunctionBlockForTest(t, src, "async function normalizeSession(sessionId, maxItems, options = {})")
	for _, required := range []string{
		"if (!ranged) await reconcileRollbackFromHostSignal(",
		"computeActiveChatRescanDryRunPlan(sid, normalizeHostContext, ranged ? opts : null)",
		"if (ranged) editsCovered = false;",
		"from_turn: Number(opts.fromTurn) || 0, to_turn: Number(opts.toTurn) || 0",
		"redo_turns: true",
		"vector_only: true",
	} {
		if !strings.Contains(normalize, required) {
			t.Fatalf("normalizeSession missing %q", required)
		}
	}
}

// Reading what every turn has took a minute and a half in a long session, so a
// range must not read the pages outside it.
func TestNormalizeRangeReadsOnlyItsTimelinePages(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required for the timeline range fixture")
	}
	src := readArchiveCenterJS(t)
	if !strings.Contains(extractArchiveCenterJSAsyncFunction(t, src, "computeActiveChatRescanDryRunPlan"), "explorerFetchTimelineItemsForSessionDryRun(sid, turnRange)") {
		t.Fatal("the plan does not pass its range to the timeline")
	}
	script := `
function assert(condition, message) { if (!condition) throw new Error(message); }
function getRequestTimeoutSettingMs() { return 1000; }
async function safeCall(fn) { return fn(); }
const last = 1000, pageTurns = 10;
let requests = 0;
async function bridgeFetch(path) {
  requests++;
  const before = Number(new URLSearchParams(path.split("?")[1]).get("beforeTurn")) || last + 1;
  const items = [];
  for (let turn = Math.min(before - 1, last); turn >= 1 && items.length < pageTurns; turn--) items.push({ turn_index: turn, type: "memory" });
  const lowest = items.length ? items[items.length - 1].turn_index : 0;
  return { status: "ok", items, meta: { next_before_turn: lowest > 1 ? lowest : 0 } };
}
` + extractArchiveCenterJSAsyncFunction(t, src, "explorerFetchTimelineItemsForSessionDryRun") + `
(async () => {
  const run = async range => {
    requests = 0;
    const result = await explorerFetchTimelineItemsForSessionDryRun("sid", range);
    assert(!result.limited, "limited");
    return new Set(result.items.map(item => item.turn_index));
  };
  const check = async (range, from, to, most) => {
    const turns = await run(range);
    for (let turn = from; turn <= to; turn++) assert(turns.has(turn), JSON.stringify(range) + " misses " + turn);
    assert(requests <= most, JSON.stringify(range) + " took " + requests + " requests");
  };
  await check({ fromTurn: 500, toTurn: 505 }, 500, 505, 1);
  await check({ fromTurn: 500, toTurn: 500 }, 500, 500, 1);
  await check({ fromTurn: 491, toTurn: 510 }, 491, 510, 2);
  await check({ fromTurn: 995, toTurn: 0 }, 995, 1000, 1);
  await check({ fromTurn: 1, toTurn: 12 }, 1, 12, 2);
  await check({ fromTurn: 0, toTurn: 12 }, 1, 12, 2);
  await check({ fromTurn: 990, toTurn: 5000 }, 990, 1000, 2);
  await check(null, 1, 1000, 100);
  process.stdout.write("ok");
})().catch(err => { console.error(err.message); process.exit(1); });
`
	cmd := exec.Command(nodePath, "-")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("timeline range fixture failed: %v\n%s", err, out)
	}
}

// The preview numbers turns, not messages: a turn is one input and its reply.
func TestFindReplacePreviewNumbersTurns(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required for the find and replace turn fixture")
	}
	src := readArchiveCenterJS(t)
	script := `
function assert(condition, message) { if (!condition) throw new Error(message); }
function debugLog() {}
function shouldSkipUserInputPersistence() { return false; }
function normalizeAssistantPersistenceCandidate(text) { return text; }
function getActiveChatMessageStreamingState() { return ""; }
function computeOrchestrationDirtyHashOr1c() { return "h"; }
const AUTO_CONTINUE_USER_INPUT_MARKER = "auto";
async function extractActiveChatOriginalMessages(chat) {
  return chat.message.map((m, i) => ({ role: m.role === "user" ? "user" : "assistant", content: m.data, raw: m, risuMessageIndex: i }));
}
let answer = pairs => ({ resolvedObservations: pairs.map((p, i) => ({ turn_index: i + 1 })) });
async function requestBackendSessionRoutingTurnResolution(sid, mode, pairs) { return answer(pairs); }
` + strings.Join([]string{
		extractArchiveCenterJSFunction(t, src, "buildCompletedTurnPairsFromActiveChatMessages"),
		extractArchiveCenterJSAsyncFunction(t, src, "buildSessionNormalizeCompletedTurnPairs"),
		extractArchiveCenterJSAsyncFunction(t, src, "resolveFindReplaceTurns"),
		extractArchiveCenterJSFunction(t, src, "findReplaceTurnOfMessage"),
	}, "\n") + `
(async () => {
  const roles = ["char", "user", "char", "user", "user", "char", "char", "user"];
  const chat = { message: roles.map((role, i) => ({ role, data: "m" + i, chatId: "c" + i })) };
  const numbers = async () => { const turns = await resolveFindReplaceTurns("sid", chat); return roles.map((_, i) => findReplaceTurnOfMessage(turns, i)).join(); };
  assert(await numbers() === "0,1,1,2,2,2,2,0", "turns: " + await numbers());
  answer = pairs => ({ resolvedObservations: pairs.map((p, i) => i === 0 ? { turn_index: 9, resolution: "skip_pre_route_visible_pair" } : { turn_index: 40 }) });
  assert(await numbers() === "0,0,0,40,40,40,40,0", "the backend decides the numbers: " + await numbers());
  answer = () => { throw new Error("offline"); };
  assert(await numbers() === "0,0,0,0,0,0,0,0", "no guess without the backend");
  process.stdout.write("ok");
})().catch(err => { console.error(err.message); process.exit(1); });
`
	cmd := exec.Command(nodePath, "-")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("find and replace turn fixture failed: %v\n%s", err, out)
	}
}

// The button's handler runs outside the settings screen's scope, so it is
// called the way the button calls it.
func TestEmbeddingTestButtonCallsTheBackendWithTheFormValues(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required for the embedding test fixture")
	}
	src := readArchiveCenterJS(t)
	if !strings.Contains(src, `$("mo-test-call-embedding")?.addEventListener("click", () => forkTestEmbeddingCall(withUiBridgeSettings));`) {
		t.Fatal("the embedding test button does not pass the settings screen's bridge helper")
	}
	script := `
function assert(condition, message) { if (!condition) throw new Error(message); }
function escapeAttr(value) { return String(value); }
function t(key) { return key; }
function tf(key, vars) { return key + " " + JSON.stringify(vars); }
const DEFAULT_SETTINGS = { embeddingProvider: "openai" };
function normalizeEmbeddingProvider(value) { return value; }
function getEmbeddingTimeoutMs(value) { return Number(value) * 1000; }
function formatBridgeFailureForDisplay(path, text) { return path + " " + text; }
const fields = { "mo-test-result": { innerHTML: "" }, "mo-embeddingProvider": { value: "custom" }, "mo-embeddingApiKey": { value: "k" },
  "mo-embeddingEndpoint": { value: " https://e " }, "mo-embeddingModel": { value: "m" }, "mo-embeddingTimeout": { value: "5" } };
const document = { getElementById(id) { return fields[id] || null; } };
let sent, answer;
async function bridgeFetch(path, options) { sent = { path, options }; if (answer instanceof Error) throw answer; return answer; }
` + extractJSFunctionBlockForTest(t, src, "async function forkTestEmbeddingCall(withUiBridgeSettings)") + `
(async () => {
  const run = async reply => { answer = reply; await forkTestEmbeddingCall(async fn => fn({ bridgeUrl: "form" })); return fields["mo-test-result"].innerHTML; };
  let shown = await run({ status: "ok", response_model: "m-1", dimensions: 3, elapsed_ms: 7 });
  assert(shown.includes("embeddingTest.ok") && shown.includes("m-1"), "success: " + shown);
  assert(sent.path === "/embedding/test" && sent.options.bridgeSettings.bridgeUrl === "form", "sent: " + JSON.stringify(sent));
  assert(JSON.stringify(sent.options.body) === JSON.stringify({ provider: "custom", api_key: "k", endpoint: "https://e", model: "m", timeout_ms: 5000 }), "body: " + JSON.stringify(sent.options.body));
  shown = await run({ status: "error", error: "404: gone" });
  assert(shown.includes("embeddingTest.failed") && shown.includes("404: gone"), "failure: " + shown);
  shown = await run({ status: "error", code: "embedding_config_incomplete", missing_fields: ["model"] });
  assert(shown.includes("embeddingTest.missing") && shown.includes("model"), "missing: " + shown);
  assert((await run(null)).includes("no response") && (await run(new Error("boom"))).includes("boom"), "no answer");
  process.stdout.write("ok");
})().catch(err => { console.error(err.message); process.exit(1); });
`
	cmd := exec.Command(nodePath, "-")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("embedding test fixture failed: %v\n%s", err, out)
	}
}

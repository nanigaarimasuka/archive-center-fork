package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// An undo drops the undone replace's rule so the rest can still be applied to
// memory; pending changes left without a usable list are checked against the
// open chat to find the rules that were undone.
func TestFindReplaceUndoKeepsTheOtherRulesReplayable(t *testing.T) {
	nodePath := strings.TrimSpace(os.Getenv("ARCHIVE_CENTER_NODE_BINARY"))
	if nodePath == "" {
		var err error
		nodePath, err = exec.LookPath("node")
		if err != nil {
			t.Skip("node is required for the find and replace fixture")
		}
	}
	src := readArchiveCenterJS(t)
	for _, want := range []string{
		`const replay = await forkReplayableFindReplaceRules(sid, pending, report);`,
		`entries: result.changed, rule: preview.rule };`,
		`await forkFindReplacePendingAfterUndo(undo.sessionId, undo.rule, result.changed.length,`,
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("missing from the plugin: %s", want)
		}
	}
	script := `
function assert(condition, message) { if (!condition) throw new Error(message); }
const t = key => key;
function debugLog() {}
const _findReplacePending = new Map();
const store = new Map();
async function persistentGet(key) { return store.get(key) || null; }
async function persistentSet(key, value) { store.set(key, value); }
async function persistentDelete(key) { store.delete(key); }
function findReplacePendingKey(sid) { return "pending_" + sid; }
let hostContext = {}, plan = null, logs = null;
function captureSessionHostContextFromCache() { return hostContext; }
async function computeActiveChatRescanDryRunPlan() { return plan; }
async function explorerFetchAllChatLogsForSession() { return logs; }
` + extractArchiveCenterJSFunction(t, src, "normalizeActiveChatRescanCompareText") + "\n" +
		extractArchiveCenterJSFunction(t, src, "buildFindReplaceMatcher") + "\n" +
		extractArchiveCenterJSFunction(t, src, "expandFindReplaceReplacement") + "\n" +
		extractArchiveCenterJSFunction(t, src, "findReplaceInText") + "\n" +
		extractArchiveCenterJSAsyncFunction(t, src, "loadFindReplacePending") + "\n" +
		extractArchiveCenterJSAsyncFunction(t, src, "addFindReplacePending") + "\n" +
		extractArchiveCenterJSAsyncFunction(t, src, "clearFindReplacePending") + "\n" +
		extractArchiveCenterJSAsyncFunction(t, src, "forkFindReplacePendingAfterUndo") + "\n" +
		extractArchiveCenterJSFunction(t, src, "forkSameFindReplaceRule") + "\n" +
		extractArchiveCenterJSAsyncFunction(t, src, "forkReplayableFindReplaceRules") + "\n" +
		extractArchiveCenterJSFunction(t, src, "forkCompileFindReplaceRules") + "\n" +
		extractArchiveCenterJSAsyncFunction(t, src, "forkFindReplaceTurnFields") + "\n" +
		extractArchiveCenterJSFunction(t, src, "forkFindReplaceRulesMatchingChat") + `
const rule = (query, replacement, extra) => Object.assign({query, replacement, regex: false, caseSensitive: true, target: "all"}, extra || {});
const A = rule("Mira", "Mina"), B = rule("Rook", "Rock"), C = rule("tea", "coffee");
(async () => {
  // Undoing the latest replace drops its rule; the list stays usable.
  await addFindReplacePending("s1", 2, A);
  await addFindReplacePending("s1", 3, B);
  await forkFindReplacePendingAfterUndo("s1", B, 3, true);
  let pending = await loadFindReplacePending("s1");
  assert(pending.rulesComplete === true && JSON.stringify(pending.rules) === JSON.stringify([A]) && pending.messages === 2, "drop " + JSON.stringify(pending));
  assert(JSON.parse(store.get("pending_s1")).rules.length === 1, "stored");
  // Undoing the only replace leaves nothing pending.
  await forkFindReplacePendingAfterUndo("s1", A, 2, true);
  assert(await loadFindReplacePending("s1") === null && !store.has("pending_s1"), "cleared");

  // A partial undo, or one that does not take back the last rule, makes the
  // list unusable as before.
  await addFindReplacePending("s2", 1, A);
  await forkFindReplacePendingAfterUndo("s2", A, 1, false);
  assert((await loadFindReplacePending("s2")).rulesComplete === false, "partial undo");
  await addFindReplacePending("s3", 1, A);
  await addFindReplacePending("s3", 1, B);
  await forkFindReplacePendingAfterUndo("s3", A, 1, true);
  assert((await loadFindReplacePending("s3")).rulesComplete === false, "not the last rule");

  // A complete list needs no check.
  let replay = await forkReplayableFindReplaceRules("x", {rules: [A, B], rulesComplete: true});
  assert(replay.dropped === 0 && replay.rules.length === 2, "complete");

  // Old pending state: A, B, C were applied and B undone. The open chat shows
  // which: stored text with A and C applied is the chat's text.
  logs = {limited: false, items: [
    {turn_index: 1, user: {content: "Mira  meets Rook"}, assistant: {content: "tea time"}},
    {turn_index: 2, role: "user", content: "hello tea"},
    {turn_index: 2, role: "assistant", content: "Rook drinks tea"},
    {turn_index: 3, user: {content: "nothing here"}, assistant: {content: "still nothing"}}]};
  plan = {ok: true, pairs: [
    {turnIndex: 1, userContent: "Mina meets Rook", assistantContent: "coffee time"},
    {turnIndex: 2, userContent: "hello coffee", assistantContent: "Rook drinks coffee"},
    {turnIndex: 3, userContent: "nothing here", assistantContent: "still nothing"},
    {turnIndex: 4, userContent: "not stored yet Rook", assistantContent: "x"}]};
  const reports = [];
  replay = await forkReplayableFindReplaceRules("s4", {rules: [A, B, C], rulesComplete: false}, (text, isError) => reports.push(text));
  assert(replay && replay.dropped === 1 && JSON.stringify(replay.rules) === JSON.stringify([A, C]), "undone rule found " + JSON.stringify(replay));
  assert(reports[0] === "findReplace.reflectChecking" && reports[reports.length - 1] === "", "reports " + JSON.stringify(reports));

  // A rule limited to one side is checked on that side only.
  const userOnly = rule("tea", "coffee", {target: "user"});
  plan.pairs[0].assistantContent = "tea time"; plan.pairs[1].assistantContent = "Rook drinks tea";
  replay = await forkReplayableFindReplaceRules("s5", {rules: [A, userOnly], rulesComplete: false});
  assert(replay && replay.dropped === 0, "user-only rule leaves the reply alone " + JSON.stringify(replay));

  // A rule that changed only a turn not stored yet: the stored text cannot
  // tell, the unstored turn can. Its search still matching there means undone.
  plan.pairs[1].userContent = "hello tea";
  const Y = rule("yet", "still");
  replay = await forkReplayableFindReplaceRules("s6", {rules: [A, Y], rulesComplete: false});
  assert(replay && replay.dropped === 1 && JSON.stringify(replay.rules) === JSON.stringify([A]), "undone, still matches " + JSON.stringify(replay));
  plan.pairs[3].userContent = "not stored still Rook";
  replay = await forkReplayableFindReplaceRules("s6b", {rules: [A, Y], rulesComplete: false});
  assert(replay && replay.dropped === 0 && JSON.stringify(replay.rules) === JSON.stringify([A, Y]), "kept, no longer matches " + JSON.stringify(replay));

  // Text the rules cannot produce (a hand edit) means no replay.
  plan.pairs[0].userContent = "Someone else meets Rook";
  replay = await forkReplayableFindReplaceRules("s7", {rules: [A], rulesComplete: false});
  assert(replay && !replay.rules && replay.reason === "no_match", "hand edit " + JSON.stringify(replay));

  // Without the open chat, or with a cut-off log, there is nothing to check against.
  plan.pairs[0].userContent = "Mina meets Rook";
  logs.limited = true;
  replay = await forkReplayableFindReplaceRules("s8", {rules: [A], rulesComplete: false});
  assert(replay && !replay.rules && replay.reason === "read_failed", "limited log " + JSON.stringify(replay));
  logs.limited = false;
  hostContext = null;
  replay = await forkReplayableFindReplaceRules("s9", {rules: [A], rulesComplete: false});
  assert(replay && !replay.rules && replay.reason === "open_chat", "no open chat " + JSON.stringify(replay));
  assert(await forkReplayableFindReplaceRules("s10", {rules: [], rulesComplete: false}) === null, "nothing recorded");
  process.stdout.write("ok");
})().catch(err => { console.error(err.message); process.exit(1); });
`
	cmd := exec.Command(nodePath, "-")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("find and replace undo fixture failed: %v\n%s", err, out)
	}
}

// A streamed reply never reaches afterRequest, so its request context stays
// until the next input; the output listener marks the reply committed and a
// find and replace is no longer refused as racing a reply.
func TestFindReplaceAllowedOnceAStreamedReplyIsCommitted(t *testing.T) {
	nodePath := strings.TrimSpace(os.Getenv("ARCHIVE_CENTER_NODE_BINARY"))
	if nodePath == "" {
		var err error
		nodePath, err = exec.LookPath("node")
		if err != nil {
			t.Skip("node is required for the find and replace fixture")
		}
	}
	src := readArchiveCenterJS(t)
	for _, want := range []string{
		`if (forkResponseBeingGenerated()) {
      return { error: t("findReplace.busy") };`,
		`if (chat) forkMarkRequestOutputCommitted(chat.id);`,
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("missing from the plugin: %s", want)
		}
	}
	script := `
function assert(condition, message) { if (!condition) throw new Error(message); }
let _activeFinalConfirmationRequestContext = null;
` + extractArchiveCenterJSFunction(t, src, "finalConfirmationRequestContextOwnsPendingResponse") + "\n" +
		extractArchiveCenterJSFunction(t, src, "forkMarkRequestOutputCommitted") + "\n" +
		extractArchiveCenterJSFunction(t, src, "forkResponseBeingGenerated") + `
assert(!forkResponseBeingGenerated(), "no request");
_activeFinalConfirmationRequestContext = {state: "captured", hostChatId: "chat-a"};
assert(forkResponseBeingGenerated(), "generating");
forkMarkRequestOutputCommitted("chat-b");
assert(forkResponseBeingGenerated(), "another chat's output does not count");
forkMarkRequestOutputCommitted("chat-a");
assert(!forkResponseBeingGenerated(), "committed");
assert(_activeFinalConfirmationRequestContext.state === "captured", "the context is kept for saving the turn");
_activeFinalConfirmationRequestContext = {state: "captured", hostChatId: "chat-a"};
assert(forkResponseBeingGenerated(), "a new request is generating again");
_activeFinalConfirmationRequestContext = {state: "accepted"};
assert(!forkResponseBeingGenerated(), "accepted");
process.stdout.write("ok");
`
	cmd := exec.Command(nodePath, "-")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("streamed reply fixture failed: %v\n%s", err, out)
	}
}

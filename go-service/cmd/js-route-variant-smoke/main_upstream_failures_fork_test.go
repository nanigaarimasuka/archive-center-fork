package main

import (
	"os/exec"
	"strings"
	"testing"
)

func TestUpstreamFailureCardShowsClosesAndClears(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required for the failure card fixture")
	}
	src := readArchiveCenterJS(t)
	start := strings.Index(src, `  const FORK_FAILURE_ROOT_CLASS = `)
	end := strings.Index(src, "  // Embeds a short text with the values now in the settings form")
	if start < 0 || end < start {
		t.Fatal("failure card block not found")
	}
	script := `
function assert(condition, message) { if (!condition) throw new Error(message); }
function t(key) { return key; }
function tf(key, vars) { return key + JSON.stringify(vars); }
function debugLog(...args) { throw new Error(args.join(" ")); }
function turnWorkflowHUDDismissButtonHTML() { return "<button>x</button>"; }
const TURN_WORKFLOW_HUD_TITLE_STYLE = "", TURN_WORKFLOW_HUD_STAGE_REASON_STYLE = "", TURN_WORKFLOW_HUD_DIVIDER_STYLE = "", TURN_WORKFLOW_HUD_CARD_STYLE = "", TURN_WORKFLOW_HUD_ERROR_STYLE = "";
let root = null, listeners = new Map(), nextId = 1, requests = 0, failing = [], paints = 0;
const button = {
  addEventListener: async (type, fn) => { listeners.set(nextId, fn); return nextId++; },
  removeEventListener: async (type, id) => { listeners.delete(id); },
  getBoundingClientRect: async () => ({ left: 100, right: 118, top: 10, bottom: 28 }),
};
const page = {
  querySelector: async selector => selector === "body" ? { appendChild: async el => { root = el; } } : (root ? (selector.endsWith(" button") ? button : root) : null),
  createElement: async () => ({ html: "", addClass: async () => {}, setInnerHTML: async function(html) { this.html = html; paints++; }, remove: async () => { root = null; } }),
};
async function getTurnWorkflowHUDMainDocument() { return page; }
async function bridgeFetch(path) { assert(path === "/upstream-failures", path); requests++; forkAfterBridgeFetch(path); return { failing }; }
const settle = async () => { for (let i = 0; i < 50; i++) await null; };
const click = async (x, y) => { for (const fn of Array.from(listeners.values())) await fn({ clientX: x, clientY: y }); };
` + extractArchiveCenterJSFunction(t, src, "escapeTurnWorkflowHUDHTML") + "\n" + src[start:end] + `
(async () => {
  const item = { kind: "embedding", provider: "custom", model: "m", count: 3, error: "404 <b>gone</b>", first_failed_at: "2026-12-27T00:00:00Z" };
  forkAfterBridgeFetch("/prepare-turn"); await settle();
  assert(requests === 1 && root === null && paints === 0, "nothing failing, nothing shown");
  forkAfterBridgeFetch("/health"); await settle();
  assert(requests === 1, "calls without models do not ask");
  forkAfterBridgeFetch("/admin/jobs/j1?since=2"); await settle();
  assert(requests === 1, "job polling is throttled");

  failing = [item];
  forkAfterBridgeFetch("/complete-turn"); await settle();
  assert(root && root.html.includes("upstreamFailure.embedding") && root.html.includes("404 &lt;b&gt;gone"), "card: " + (root && root.html));
  forkAfterBridgeFetch("/prepare-turn"); await settle();
  assert(paints === 1 && listeners.size === 1, "an unchanged card is not painted again");

  await click(400, 400);
  assert(root, "a click elsewhere closed the card");
  await click(109, 19);
  assert(root === null && listeners.size === 0, "the close button did not close it");
  forkAfterBridgeFetch("/prepare-turn"); await settle();
  assert(root === null, "a closed card came straight back");
  failing = [item, { kind: "llm", provider: "openai", model: "critic", count: 4, error: "401" }];
  forkAfterBridgeFetch("/prepare-turn"); await settle();
  assert(root && root.html.includes("upstreamFailure.llm") && !root.html.includes("upstreamFailure.embedding"), "another model still shows");

  failing = [];
  forkAfterBridgeFetch("/prepare-turn"); await settle();
  assert(root === null, "the card stays after the calls work");
  failing = [item];
  forkAfterBridgeFetch("/prepare-turn"); await settle();
  assert(root && root.html.includes("upstreamFailure.embedding"), "a new outage after a recovery shows");
  process.stdout.write("ok");
})().catch(err => { console.error(err.stack); process.exit(1); });
`
	cmd := exec.Command(nodePath, "-")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("failure card fixture failed: %v\n%s", err, out)
	}
}

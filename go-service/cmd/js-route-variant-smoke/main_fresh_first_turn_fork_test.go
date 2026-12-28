package main

import (
	"os/exec"
	"strings"
	"testing"
)

// The check for a chat's first turn asks no more than it needs to know.
func TestFreshFirstTurnStopsAtTheFirstSignOfAPast(t *testing.T) {
	script := extractArchiveCenterJSAsyncFunction(t, readArchiveCenterJS(t), "checkFreshFirstTurn") + `
const assert = require("assert");
let baseline, latest, pairs, asked;
const getSessionRoutingTurnBaseline = () => baseline ? { backendTurnAtRoute: baseline } : null;
const fetchBackendLatestTurnIndexForSession = async () => { asked.push("latest"); if (latest === null) throw new Error("off"); return latest; };
const resolveActiveChatCompletedTurnsForRoutingBaseline = async () => { asked.push("pairs"); return pairs; };
const safeCall = async (f, fallback) => { try { return await f(); } catch { return fallback; } };
(async () => {
  for (const [state, fresh, wanted] of [
    [[0, 0, 0, null], true, "latest,pairs"],
    [[0, null, 0, {}], true, "latest,pairs"],
    [[0, null, 2, {}], false, "latest,pairs"],
    [[0, 0, 2, {}], false, "latest,pairs"],
    [[0, 7, 0, {}], false, "latest"],
    [[3, 0, 0, {}], false, ""],
    [[0, 0, 0, { query: "q" }], false, ""],
    [[0, 0, 0, { packPriorityRequested: true }], false, ""],
  ]) {
    [baseline, latest, pairs] = state; asked = [];
    const got = await checkFreshFirstTurn("s", null, state[3]);
    assert.strictEqual(got.fresh, fresh, JSON.stringify(state));
    assert.strictEqual(asked.join(), wanted, JSON.stringify(state));
  }
  console.log("ok");
})().catch(e => { console.error(e); process.exit(1); });`
	out, err := exec.Command("node", "-e", script).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("%v: %s", err, out)
	}
}

package main

import (
	"os/exec"
	"strings"
	"testing"
)

// The user's message of a saved turn: what they wrote, the marker for an empty
// message, or nothing when it cannot be told.
func TestResolveTurnUserInput(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required")
	}
	script := extractArchiveCenterJSFunction(t, readArchiveCenterJS(t), "resolveTurnUserInput") + `
const AUTO_CONTINUE_USER_INPUT_MARKER = "[auto-continue]";
function shouldSkipUserInputPersistence(text) { return !text || text.startsWith("<junk>"); }
function isCanonicalHostUserInputText(text) { return !!text && !String(text).startsWith("<junk>"); }
function check(name, turn, expected) {
  const got = resolveTurnUserInput({ orchestration: null, finality: {}, rawInput: null, ...turn });
  const actual = [got.saved, got.source, got.actualEmpty].join("|");
  if (actual !== expected) throw new Error(name + ": " + actual + " instead of " + expected);
}
check("written", { orchestration: { _userInput: "hello" }, finality: { user_content: "other" } }, "hello||false");
check("host message", { orchestration: { _userInput: "<junk>" }, finality: { user_content: "hello" } }, "hello|before_request_host_user_anchor|false");
check("input hook", { orchestration: { _userInput: "<junk>" }, rawInput: { text: "hello" } }, "hello|raw_input_cache|false");
check("several messages", { orchestration: { _userInput: "two" }, finality: { user_content: "one\ntwo", user_message_refs: [1, 2] } }, "one\ntwo|before_request_host_user_anchor|false");
check("several messages, last one empty", { finality: { user_content: "one", user_message_refs: [1, 2] }, rawInput: { actualEmptyInput: true } }, "one|before_request_host_user_anchor|false");
check("empty by the input hook", { rawInput: { actualEmptyInput: true }, finality: { user_content: "previous" } }, "[auto-continue]|input_hook_empty|true");
check("empty by the request", { orchestration: { _actualEmptyUserInput: true } }, "[auto-continue]|before_request_empty_input|true");
check("unknown", { orchestration: { _userInput: "<junk>" } }, "||false");
`
	cmd := exec.Command(node, "-")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// The backend reads earlier turns from its own saved chat: a save must not
// carry the whole chat along.
func TestCompleteTurnBodyLeavesOutEarlierMessages(t *testing.T) {
	src := readArchiveCenterJS(t)
	body := extractArchiveCenterJSAsyncFunction(t, src, "buildCompleteTurnRequestBody")
	for _, marker := range []string{"context_messages: [],", "contextMessages.slice(-10)"} {
		if !strings.Contains(body, marker) {
			t.Fatalf("buildCompleteTurnRequestBody lacks %q", marker)
		}
	}
	if recovery := extractArchiveCenterJSFunction(t, src, "buildAcceptedFinalRecoveryPayload"); !strings.Contains(recovery, "slice(-10)") {
		t.Fatal("a turn kept for a retry stores the whole chat")
	}
}

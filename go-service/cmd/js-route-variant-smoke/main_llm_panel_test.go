package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The Publisher and Critic panels come from one function, so what each role
// shows is checked on the rendered page, not in the source.
func TestLlmPanelsRenderEachRolesOwnFields(t *testing.T) {
	nodePath := strings.TrimSpace(os.Getenv("ARCHIVE_CENTER_NODE_BINARY"))
	if nodePath == "" {
		var err error
		if nodePath, err = exec.LookPath("node"); err != nil {
			t.Skip("node is required to render the model panels")
		}
	}
	src := readArchiveCenterJS(t)
	script := `
const assert = require('node:assert/strict');
const DEFAULT_SETTINGS = {pluginMainTimeoutMs: 1, subLlmTimeoutMs: 2, pluginMainMaxCompletionTokens: 3, subLlmMaxCompletionTokens: 4, criticReferenceMaxChars: 5};
const t = key => key, escapeAttr = value => String(value ?? ''), renderLlmProviderOptions = value => '[provider ' + value + ']';
` + extractArchiveCenterJSFunction(t, src, "renderLlmPanel") + extractArchiveCenterJSFunction(t, src, "renderPublisherLlmPanel") + extractArchiveCenterJSFunction(t, src, "renderCriticLlmPanel") + `
const roles = [['pluginMain', renderPublisherLlmPanel, 'publisher', 1, 3, 0.7], ['subLlm', renderCriticLlmPanel, 'critic', 2, 4, 0.3]];
const selected = (html, id) => {
  const select = html.split('<select id="' + id + '">')[1].split('</select>')[0];
  return {all: [...select.matchAll(/<option value="([^"]+)"/g)].map(m => m[1]), on: [...select.matchAll(/<option value="([^"]+)" selected>/g)].map(m => m[1])};
};
for (const [key, render, label, timeout, tokens, temperature] of roles) {
  const other = key === 'subLlm' ? 'pluginMain' : 'subLlm';
  const html = render({[key + 'Provider']: 'mine', [other + 'Provider']: 'theirs', [key + 'ReasoningEffort']: 'max', [key + 'ClaudePromptCacheMode']: 'ephemeral_1h', [key + 'Temperature']: 0});
  for (const part of ['[provider mine]', '<input type="password" id="mo-' + key + 'ApiKey"', 'settings.label.' + label + 'Provider', 'settings.label.' + label + 'MaxCompletionTokens',
      '>Automatic 5 min</option>', '>Automatic 1 hour</option>', 'OpenAI-Compatible Service Tier', 'id="mo-' + key + 'Temperature" value="0"',
      'id="mo-' + key + 'TimeoutMs" value="' + timeout + '" min="5000" max="900000"', 'id="mo-' + key + 'MaxCompletionTokens" value="' + tokens + '"']) assert.ok(html.includes(part), key + ' panel lacks ' + part);
  assert.ok(!html.includes('mo-' + other) && !html.includes('theirs') && !html.includes('undefined'), key + ' panel mixes roles');
  assert.equal(html.includes('mo-criticReferenceMaxChars'), key === 'subLlm');
  assert.deepEqual(selected(html, 'mo-' + key + 'ReasoningEffort'), {all: ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'enable', 'disable'], on: ['max']});
  assert.deepEqual(selected(html, 'mo-' + key + 'ClaudePromptCacheMode'), {all: ['off', 'ephemeral_5m', 'ephemeral_1h'], on: ['ephemeral_1h']});
  assert.deepEqual(selected(html, 'mo-' + key + 'LlmGatewayServiceTier'), {all: ['standard', 'flex', 'priority'], on: ['standard']});
  assert.ok(render({}).includes('id="mo-' + key + 'Temperature" value="' + temperature + '"'));
}
`
	cmd := exec.Command(nodePath, "-")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("rendering the model panels failed: %v\n%s", err, out)
	}
}

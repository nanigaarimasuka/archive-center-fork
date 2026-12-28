package main

import (
	"strings"
	"testing"
)

// extractJSFunctionsForTest takes several functions out of the plugin.
func extractJSFunctionsForTest(t *testing.T, src string, names ...string) string {
	t.Helper()
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, extractArchiveCenterJSFunction(t, src, name))
	}
	return strings.Join(parts, "\n")
}

// extractBeforeRequestForTest takes the request hook out of the plugin, with the
// steps it is made of. What has tests of its own is left empty.
func extractBeforeRequestForTest(t *testing.T, src string) string {
	t.Helper()
	return extractArchiveCenterJSAsyncFunction(t, src, "onBeforeRequest") + "\n" +
		extractJSFunctionsForTest(t, src, "finishFailedBeforeRequestPreparation",
			"rememberPreparedTurn", "notePrepareTurnBridgeHealth", "recordEmptyOrchestration", "traceOrchestration",
			"compareInjectionWithBackend", "traceInjection", "showInjectionInTransparency", "recordInjectionActivity",
			"injectContextIntoRequest", "noteSkippedInjection", "traceFinalPayload") + `
function recordHostDiagnostic(event) {}
function observeTurnWorkflowHUDTiming() {}
function startRisuModelBridge() {}`
}

// extractExplorerEntitiesForTest takes the entity view with its four lists.
func extractExplorerEntitiesForTest(t *testing.T, src string) string {
	t.Helper()
	return extractJSFunctionsForTest(t, src, "renderExplorerEntities", "renderEntityCharacters", "renderEntityLocations", "renderEntityItems", "renderEntityMemories")
}

// extractExplorerSectionForTest takes the archive view with its tools.
func extractExplorerSectionForTest(t *testing.T, src string) string {
	t.Helper()
	return extractJSFunctionsForTest(t, src, "renderExplorerSection", "renderSessionNormalizePanel", "renderReindexPanel",
		"renderActiveChatRescanPanel", "renderRescanPanel", "renderHypaImportPanel")
}

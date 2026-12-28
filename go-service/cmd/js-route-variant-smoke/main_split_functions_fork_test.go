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
	var steps strings.Builder
	for _, name := range []string{"readBeforeRequestMessages", "bindBackendRuntimeConfig", "checkFreshFirstTurn"} {
		steps.WriteString(extractArchiveCenterJSAsyncFunction(t, src, name) + "\n")
	}
	return extractArchiveCenterJSAsyncFunction(t, src, "onBeforeRequest") + "\n" + steps.String() +
		extractJSFunctionsForTest(t, src, "finishFailedBeforeRequestPreparation",
			"rememberPreparedTurn", "notePrepareTurnBridgeHealth", "recordEmptyOrchestration", "traceOrchestration",
			"compareInjectionWithBackend", "traceInjection", "showInjectionInTransparency", "recordInjectionActivity",
			"injectContextIntoRequest", "noteSkippedInjection", "traceFinalPayload",
			"replaySameRequestRetry", "skipPostOutputSecondaryRequest", "deferCurrentInput",
			"backfillCompletedTurnsInBackground", "logBeforeRequestInput",
			"recordBeforeRequestFailure") + `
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

// extractFailedQueueDrainForTest takes the retry of one queued item, with the
// steps it is made of.
func extractFailedQueueDrainForTest(t *testing.T, src string) string {
	t.Helper()
	parts := []string{extractJSFunctionsForTest(t, src, "takeRetryableFailedQueueItem", "outcomeOfCompletedTurnRequest", "showRecoveredFailedQueueItem")}
	for _, name := range []string{"resendFailedQueueItem", "resendQueuedCompleteTurn", "keepFailedQueueIncident", "drainOneFailedQueueItem"} {
		parts = append(parts, extractArchiveCenterJSAsyncFunction(t, src, name))
	}
	// Their own fixtures cover when an answer asks for a new key.
	return strings.Join(parts, "\n") + "\nfunction completeTurnNeedsFreshReconciliationRetry() { return false; }"
}

// extractPendingCompleteTurnForTest takes the turn that waits for the chat to
// confirm it, with the steps of sending it again.
func extractPendingCompleteTurnForTest(t *testing.T, src string) string {
	t.Helper()
	parts := []string{extractJSFunctionsForTest(t, src, "showPendingCompleteTurn", "endPendingCompleteTurn")}
	for _, name := range []string{"keepPendingCompleteTurnWaiting", "pendingCompleteTurnIsStillOpen", "retryPendingReconciliation",
		"acceptPendingCompleteTurn", "moveUnsentCompleteTurnToFailedQueue", "resumePendingCompleteTurn", "queuePendingCompleteTurnPayload"} {
		parts = append(parts, extractArchiveCenterJSAsyncFunction(t, src, name))
	}
	return strings.Join(parts, "\n")
}

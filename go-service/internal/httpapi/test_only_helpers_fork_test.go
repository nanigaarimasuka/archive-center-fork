package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/dto"
	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// The functions of this file are used by tests only.

func (l *completeTurnRequestLedger) begin(key string) (*completeTurnRequestEntry, bool) {
	entry, owner, _ := l.beginWithFingerprint(key, "")
	return entry, owner
}

func (l *completeTurnRequestLedger) finish(key string, response completeTurnRecordedResponse) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry := l.entries[key]
	if entry == nil || entry.finished {
		return
	}
	entry.response = response
	entry.finished = true
	close(entry.done)
	if completeTurnRecordedResponseAllowsWholeRequestRetry(response) {
		delete(l.entries, key)
	}
}

func performProxyPluginMain(ctx context.Context, req dto.ProxyPluginMainRequest) (map[string]any, int, error) {
	return performProxyPluginMainWithRetryBudget(ctx, req, nil)
}

func performProxyPluginMainWithPolicy(ctx context.Context, req dto.ProxyPluginMainRequest, policy proxyRequestPolicy) (map[string]any, int, error) {
	return performProxyPluginMainWithRetryBudgetAndPolicy(ctx, req, nil, policy)
}

func performProxyPluginMainWithRetryBudget(ctx context.Context, req dto.ProxyPluginMainRequest, retryBudget *llmRetryBudget) (map[string]any, int, error) {
	return callProxyProviderWithPolicy(ctx, req, proxyRequestPolicy{}, retryBudget)
}

func (s *Server) buildSessionReferenceRecall(ctx context.Context, sid, query string, limit int, clientMeta map[string]any) referenceRecallResult {
	return s.buildSessionReferenceRecallWithMessages(ctx, sid, query, limit, clientMeta, nil)
}

func (s *Server) buildSessionReferenceRecallWithMessages(ctx context.Context, sid, query string, limit int, clientMeta map[string]any, messages []map[string]any) referenceRecallResult {
	return s.buildSessionReferenceRecallWithSceneContext(ctx, sid, query, limit, clientMeta, messages, referenceCoverageSceneContext{})
}

func stageSourceDiscoveryCandidates(ctx context.Context, ref store.ReferenceLibraryStore, jobID, workID, continuityID string, candidates []map[string]any) (map[string]int, error) {
	return persistSourceDiscoveryCandidates(ctx, ref, jobID, workID, continuityID, candidates, false, nil)
}

// admitCriticInteractionLanes is an observation/admission boundary. It does
// not construct relationship current/history state; that remains a later
// relationship-state owner.
func admitCriticInteractionLanes(raw map[string]any, userInput, assistantContent string) (map[string]any, map[string]any) {
	return admitCriticInteractionLanesWithTrustedIdentities(raw, userInput, assistantContent, nil)
}

func completeTurnMemorySearchText(summary string, extraction map[string]any, content string) memorySearchTextBuild {
	if summary == "" {
		summary = memorySummaryFromParsed(extraction)
	}
	evidence := memorySearchEvidenceFromExtraction(extraction, content)
	aliases := memorySearchAliasesFromExtraction(extraction)
	languageContext := completeTurnLanguageContextFromExtraction(extraction)
	return buildMemorySearchText(summary, evidence, aliases, languageContext)
}

func memorySearchEvidenceFromExtraction(extraction map[string]any, content string) []string {
	out := []string{}
	for _, excerpt := range memorySearchStringValues(extraction["evidence_excerpts"]) {
		if clean := groundedMemorySearchEvidence(excerpt, content); clean != "" {
			out = appendUniqueMemorySearchText(out, clean)
		}
	}
	return out
}

func groundedMemorySearchEvidence(excerpt string, content string) string {
	text := strings.TrimSpace(excerpt)
	if text == "" {
		return ""
	}
	turn := strings.TrimSpace(content)
	if turn == "" {
		return text
	}
	compactText := strings.Join(strings.Fields(text), " ")
	compactTurn := strings.Join(strings.Fields(turn), " ")
	if compactText == "" || compactText == compactTurn {
		return ""
	}
	if !strings.Contains(turn, text) && !strings.Contains(compactTurn, compactText) {
		return ""
	}
	return text
}

func releasePublicMemoryProjectionCache() {
	publicMemoryProjectionCache.InvalidateAll()
}

// processMemoryVectorOutboxOnce is the production MariaDB-to-vector
// orchestrator. MariaDB completion is authoritative: a provider success is
// compensated or left behind a queued delete if the source fence changes
// before commit.
func (s *Server) processMemoryVectorOutboxOnce(
	ctx context.Context,
	leaseOwner string,
	now time.Time,
	leaseDuration time.Duration,
) (memoryVectorProcessResult, error) {
	results, err := s.processMemoryVectorOutboxGroup(ctx, leaseOwner, now, leaseDuration)
	if len(results) == 0 {
		return memoryVectorProcessResult{}, err
	}
	return results[0], err
}

func (s *Server) processMemoryVectorOutboxGroup(
	ctx context.Context,
	leaseOwner string,
	_ time.Time,
	leaseDuration time.Duration,
) ([]memoryVectorProcessResult, error) {
	if s == nil || s.Store == nil {
		return nil, store.ErrNotEnabled
	}
	items, err := s.claimMemoryVectorGroup(ctx, leaseOwner, leaseDuration, "")
	if err != nil || len(items) == 0 {
		return nil, err
	}
	return s.processClaimedMemoryVectorGroup(ctx, items, leaseOwner, leaseDuration)
}

func (s *Server) processMemoryVectorOutboxBatch(
	ctx context.Context,
	leaseOwner string,
	now time.Time,
	leaseDuration time.Duration,
	limit int,
) []memoryVectorProcessResult {
	capacity := limit
	if capacity < 0 {
		capacity = 0
	}
	results := make([]memoryVectorProcessResult, 0, capacity)
	seen := map[int64]struct{}{}
	for limit <= 0 || len(results) < limit {
		groupResults, err := s.processMemoryVectorOutboxGroup(ctx, leaseOwner, time.Now().UTC(), leaseDuration)
		if err != nil || len(groupResults) == 0 {
			break
		}
		appended := 0
		for _, result := range groupResults {
			if !result.Processed {
				continue
			}
			if result.OutboxID > 0 {
				if _, duplicate := seen[result.OutboxID]; duplicate {
					continue
				}
				seen[result.OutboxID] = struct{}{}
			}
			results = append(results, result)
			appended++
		}
		if appended == 0 {
			break
		}
	}
	return results
}

func materializedMemoryVectorDocumentJSON(document vector.VectorDocument) (string, error) {
	if strings.TrimSpace(document.ID) == "" || strings.TrimSpace(document.ChatSessionID) == "" {
		return "", fmt.Errorf("materialized vector identity is required")
	}
	if len(document.Embedding) == 0 {
		return "", fmt.Errorf("materialized vector embedding is required")
	}
	encoded, err := json.Marshal(document)
	return string(encoded), err
}

func narrativeCurrentStateSupersedesOpenArtifact(values []store.StatusCurrentValue, sourceTurn int, text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	return narrativeClosedGoalsSupersedeArtifact(narrativeClosedGoals(narrativeCurrentStateViews(values)), sourceTurn, text)
}

// Supplemental searches consume the same source candidates, without producing
// an unused final delivery plan, display blocks or final-delivery diagnostics.
func buildPrepareTurnSupplementCandidates(input prepareTurnAssemblyInput) ([]prepareTurnPriorityMemoryCandidate, []prepareTurnPriorityTurnSummaryCandidate) {
	out := buildPrepareTurnAssembly(input, false)
	return multiAgentCandidatePool(&out)
}

func prepareTurnCharacterMemoryLines(support map[string]any, class string) []string {
	lines := []string{}
	for _, raw := range outputFidelityLineageSlice(support["eligible_items"]) {
		item := mapFromAny(raw)
		if extractionStringFromAny(item["class"]) != class {
			continue
		}
		if line := strings.TrimSpace(extractionStringFromAny(item["text"])); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// matchingTokens returns the ids of tokens that name subject. Candidates come
// from the indexes; each is confirmed with the original predicate.
func (index *prepareTurnStateMentionIndex) matchingTokens(subject string) []int {
	return index.matchingTokensFor(subject, newPrepareTurnSubjectKeys(subject))
}

// newPrepareTurnMeaning returns the meaning of parts joined by "\n", shared
// with any live meaning of the same text. The caller keeps it alive for as
// long as its token may be read (a form holds it).
func newPrepareTurnMeaning(parts []string) *prepareTurnMeaning {
	return newPrepareTurnReadingMeaning(prepareTurnReadingValues{own: parts})
}

func prepareTurnMemoryLaneLines(selection prepareTurnMemoryLaneSelection, languageContext map[string]any, canonicalMemories []store.Memory, perspectiveContextArg ...map[string]any) ([]string, map[string]any) {
	return prepareTurnMemoryLaneLinesPrepared(selection, languageContext, canonicalMemories, nil, perspectiveContextArg...)
}

func buildPrepareTurnProtectedDeliveryGroups(selection prepareTurnMemoryLaneSelection, canonicalMemories ...store.Memory) (map[string][]prepareTurnProtectedDeliveryGroup, map[string]bool) {
	return buildPrepareTurnProtectedDeliveryGroupsPrepared(selection, nil, canonicalMemories...)
}

// Recalled descriptions keep the stored state of the named subject beside them,
// even when the input describes the subject indirectly. This is reading context:
// source identity, observation time and the canonical state owner stay unchanged.
func prepareTurnAttachCurrentStateContext(out *prepareTurnInjectionAssembly, values []store.StatusCurrentValue, clock map[string]any) {
	prepareTurnAttachCurrentStatePlan(out, newPrepareTurnCurrentStatePlan(narrativeCurrentStateViews(values), out.PriorityEntityAliases, clock))
}

// Interpret only source-linked metadata already admitted to this request. The
// helper neither reads additional records nor rewrites the historical text.
func prepareTurnAttachTemporalContext(out *prepareTurnInjectionAssembly, clock map[string]any) {
	prepareTurnAttachTemporalContextWith(out, clock, nil)
}

func prepareTurnMemoryCandidateRow(c prepareTurnPriorityMemoryCandidate, order int, ref string) prepareTurnMemoryReadingRow {
	return prepareTurnMemoryCandidateRowWithPlain(c, order, ref, "- "+c.RenderedText)
}

// prepareTurnMemoryCandidateRowWithPlain takes the row's plain line, "- "
// followed by the rendered text, when the caller already has it.
func prepareTurnMemoryCandidateRowWithPlain(c prepareTurnPriorityMemoryCandidate, order int, ref, plain string) prepareTurnMemoryReadingRow {
	var parts []*prepareTurnMemoryFormPart
	if c.Minimum != nil {
		parts = prepareTurnMemoryDeliveryParts(c.Minimum.Parts)
	}
	return prepareTurnMemoryCandidateRowWithParts(c, order, ref, plain, parts)
}

func prepareTurnPrioritySemanticFactsFromAny(value any) []prepareTurnPrioritySemanticFact {
	switch typed := value.(type) {
	case []prepareTurnPrioritySemanticFact:
		return append([]prepareTurnPrioritySemanticFact(nil), typed...)
	case []*prepareTurnPrioritySemanticFact:
		out := make([]prepareTurnPrioritySemanticFact, 0, len(typed))
		for _, item := range typed {
			if item != nil {
				out = append(out, *item)
			}
		}
		return out
	default:
		return nil
	}
}

func prepareTurnPriorityRelevance(query, text string) float64 {
	return prepareTurnPriorityRelevanceScorer(nil, query)(text)
}

func prepareTurnPriorityQuerySetRelevance(queries []string, fallbackQuery, text string) float64 {
	return prepareTurnPriorityRelevanceScorer(queries, fallbackQuery)(text)
}

// termList is the terms in order, whether held or named by parts.
func (t prepareTurnPriorityLexicalText) termList() []prepareTurnPriorityLexicalTerm {
	if t.parts == nil {
		return t.terms
	}
	out := []prepareTurnPriorityLexicalTerm{}
	seen := map[int32]bool{}
	for _, part := range t.parts {
		for _, id := range part.termIDs {
			if !seen[id] {
				seen[id] = true
				out = append(out, t.lexicon.terms[id])
			}
		}
	}
	return out
}

func prepareTurnPriorityOverlapCount(queryTerms []string, text string) int {
	textTerms := prepareTurnRecallTerms(text)
	overlap := 0
	for _, queryTerm := range queryTerms {
		matched := false
		for _, textTerm := range textTerms {
			if queryTerm == textTerm || prepareTurnPriorityInflectedNonASCIIMatch(queryTerm, textTerm) {
				matched = true
				break
			}
		}
		if matched {
			overlap++
		}
	}
	return overlap
}

func prepareTurnPriorityInflectedNonASCIIOverlapCount(queryTerms []string, text string) int {
	textTerms := prepareTurnRecallTerms(text)
	overlap := 0
	for _, queryTerm := range queryTerms {
		for _, textTerm := range textTerms {
			if prepareTurnPriorityInflectedNonASCIIMatch(queryTerm, textTerm) {
				overlap++
				break
			}
		}
	}
	return overlap
}

func prepareTurnPrioritySurfaceMatches(query, surface string) bool {
	query = strings.TrimSpace(query)
	surface = strings.TrimSpace(surface)
	if query == "" || surface == "" {
		return false
	}
	if prepareTurnRecallContainsAnchor(query, surface) || prepareTurnRecallContainsAnchor(surface, query) {
		return true
	}
	terms := prepareTurnDistinctiveRecallTerms(surface)
	if len(terms) == 0 {
		terms = prepareTurnRecallTerms(surface)
	}
	return prepareTurnPriorityOverlapCount(terms, query) > 0
}

func prepareTurnMemoryRecallEvidence(query string, item store.Memory) prepareTurnRecallEvidence {
	return prepareTurnMemoryRecallMatcher(query)(prepareTurnPrepareRecallMemory(item))
}

func prepareTurnSharedRecallPhrase(query, text string) bool {
	pairs := prepareTurnRecallPhrasePairs(query)
	for pair := range prepareTurnRecallPhrasePairs(text) {
		if pairs[pair] {
			return true
		}
	}
	return false
}

func prepareTurnRecallRequiredOverlap(queryTerms []string, candidateText string) int {
	return prepareTurnRecallRequiredOverlapWith(len(queryTerms), len(prepareTurnDistinctiveRecallTerms(candidateText)))
}

func selectPrepareTurnMemoryLanes(memories []store.Memory, query string, topK int) prepareTurnMemoryLaneSelection {
	return selectPrepareTurnMemoryLanesWithVector(memories, query, topK, nil)
}

func selectPrepareTurnMemoryLanesWithVector(memories []store.Memory, query string, topK int, vectorShadow map[string]any, directlyReferencedEntityGroups ...[]string) prepareTurnMemoryLaneSelection {
	return selectPrepareTurnMemoryLanesWithVectorHydrationSource(memories, memories, query, topK, vectorShadow, directlyReferencedEntityGroups...)
}

func selectPrepareTurnMemoryLanesWithVectorHydrationSource(memories, vectorHydrationMemories []store.Memory, query string, topK int, vectorShadow map[string]any, directlyReferencedEntityGroups ...[]string) prepareTurnMemoryLaneSelection {
	return selectPrepareTurnMemoryLanesWithPreparedRecall(memories, vectorHydrationMemories, query, topK, vectorShadow, nil, directlyReferencedEntityGroups...)
}

func prepareTurnDirectEntityMemoryOwners(rawUserInput string, owners []store.ProtagonistEntityMemoryOwner) []store.ProtagonistEntityMemoryOwner {
	return prepareTurnDirectEntityMemoryOwnersWithAliases(rawUserInput, owners, nil)
}

func filterPrepareTurnEntityRecollections(rawUserInput string, memories []store.Memory, activeStates []store.ActiveState, canonicalLayers []store.CanonicalStateLayer, pendingThreads []store.PendingThread, personaEntries []store.PersonaMemoryEntry, characterPrivateMemories *[]store.ProtagonistEntityMemory, chatLogGroups ...[]store.ChatLog) map[string]any {
	return filterPrepareTurnEntityRecollectionsWithAliases(rawUserInput, memories, activeStates, canonicalLayers, pendingThreads, personaEntries, characterPrivateMemories, nil, chatLogGroups...)
}

func (p *prepareTurnRequestPreparation) sourceSeedKey(seed prepareTurnPriorityFactSeed, query string) prepareTurnSourceTemplateKey {
	return prepareTurnSourceSeedKeyWith(seed, query, p.readingFingerprint(seed.Fact.Reading))
}

func callProxyProvider(ctx context.Context, req dto.ProxyPluginMainRequest) (map[string]any, int, error) {
	return callProxyProviderWithPolicy(ctx, req, proxyRequestPolicy{}, nil)
}

// ValidateProxyEndpoint returns an error if the endpoint URL is disallowed.
// This replicates the 0.8 _proxy_validate_endpoint behavior.
func ValidateProxyEndpoint(endpoint string) error {
	return ValidateProxyEndpointForProvider(endpoint, "")
}

func buildCompleteTurnCriticPrompt(sid string, turnIndex int, userInput string, assistantContent string, contextMessages []map[string]any, _ *map[string]any, archiveLedger ...map[string]any) string {
	return buildCompleteTurnCriticPromptWithLanguageContext(sid, turnIndex, userInput, assistantContent, contextMessages, nil, nil, archiveLedger...)
}

func quarantineCriticPerspectiveClaimsFromObjectiveLanes(extraction map[string]any) int {
	claims := excludeValidatedPublicCriticPerspectiveClaims(criticPerspectiveClaims(extraction), extraction)
	return quarantineCriticPerspectiveClaimsFromObjectiveLanesUsingClaims(extraction, claims)
}

func memoryAdmissionHasHolderScopedPerspectiveContent(extraction map[string]any) bool {
	if len(extraction) == 0 {
		return false
	}
	if len(sliceFromAny(extraction["belief_updates"])) > 0 {
		return true
	}
	for _, key := range []string{
		"relationship_observations",
		"interaction_boundaries",
		"habit_observations",
		"character_profile_observations",
		"voice_observations",
		"user_interaction_profile",
		"rp_character_profile",
	} {
		if len(sliceFromAny(extraction[key])) > 0 {
			return true
		}
	}
	for _, raw := range sliceFromAny(extraction["subjective_entity_memories"]) {
		item := mapFromAny(raw)
		if boolFromAny(item["secret_guard"]) ||
			stringSliceContains(stringsFromAny(item["tags"]), "protected_secret") ||
			stringSliceContains(stringsFromAny(item["tags"]), "protected_identity") {
			continue
		}
		return true
	}
	return false
}

func memoryAdmissionResultHash(
	sourceRevision string,
	extraction map[string]any,
	derivationVersion string,
	extractorVersion string,
	indexVersion string,
) string {
	return memoryAdmissionResultHashFromCanonicalJSON(
		sourceRevision,
		memoryAdmissionCanonicalResultJSON(extraction),
		derivationVersion,
		extractorVersion,
		indexVersion,
	)
}

func (g adminVectorGaps) empty() bool {
	return g.MissingCount == 0 && len(g.OrphanIDs) == 0
}

package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"

	archivebridge "github.com/risulongmemory/archive-center-go/internal/archive"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

func prepareTurnVectorRetrievalMethodStatus(vectorShadow map[string]any, selectedCount int) map[string]any {
	status := "unavailable"
	reason := "not_configured"
	switch strings.TrimSpace(stringFromMap(vectorShadow, "memory_search_result")) {
	case "ok":
		status = "ready"
		reason = ""
	case "not_found":
		status = "empty"
		reason = "not_found"
	case "error":
		status = "failed"
		reason = "search_failed"
	case "err_not_enabled":
		reason = "not_enabled"
	default:
		if strings.TrimSpace(stringFromMap(vectorShadow, "status")) == "degraded" {
			status = "failed"
			reason = "readiness_or_embedding_failed"
		} else if strings.TrimSpace(stringFromMap(vectorShadow, "search_skipped_reason")) != "" {
			status = "skipped"
			reason = "search_not_attempted"
		}
	}
	revisionCheckFailedCount := intFromAny(mapFromAny(vectorShadow["memory_source_revision_filter"])["dropped_check_error"], 0)
	if revisionCheckFailedCount > 0 {
		status = "failed"
		if selectedCount > 0 {
			status = "partial"
		}
		reason = "source_revision_check_failed"
	}
	return map[string]any{
		"status":                             status,
		"reason_code":                        nilIfEmpty(reason),
		"candidate_count":                    intFromAny(vectorShadow["memory_search_result_count"], len(prepareTurnVectorMemorySearchResultMaps(vectorShadow))),
		"selected_count":                     selectedCount,
		"source_revision_check_failed_count": revisionCheckFailedCount,
	}
}

// These inputs live only inside one prepare request. Public perspective data is
// separate from stored state and Go's selection policy; none is a wire DTO.
type prepareTurnAssemblyInput struct {
	Measurement                  *prepareTurnMeasurement
	Memories                     []store.Memory
	Triples                      []store.KGTriple
	Evidence                     []store.DirectEvidence
	ChatLogs                     []store.ChatLog
	Storylines                   []store.Storyline
	WorldRules                   []store.WorldRule
	CharacterStates              []store.CharacterState
	PendingThreads               []store.PendingThread
	CanonicalLayers              []store.CanonicalStateLayer
	EpisodeSummaries             []store.EpisodeSummary
	ResumePack                   *store.ResumePack
	PersonaEntries               []store.PersonaMemoryEntry
	CharacterPrivateMemories     []store.ProtagonistEntityMemory
	TopK, MaxChars               int
	UserInput, Profile           string
	Documents                    func() []map[string]any // built while the assembly runs; nil: none
	VectorTrace, LanguageContext map[string]any
	ProtectedSecretBudgetChars   int
	knowledgeIndex               *prepareTurnKnowledgeIndexCache
	BudgetMode                   string
	Budgets                      map[string]int
	Perspective                  *prepareTurnAssemblyPerspective
	Common                       *prepareTurnAssemblyCommon
	RawTurnsInRequestFrom        int
	ResolvedThreads              []store.PendingThread
	OverflowMinRelevance         *float64
	// LeanItems leaves out what only debug mode shows.
	LeanItems bool
	// SingleSelection is set when no AI preprocessing chooses again from the
	// candidates, so that no copy of them has to be kept.
	SingleSelection bool
	// RecallMemories are analyses made ahead of the assembly, if any.
	RecallMemories map[prepareTurnMemoryKey]prepareTurnRecallMemory `json:"-"`
}

// Immutable source projections shared only by the initial assembly and searches
// of one request. Query-dependent recall, scoring and delivery remain separate.
type prepareTurnAssemblyCommon struct {
	GeneralMemories []store.Memory
	PublicTrace     map[string]any
	Evidence        []store.DirectEvidence
	BlockedEvidence map[int64]bool
	KnownNames      []string
	RecallMemories  map[prepareTurnMemoryKey]prepareTurnRecallMemory `json:"-"`
	ThreadRelations []memoryRelationRecord                           `json:"-"`
	KGRelations     []memoryRelationRecord                           `json:"-"`
}

func prepareTurnCommonAssemblySources(input prepareTurnAssemblyInput) *prepareTurnAssemblyCommon {
	defer input.Measurement.start("assembly.source_preparation").end()
	c := &prepareTurnAssemblyCommon{}
	c.ThreadRelations = readMemoryRelations(memoryRelationInput{Threads: input.PendingThreads}).Records
	c.KGRelations = readMemoryRelations(memoryRelationInput{Triples: input.Triples}).Records
	c.GeneralMemories, c.PublicTrace = projectPrepareTurnGeneralMemories(input.Memories)
	c.Evidence, c.BlockedEvidence = filterPrepareTurnPerspectiveScopedEvidence(input.Evidence, input.Memories)
	for _, state := range input.CharacterStates {
		c.KnownNames = append(c.KnownNames, state.CharacterName)
	}
	for _, memory := range input.CharacterPrivateMemories {
		c.KnownNames = append(c.KnownNames, prepareTurnMemoryOwnerLabel(memory.OwnerEntityKey, memory.OwnerEntityName))
	}
	c.RecallMemories = prepareTurnRecallMemories(c.GeneralMemories, input.RecallMemories)
	for _, memory := range c.GeneralMemories {
		c.KnownNames = append(c.KnownNames, prepareTurnMemoryCharacterAnchors(memory)...)
	}
	c.KnownNames = append(c.KnownNames, prepareTurnCanonicalKnownCharacterNames(input.CanonicalLayers)...)
	return c
}

// prepareTurnRecallMemories analyzes memories for recall; known holds analyses
// made earlier in the request.
func prepareTurnRecallMemories(memories []store.Memory, known map[prepareTurnMemoryKey]prepareTurnRecallMemory) map[prepareTurnMemoryKey]prepareTurnRecallMemory {
	recall := make([]prepareTurnRecallMemory, len(memories))
	prepareTurnParallelFor(len(recall), func(i int) {
		prepared, ok := known[prepareTurnMemoryKeyOf(memories[i])]
		if !ok {
			prepared = prepareTurnPrepareRecallMemory(memories[i])
		}
		recall[i] = prepared
	})
	out := make(map[prepareTurnMemoryKey]prepareTurnRecallMemory, len(memories))
	for i, memory := range memories {
		out[prepareTurnMemoryKeyOf(memory)] = recall[i]
	}
	return out
}

type prepareTurnAssemblyPerspective struct {
	Public                                        map[string]any
	NarrativeValues                               []store.StatusCurrentValue
	ReversibleValues                              []store.StatusCurrentValue
	StoryClock                                    map[string]any
	BodyTracking                                  *prepareTurnBodyTrackingContext
	ActiveStates                                  []store.ActiveState
	CharacterText                                 string
	CharacterSeeds                                []prepareTurnPriorityFactSeed
	CharacterProtectedUnits                       map[string]store.PreciseMemoryUnit
	CharacterCount                                int
	InteractionPublicText, InteractionGuardedText string
	InteractionCount                              int
	InteractionItems                              []any
	CharacterMemory, EntityAliases                map[string]any
	Selection                                     prepareTurnMemorySelectionContext
}

type prepareTurnMemorySelectionContext struct {
	BudgetMode         string
	Budgets            map[string]int
	PriorityEnabled    bool
	MaxItems           int
	CoreObjectiveLimit *int
	Query, QuerySource string
	QuerySet           []string
	CurrentTurn        int
	SemanticFacts      []prepareTurnPrioritySemanticFact
	PreciseVectorTrace any
}

func buildPrepareTurnInjectionAssemblyWithBudget(input prepareTurnAssemblyInput) prepareTurnInjectionAssembly {
	return buildPrepareTurnAssembly(input, true)
}

// Supplemental searches consume the same source candidates, without producing
// an unused final delivery plan, display blocks or final-delivery diagnostics.
func buildPrepareTurnSupplementCandidates(input prepareTurnAssemblyInput) ([]prepareTurnPriorityMemoryCandidate, []prepareTurnPriorityTurnSummaryCandidate) {
	out := buildPrepareTurnAssembly(input, false)
	return multiAgentCandidatePool(&out)
}

func buildPrepareTurnAssembly(input prepareTurnAssemblyInput, assembleDelivery bool) prepareTurnInjectionAssembly {
	run := &prepareTurnAssembly{input: input}
	defer run.input.Measurement.start("assembly.initial_candidates").end()
	run.takeInput()
	defer run.waitForKnowledgeIndex()
	run.startOutput()
	run.buildQueries()
	run.addMemories()
	run.addKnowledge()
	run.addStorylines()
	run.addWorldRules()
	run.addCharacters()
	run.addPendingThreads()
	run.addSummaries()
	run.addRecollections()
	run.addCurrentStates()
	run.prepareSourceContext()
	run.prepareSupplement()
	run.setDeliveryBudget()
	if !assembleDelivery {
		if run.deliveryBudgetContext.PriorityEnabled {
			prepareTurnResolvePrioritySourcePool(&run.out, strings.TrimSpace(run.priorityMemoryQuery), prepareTurnPriorityQuerySetFromAny(run.priorityMemoryQuerySet), run.deliveryBudgetContext.CurrentTurn, append([]prepareTurnPrioritySemanticFact(nil), run.deliveryBudgetContext.SemanticFacts...))
		}
		return run.finish()
	}
	run.deliver()
	run.countResults()
	return run.finish()
}

func buildBudgetDecisions(docs []map[string]any, maxChars, recallLimit int) map[string]any {
	status := "ready"
	if len(docs) == 0 {
		status = "off"
	}
	recallLimit = prepareTurnRecallLimit(recallLimit)

	globalCap := prepareTurnTextBudget(maxChars)

	canonHardFloor := 120
	policy := q3PacketBudgetPolicy()
	if caps, ok := policy["budget_caps"].(map[string]any); ok {
		if v, ok := caps["canon_hard_floor"].(int); ok && v > 0 {
			canonHardFloor = v
		}
	}

	intentDefs := []struct {
		name  string
		tiers []string
	}{
		{"scene", []string{"memory", "episode", "chapter"}},
		{"callback", []string{"arc", "saga", "memory"}},
		{"resume", []string{"chapter", "arc", "saga"}},
		{"canon", []string{"memory", "episode", "arc"}},
	}

	intentCapRatios := map[string]float64{
		"scene":    0.40,
		"callback": 0.25,
		"resume":   0.20,
		"canon":    0.15,
	}

	decisions := []map[string]any{}
	globalSelectedChars := 0
	canonSelectedChars := 0
	reasonCounts := map[string]int{"tier_cap": 0}
	for _, def := range intentDefs {
		capChars := int(float64(globalCap) * intentCapRatios[def.name])

		candidates := []map[string]any{}
		for _, doc := range docs {
			tier, _ := doc["tier"].(string)
			for _, allowed := range def.tiers {
				if tier == allowed {
					candidates = append(candidates, doc)
					break
				}
			}
		}

		runningTotal := 0
		for i, cand := range candidates {
			id, _ := cand["document_id"].(string)
			text, _ := cand["text"].(string)
			tier, _ := cand["tier"].(string)
			charCost := len([]rune(text))

			decision := "selected"
			reason := "tier_match_selected"
			if i >= recallLimit {
				decision = "dropped"
				reason = "tier_cap_exceeded"
				reasonCounts["tier_cap"]++
			} else {
				runningTotal += charCost
				globalSelectedChars += charCost
				if def.name == "canon" {
					canonSelectedChars += charCost
				}
			}

			decisions = append(decisions, map[string]any{
				"intent":              def.name,
				"tier":                tier,
				"document_id":         id,
				"decision":            decision,
				"reason":              reason,
				"cap_scope":           def.name,
				"char_cost":           charCost,
				"running_total_chars": runningTotal,
				"cap_chars":           capChars,
			})
		}
	}

	return map[string]any{
		"version":                    "t1c.v1",
		"mode":                       "read_only_surface",
		"status":                     status,
		"decision_count":             len(decisions),
		"decisions":                  decisions,
		"global_cap_chars":           globalCap,
		"global_selected_chars":      globalSelectedChars,
		"canon_floor_reserved_chars": canonHardFloor,
		"canon_selected_chars":       canonSelectedChars,
		"reason_counts":              reasonCounts,
		"source_mapping":             "recall_result.intent_execution_shadow.budget_enforcement",
		"source_event":               "budget_enforcement",
		"source_counters":            []string{"decision_count", "global_cap_chars", "global_selected_chars", "canon_floor_reserved_chars", "canon_selected_chars", "reason_counts"},
	}
}

func buildHierarchyEscapeHatch(support archivebridge.ScopedVerbatimSupport) map[string]any {
	status := "inactive"
	reason := "no_direct_evidence_support"
	if support.Active {
		status = "active"
		reason = "support_route_available"
	}
	return map[string]any{
		"status":        status,
		"route":         "scoped_verbatim_support",
		"reason":        reason,
		"support_count": support.Count,
	}
}

func addPrepareTurnBlock(out *prepareTurnInjectionAssembly, label, source, text string, count, budget int) {
	text = strings.TrimSpace(text)
	if text == "" || budget <= 0 {
		return
	}
	out.Blocks = append(out.Blocks, prepareTurnInjectionBlock{
		Label:   label,
		Text:    text,
		Source:  source,
		Count:   count,
		Budget:  budget,
		Trimmed: false,
	})
	switch label {
	case "memory":
		out.MemoryText = text
	case "kg":
		out.KGText = text
	case "fallback":
		out.FallbackText = text
	case "episode":
		out.EpisodeText = text
	case "chapter":
		out.ChapterText = text
	case "arc":
		out.ArcText = text
	case "saga":
		out.SagaText = text
	case "storyline":
		out.StorylineText = text
	case "world_rules":
		out.WorldRulesText = text
	case "character":
		out.CharacterText = text
	case "pending_thread":
		out.PendingThreadText = text
	case "canonical_state_layer":
		out.CanonText = text
	case "persona_recollection":
		out.PersonaText = text
	case "character_private_recollection":
		out.CharacterPrivateText = text
	}
}

func makePrepareTurnSection(header string, lines []string) string {
	cleaned := make([]string, 0, len(lines)+1)
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			cleaned = append(cleaned, line)
		}
	}
	if len(cleaned) == 0 {
		return ""
	}
	return header + "\n" + strings.Join(cleaned, "\n")
}

func prepareTurnMemorySummary(m store.Memory) string {
	summary := strings.TrimSpace(m.SummaryJSON)
	if summary == "" {
		return ""
	}
	// Shared parse: the summary readers below only read it. JSON null is
	// the one non-object a map accepts.
	if parsed := parseJSONMapCached(summary); parsed != nil || summary == "null" {
		summary = memorySummaryFromParsed(parsed)
		if summary == "" {
			summary = publicMemoryProjectionNarrativeSummary(parsed)
		}
		if summary == "" {
			return ""
		}
	}
	placeParts := []string{}
	if wing := strings.TrimSpace(m.PlaceWing); wing != "" {
		placeParts = append(placeParts, "archive_wing="+wing)
	}
	if room := strings.TrimSpace(m.PlaceRoom); room != "" {
		placeParts = append(placeParts, "archive_room="+room)
	}
	if len(placeParts) > 0 {
		summary = strings.TrimSpace(summary + " (" + strings.Join(placeParts, ", ") + ")")
	}
	return compactPrepareTurnLine(summary, 0)
}

func prepareTurnMemoryRelevanceText(m store.Memory) string {
	searchText, _ := memorySearchTextOf(m)
	searchText = strings.TrimSpace(searchText)
	summary := strings.TrimSpace(prepareTurnMemorySummary(m))
	if searchText == "" {
		return summary
	}
	if summary == "" || strings.Contains(searchText, summary) {
		return searchText
	}
	return strings.TrimSpace(summary + "\n" + searchText)
}

func compactPrepareTurnLine(text string, limit int) string {
	text = strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	if limit <= 0 {
		return text
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	cut := limit
	for i := limit - 1; i > 0; i-- {
		if runes[i] == ' ' {
			cut = i
			break
		}
	}
	text = strings.TrimSpace(string(runes[:cut]))
	return text
}

func prepareTurnSurfaceText(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return compactPrepareTurnLine(v, 0)
	case float64, bool, int, int64:
		return compactPrepareTurnJSON(v)
	case map[string]any, []any:
		return compactPrepareTurnJSON(v)
	default:
		return compactPrepareTurnJSON(v)
	}
}

func prepareTurnCanonicalCharacterStateHasDetails(value any) bool {
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			if prepareTurnCanonicalCharacterStateHasDetails(item) {
				return true
			}
		}
		return false
	case map[string]any:
		for key, item := range typed {
			switch strings.ToLower(strings.TrimSpace(key)) {
			case "name", "character_name", "display_name", "id", "key", "aliases":
				continue
			}
			if _, ok := prunePrepareTurnEmptySurface(item); ok {
				return true
			}
		}
		return false
	default:
		// A string or scalar under "characters" is only a roster entry, not a
		// current character state.
		return false
	}
}

func prepareTurnCanonicalKnownCharacterNames(layers []store.CanonicalStateLayer) []string {
	out := []string{}
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value != "" && !prepareTurnRelationshipNameInList(value, out) {
			out = append(out, value)
		}
	}
	for _, layer := range layers {
		payload := parseJSONMapShared(layer.Content)
		switch strings.TrimSpace(layer.LayerType) {
		case "relationship_state":
			left, right := prepareTurnStoredRelationshipActors(payload)
			add(left)
			add(right)
		case "entity_state":
			characters, ok := payload["characters"]
			if !ok {
				continue
			}
			switch typed := characters.(type) {
			case []any:
				for _, item := range typed {
					if name, ok := item.(string); ok {
						add(name)
						continue
					}
					entry := mapFromAny(item)
					add(extractionFirstNonEmpty(stringFromMap(entry, "name"), stringFromMap(entry, "character_name"), stringFromMap(entry, "display_name")))
				}
			case map[string]any:
				if name := extractionFirstNonEmpty(stringFromMap(typed, "name"), stringFromMap(typed, "character_name"), stringFromMap(typed, "display_name")); name != "" {
					add(name)
					continue
				}
				for name := range typed {
					add(name)
				}
			}
		}
	}
	return out
}

func prepareTurnCanonicalCharactersForScene(value any, sceneEntities []string) (any, bool) {
	if len(sceneEntities) == 0 {
		return nil, false
	}
	nameFrom := func(payload map[string]any) string {
		return extractionFirstNonEmpty(
			stringFromMap(payload, "name"),
			stringFromMap(payload, "character_name"),
			stringFromMap(payload, "display_name"),
		)
	}
	switch typed := value.(type) {
	case []any:
		kept := make([]any, 0, len(typed))
		for _, item := range typed {
			payload := mapFromAny(item)
			name := nameFrom(payload)
			if name == "" || !prepareTurnRelationshipNameInList(name, sceneEntities) || !prepareTurnCanonicalCharacterStateHasDetails(payload) {
				continue
			}
			kept = append(kept, item)
		}
		return kept, len(kept) > 0
	case map[string]any:
		if name := nameFrom(typed); name != "" {
			if prepareTurnRelationshipNameInList(name, sceneEntities) && prepareTurnCanonicalCharacterStateHasDetails(typed) {
				return typed, true
			}
			return nil, false
		}
		kept := map[string]any{}
		for name, detail := range typed {
			if !prepareTurnRelationshipNameInList(name, sceneEntities) || !prepareTurnCanonicalCharacterStateHasDetails(detail) {
				continue
			}
			kept[name] = detail
		}
		return kept, len(kept) > 0
	default:
		return nil, false
	}
}

func prepareTurnRelevantRelationshipSurface(raw, owner, rawUserInput string, currentSceneEntities, knownEntities []string) (string, int) {
	value := parseSurfacePayload(raw)
	filtered, dropped, ok := prepareTurnFilterRelationshipSurface(value, owner, rawUserInput, currentSceneEntities, knownEntities)
	if !ok {
		return "", dropped
	}
	return prepareTurnSurfaceText(filtered), dropped
}

func prepareTurnFilterRelationshipSurface(value any, owner, rawUserInput string, currentSceneEntities, knownEntities []string) (any, int, bool) {
	switch typed := value.(type) {
	case map[string]any:
		kept := map[string]any{}
		dropped := 0
		for target, detail := range typed {
			detailText := prepareTurnSurfaceText(detail)
			if prepareTurnRelationshipNameInList(target, knownEntities) ||
				prepareTurnRecallContainsAnchor(rawUserInput, target) ||
				prepareTurnRelationshipNameInList(target, currentSceneEntities) {
				if prepareTurnStructuredRelationshipRelevant(owner, target, detailText, rawUserInput, currentSceneEntities, knownEntities) {
					kept[target] = detail
				} else {
					dropped++
				}
				continue
			}
			if prepareTurnFreeRelationshipRelevant(detailText, owner, rawUserInput, currentSceneEntities, knownEntities) {
				kept[target] = detail
			} else {
				dropped++
			}
		}
		return kept, dropped, len(kept) > 0
	case []any:
		kept := make([]any, 0, len(typed))
		dropped := 0
		for _, detail := range typed {
			entryText := strings.TrimSpace(prepareTurnSurfaceText(detail))
			payload := mapFromAny(detail)
			left, right := prepareTurnStoredRelationshipActors(payload)
			relevant := false
			if left != "" || right != "" {
				if left == "" {
					left = owner
				}
				relevant = prepareTurnStructuredRelationshipRelevant(left, right, entryText, rawUserInput, currentSceneEntities, knownEntities)
			} else {
				relevant = prepareTurnFreeRelationshipRelevant(entryText, owner, rawUserInput, currentSceneEntities, knownEntities)
			}
			if relevant {
				kept = append(kept, detail)
			} else {
				dropped++
			}
		}
		return kept, dropped, len(kept) > 0
	case string:
		text := strings.TrimSpace(typed)
		if text == "" {
			return nil, 0, false
		}
		if prepareTurnFreeRelationshipRelevant(text, owner, rawUserInput, currentSceneEntities, knownEntities) {
			return text, 0, true
		}
		return nil, 1, false
	case nil:
		return nil, 0, false
	default:
		text := prepareTurnSurfaceText(typed)
		if text != "" && prepareTurnFreeRelationshipRelevant(text, owner, rawUserInput, currentSceneEntities, knownEntities) {
			return typed, 0, true
		}
		return nil, boolToInt(text != ""), false
	}
}

func prepareTurnRelevantCanonicalRelationshipSurface(raw, rawUserInput string, currentSceneEntities, knownEntities []string) (string, int) {
	value := parseSurfacePayload(raw)
	payload := mapFromAny(value)
	if len(payload) > 0 {
		left, right := prepareTurnStoredRelationshipActors(payload)
		if left != "" || right != "" {
			text := prepareTurnSurfaceText(payload)
			if prepareTurnStructuredRelationshipRelevant(left, right, text, rawUserInput, currentSceneEntities, knownEntities) {
				return text, 0
			}
			return "", 1
		}
	}
	text := prepareTurnSurfaceText(value)
	if prepareTurnFreeRelationshipRelevant(text, "", rawUserInput, currentSceneEntities, knownEntities) {
		return text, 0
	}
	return "", boolToInt(strings.TrimSpace(text) != "")
}

func prepareTurnStoredRelationshipActors(payload map[string]any) (string, string) {
	pairValues := stringsFromAny(payload["pair"])
	left, right := "", ""
	if len(pairValues) >= 2 {
		left, right = pairValues[0], pairValues[1]
	} else {
		left, right = relationshipChangeActors(payload)
	}
	if left == "" {
		left = extractionFirstNonEmpty(
			stringFromMap(payload, "owner_name"),
			stringFromMap(payload, "source_name"),
			stringFromMap(payload, "subject"),
		)
	}
	if right == "" {
		right = extractionFirstNonEmpty(
			stringFromMap(payload, "target_name"),
			stringFromMap(payload, "object"),
		)
	}
	if left == "" || right == "" {
		for _, pair := range stringsFromAny(payload["pair"]) {
			parts := relationshipPairParts(pair)
			if len(parts) == 0 && strings.TrimSpace(pair) != "" {
				parts = []string{strings.TrimSpace(pair)}
			}
			for _, part := range parts {
				if left == "" {
					left = part
				} else if right == "" && normalizePrepareTurnEntityNeedle(part) != normalizePrepareTurnEntityNeedle(left) {
					right = part
				}
			}
		}
	}
	return strings.TrimSpace(left), strings.TrimSpace(right)
}

func prepareTurnStructuredRelationshipRelevant(owner, target, detailText, rawUserInput string, currentSceneEntities, knownEntities []string) bool {
	owner = strings.TrimSpace(owner)
	target = strings.TrimSpace(target)
	ownerCurrent := owner != "" && (prepareTurnRelationshipDirectMention(rawUserInput, owner, knownEntities) ||
		prepareTurnRelationshipNameInList(owner, currentSceneEntities))
	targetCurrent := target != "" && (prepareTurnRelationshipDirectMention(rawUserInput, target, knownEntities) ||
		prepareTurnRelationshipNameInList(target, currentSceneEntities))
	if ownerCurrent && targetCurrent {
		return !prepareTurnRelationshipContainsThirdEntity(detailText, owner, target, knownEntities)
	}
	return false
}

func prepareTurnFreeRelationshipRelevant(text, owner, rawUserInput string, currentSceneEntities, knownEntities []string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	if len(knownEntities) == 0 {
		// Some verified legacy relationship_state rows predate structured actor
		// fields. Preserve them only when the current request shares at least two
		// substantive terms with the relationship itself; a single character
		// name is never enough.
		return prepareTurnRecallOverlapCount(rawUserInput, text) >= 2 &&
			prepareTurnSupportRecallEligible(rawUserInput, text)
	}
	mentioned := []string{}
	for _, name := range knownEntities {
		if name != "" && prepareTurnRecallContainsAnchor(text, name) && !prepareTurnRelationshipNameInList(name, mentioned) {
			mentioned = append(mentioned, name)
		}
	}
	if owner != "" && !prepareTurnRelationshipNameInList(owner, mentioned) {
		mentioned = append(mentioned, owner)
	}
	if len(mentioned) < 2 {
		return false
	}
	directCounterpart := false
	for _, name := range mentioned {
		if owner != "" && normalizePrepareTurnEntityNeedle(name) == normalizePrepareTurnEntityNeedle(owner) {
			continue
		}
		if !prepareTurnRelationshipDirectMention(rawUserInput, name, knownEntities) && !prepareTurnRelationshipNameInList(name, currentSceneEntities) {
			return false
		}
		if prepareTurnRelationshipDirectMention(rawUserInput, name, knownEntities) {
			directCounterpart = true
		}
	}
	return directCounterpart
}

func prepareTurnRelationshipDirectMention(rawUserInput, name string, knownEntities []string) bool {
	return prepareTurnDirectEntityMentionRank(rawUserInput, name, nil) > 0
}

func prepareTurnRelationshipContainsThirdEntity(text, owner, target string, knownEntities []string) bool {
	for _, name := range knownEntities {
		if name == "" || !prepareTurnRecallContainsAnchor(text, name) {
			continue
		}
		normalized := normalizePrepareTurnEntityNeedle(name)
		if normalized != normalizePrepareTurnEntityNeedle(owner) && normalized != normalizePrepareTurnEntityNeedle(target) {
			return true
		}
	}
	return false
}

func prepareTurnRelationshipNameInList(name string, items []string) bool {
	normalized := normalizePrepareTurnEntityNeedle(name)
	if normalized == "" {
		return false
	}
	for _, item := range items {
		if normalizePrepareTurnEntityNeedle(item) == normalized {
			return true
		}
	}
	return false
}

func compactPrepareTurnJSON(value any) string {
	value, ok := prunePrepareTurnEmptySurface(value)
	if !ok {
		return ""
	}
	data, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return compactPrepareTurnLine(string(data), 0)
}

func prunePrepareTurnEmptySurface(value any) (any, bool) {
	switch v := value.(type) {
	case nil:
		return nil, false
	case string:
		v = strings.TrimSpace(v)
		return v, v != ""
	case map[string]any:
		out := map[string]any{}
		for key, item := range v {
			if cleaned, ok := prunePrepareTurnEmptySurface(item); ok {
				out[key] = cleaned
			}
		}
		return out, len(out) > 0
	case []any:
		out := make([]any, 0, len(v))
		for _, item := range v {
			if cleaned, ok := prunePrepareTurnEmptySurface(item); ok {
				out = append(out, cleaned)
			}
		}
		return out, len(out) > 0
	default:
		return value, true
	}
}

func episodeDenseAnchorPreview(es store.EpisodeSummary, summary string, limit int) string {
	parts := []string{}
	componentLimit := 120
	if limit <= 0 {
		componentLimit = 0
	}
	if key := compactEpisodeJSONPreview(es.KeyEvents, componentLimit); key != "" {
		summaryKey := collapseTextKey(summary)
		keyText := collapseTextKey(key)
		if summaryKey == "" || keyText == "" || (summaryKey != keyText && !strings.Contains(summaryKey, keyText)) {
			parts = append(parts, "key_event="+key)
		}
	}
	if rel := compactEpisodeJSONPreview(es.RelationshipChangesJSON, componentLimit); rel != "" {
		parts = append(parts, "rel="+rel)
	}
	if loop := compactEpisodeJSONPreview(es.OpenLoopsJSON, componentLimit); loop != "" {
		parts = append(parts, "open_loop="+loop)
	}
	return compactPrepareTurnLine(strings.Join(parts, "; "), limit)
}

func compactEpisodeJSONPreview(raw string, limit int) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" || raw == "{}" || raw == "null" {
		return ""
	}
	var arr []any
	if err := json.Unmarshal([]byte(raw), &arr); err == nil {
		parts := []string{}
		for _, item := range arr {
			text := strings.TrimSpace(extractionStringFromAny(item))
			if text == "" {
				text = strings.TrimSpace(compactPrepareTurnJSON(item))
			}
			if text == "" {
				continue
			}
			parts = append(parts, text)
		}
		return compactPrepareTurnLine(strings.Join(parts, " / "), limit)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw), &obj); err == nil {
		return compactPrepareTurnLine(compactPrepareTurnJSON(obj), limit)
	}
	return compactPrepareTurnLine(raw, limit)
}

func latestPrepareTurnEvidence(evidence []store.DirectEvidence) *store.DirectEvidence {
	var latest *store.DirectEvidence
	latestTurn := -1
	for i := range evidence {
		if evidence[i].Tombstoned || strings.TrimSpace(evidence[i].EvidenceText) == "" {
			continue
		}
		turn := maxInt(evidence[i].TurnAnchor, maxInt(evidence[i].SourceTurnEnd, evidence[i].SourceTurnStart))
		if latest == nil || turn >= latestTurn {
			latest = &evidence[i]
			latestTurn = turn
		}
	}
	return latest
}

func recentPrepareTurnRawTurn(chatLogs []store.ChatLog) string {
	if len(chatLogs) == 0 {
		return ""
	}
	// This diagnostic surface mirrors only the immediately previous logical
	// turn. Older chat text is recalled through admitted memory/evidence, never
	// replayed as raw user instructions in a later request.
	selected := selectRecentChatLogsByTurn(chatLogs, 1)
	lines := make([]string, 0, len(selected))
	for _, cl := range selected {
		content := compactPrepareTurnLine(cl.Content, 0)
		if content == "" {
			continue
		}
		role := strings.TrimSpace(cl.Role)
		if role == "" {
			role = "unknown"
		}
		lines = append(lines, fmt.Sprintf("%s: %s", role, content))
	}
	return strings.Join(lines, "\n")
}

func selectRecentChatLogsByTurn(chatLogs []store.ChatLog, turnLimit int) []store.ChatLog {
	if len(chatLogs) == 0 || turnLimit <= 0 {
		return nil
	}
	turns := map[int]bool{}
	for i := len(chatLogs) - 1; i >= 0 && len(turns) < turnLimit; i-- {
		turn := chatLogs[i].TurnIndex
		if turn <= 0 {
			continue
		}
		turns[turn] = true
	}
	out := make([]store.ChatLog, 0, minInt(len(chatLogs), turnLimit*2))
	for _, cl := range chatLogs {
		if !turns[cl.TurnIndex] {
			continue
		}
		out = append(out, cl)
	}
	return out
}

func buildInputContextText(chatLogs []store.ChatLog, maxChars int) (string, bool) {
	maxChars = prepareTurnTextBudget(maxChars)
	parts := []string{}
	truncated := false
	appendSection := func(header string, lines []string) {
		cleaned := make([]string, 0, len(lines))
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line != "" {
				cleaned = append(cleaned, line)
			}
		}
		if len(cleaned) == 0 {
			return
		}
		sectionLines := []string{header}
		for _, line := range cleaned {
			candidate := strings.Join(append(append([]string{}, parts...), append(sectionLines, line)...), "\n")
			if len([]rune(candidate)) <= maxChars {
				sectionLines = append(sectionLines, line)
				continue
			}
			truncated = true
			if len(sectionLines) == 1 {
				prefix := strings.Join(append(append([]string{}, parts...), header), "\n")
				available := maxChars - len([]rune(prefix)) - 1
				if available > 0 {
					sectionLines = append(sectionLines, truncateRunes(line, available))
				}
			}
			break
		}
		if len(sectionLines) == 1 {
			return
		}
		parts = append(parts, sectionLines...)
	}

	// Input Context has one owner and one purpose: the immediately preceding
	// completed logical user/assistant turn. States, relations, evidence,
	// hierarchy and private memory are delivered through their dedicated Go
	// classes and must never bypass those selectors here.
	if len(chatLogs) > 0 {
		var logParts []string
		recentLogs := selectRecentChatLogsByTurn(chatLogs, 1)
		if len(recentLogs) > 2 {
			recentLogs = recentLogs[len(recentLogs)-2:]
		}
		perMessageCap := maxInt((maxChars-len([]rune("[Recent Chat]"))-32)/maxInt(len(recentLogs), 1), 80)
		for _, cl := range recentLogs {
			content := strings.TrimSpace(cl.Content)
			if content == "" {
				continue
			}
			content = strings.Join(strings.Fields(content), " ")
			if len([]rune(content)) > perMessageCap {
				content = truncateRunes(content, perMessageCap)
				truncated = true
			}
			logParts = append(logParts, fmt.Sprintf("- [%s] %s", cl.Role, content))
		}
		appendSection("[Recent Chat]", logParts)
	}

	text := strings.Join(parts, "\n")
	return text, truncated
}

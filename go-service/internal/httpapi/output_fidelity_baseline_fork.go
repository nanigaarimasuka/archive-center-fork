package httpapi

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// memoryInjectionBaselineInput is what a recall read and what it made of it.
type memoryInjectionBaselineInput struct {
	sessionID, requestCorrelationID, rawUserInput string

	memories                 []store.Memory
	evidence                 []store.DirectEvidence
	kgTriples                []store.KGTriple
	worldRules               []store.WorldRule
	charStates               []store.CharacterState
	activeStates             []store.ActiveState
	canonicalLayers          []store.CanonicalStateLayer
	personaEntries           []store.PersonaMemoryEntry
	characterPrivateMemories []store.ProtagonistEntityMemory
	storylines               []store.Storyline
	pendingThreads           []store.PendingThread
	episodeSums              []store.EpisodeSummary
	chatLogs                 []store.ChatLog

	reversibleStateText string
	assembly            prepareTurnInjectionAssembly
	memoryLineage       map[string]any
}

// buildMemoryInjectionBaseline41 records how many rows of each kind were
// found, chosen and delivered, and which of them say the same thing. It only
// observes: nothing is left out because of it.
func buildMemoryInjectionBaseline41(in memoryInjectionBaselineInput) map[string]any {
	surfaces := in.surfaces()
	sameRowLanes := in.rowsInSeveralLanes()
	semanticDuplicates, contextDuplicates := in.duplicates()
	seed := strings.Join([]string{
		in.sessionID,
		in.requestCorrelationID,
		mustCompactJSON(surfaces),
		mustCompactJSON(sameRowLanes),
		mustCompactJSON(semanticDuplicates),
		mustCompactJSON(contextDuplicates),
	}, "\x1f")
	plan := in.assembly.MemoryDeliveryPlan
	deliveryContract := extractionStringFromAny(plan["contract_version"])
	priorityActive := deliveryContract == prepareTurnPriorityMemoryPlanVersion
	policyMode := "observation_only_4_1"
	if priorityActive {
		policyMode = "4_1_baseline_with_4_2_priority_result"
	}
	return map[string]any{
		"contract_version":                    "memory_injection_baseline.v1",
		"baseline_id":                         "mib_" + strings.TrimPrefix(prepareTurnTextHash(seed), "sha256:"),
		"status":                              "observed_pre_payload",
		"owner":                               "go",
		"policy_mode":                         policyMode,
		"selection_policy_changed":            priorityActive,
		"active_delivery_contract":            nilIfEmpty(deliveryContract),
		"active_score_version":                nilIfEmpty(extractionStringFromAny(plan["score_version"])),
		"active_selected_fact_ids":            stringSliceFromAny(plan["selected_fact_ids"]),
		"active_selected_fact_count":          intFromAny(plan["priority_fact_selected_count"], 0),
		"active_selected_turn_summary_ids":    stringSliceFromAny(plan["selected_turn_summary_ids"]),
		"active_selected_turn_summary_count":  intFromAny(plan["turn_summary_selected_count"], 0),
		"active_selected_priority_item_count": intFromAny(plan["priority_selected_count"], 0),
		"canonical_mutation":                  false,
		"vector_mutation":                     false,
		"surface_order":                       []string{"memory", "direct_evidence", "kg", "state", "persona", "relationship", "storyline", "pending_thread", "hierarchy_summary"},
		"surfaces":                            surfaces,
		"exact_same_row_lane_duplicates":      sameRowLanes,
		"semantic_duplicate_candidates":       semanticDuplicates,
		"current_input_or_recent_context_duplicate_candidates": contextDuplicates,
		"duplicate_detection": map[string]any{"method": "normalized_casefolded_text_fingerprint.v1", "automatic_suppression": false, "semantic_claim": "candidate_only"},
		"payload_application": map[string]any{"status": "planned_unobserved", "observation_owner": "risu_adapter"},
		"displayed_effect":    map[string]any{"status": "unobserved", "automatic_text_judgement": false},
	}
}

// surfaces counts the rows of each kind that were found, chosen and delivered.
func (in *memoryInjectionBaselineInput) surfaces() []any {
	delivered := memoryInjectionBaselineFinalLaneItems(in.assembly.MemoryDeliveryPlan)
	surface := func(name string, found int, provenance []string, texts ...string) any {
		match := memoryInjectionBaselineMatch(delivered, texts...)
		if name == "state" {
			// The reversible state is delivered apart, after the others.
			for index, item := range prepareTurnDeliveryItems(in.reversibleStateText) {
				match.SelectedCount++
				match.RenderedCount++
				match.PayloadChars += len([]rune(item))
				match.Positions = append(match.Positions, len(delivered)+index)
			}
		}
		return memoryInjectionBaselineSurface(name, found, match.SelectedCount, match.RenderedCount, match.PayloadChars, provenance, match.Positions)
	}
	relationships := 0
	for i := range in.charStates {
		if strings.TrimSpace(in.charStates[i].RelationshipsJSON) != "" {
			relationships++
		}
	}
	states := len(in.worldRules) + len(in.charStates) + len(in.activeStates) + len(in.canonicalLayers)
	a := &in.assembly
	return []any{
		surface("memory", len(in.memories), []string{"store.memories", "memory_delivery_lineage.v1"}, a.ActualMemoryText, a.ProtectedMemoryText),
		surface("direct_evidence", len(in.evidence), []string{"store.direct_evidence_records"}, a.LatestDirectEvidenceText, a.DirectEvidenceText),
		surface("kg", len(in.kgTriples), []string{"store.kg_triples"}, a.KGText),
		surface("state", states, []string{"store.world_rules", "store.character_states", "store.active_states", "store.canonical_state_layers", "store.status_current_values"},
			a.WorldRulesText, a.CharacterObjectiveText, a.CanonCharacterText, a.CanonWorldText, a.ContinuityCorrectionText),
		surface("persona", len(in.personaEntries)+len(in.characterPrivateMemories), []string{"store.persona_memory_entries", "store.protagonist_entity_memories"}, a.PersonaText, a.CharacterPrivateText),
		surface("relationship", relationships, []string{"store.character_states.relationships_json", "store.canonical_state_layers.relationships"}, a.CharacterRelationshipText, a.CanonRelationshipText),
		surface("storyline", len(in.storylines), []string{"store.storylines"}, a.StorylineText),
		surface("pending_thread", len(in.pendingThreads), []string{"store.pending_threads"}, a.PendingThreadText),
		surface("hierarchy_summary", len(in.episodeSums), []string{"store.episode_summaries", "store.chapter_summaries", "store.arc_summaries", "store.saga_digests"},
			a.EpisodeText, a.ChapterText, a.ArcText, a.SagaText, a.CanonEventText),
	}
}

// rowsInSeveralLanes lists the memories that were chosen for several reasons.
func (in *memoryInjectionBaselineInput) rowsInSeveralLanes() []any {
	lanes := map[string][]string{}
	for _, raw := range outputFidelityLineageSlice(in.memoryLineage["items"]) {
		item := mapFromAny(raw)
		ref := extractionStringFromAny(item["source_ref"])
		if ref == "" {
			ref = prepareTurnMemoryLineageSourceRef(in.sessionID, item["source_row_id"])
		}
		if ref != "" {
			lanes[ref] = append(lanes[ref], extractionStringFromAny(item["selection_lane"]))
		}
	}
	repeated := []any{}
	for _, ref := range slices.Sorted(maps.Keys(lanes)) {
		if names := lanes[ref]; len(names) > 1 {
			slices.Sort(names)
			repeated = append(repeated, map[string]any{"source_ref": ref, "lanes": names, "occurrence_count": len(names)})
		}
	}
	return repeated
}

// baselineText is the text of one row, in up to four parts.
type baselineText struct {
	surface, table string
	id             int64
	parts          [4]string
	start          uint64 // see textStart
}

func (t *baselineText) ref(sessionID string) string {
	if t.surface == "memory" {
		return prepareTurnMemoryLineageSourceRef(sessionID, t.id)
	}
	return fmt.Sprintf("%s:%s:%d", t.table, sessionID, t.id)
}

func (t *baselineText) fingerprint() string {
	return memoryInjectionBaselineFingerprint(strings.Join(t.parts[:], " "))
}

// memoryInjectionBaselineFingerprint is the same for texts that differ only in
// letter case and spaces. A blank text has none.
func memoryInjectionBaselineFingerprint(text string) string {
	normalized := collapseTextKey(text)
	if normalized == "" {
		return ""
	}
	return prepareTurnTextHash(normalized)
}

// textStart is a number for the first letters of a text, 0 for a blank one.
// Texts with the same fingerprint have the same start, so only those that
// share their start need a fingerprint, which takes the whole text.
func textStart(parts ...string) uint64 {
	const letters = 48
	hash, count := uint64(14695981039346656037), 0
	for _, part := range parts {
		for _, letter := range part {
			if unicode.IsSpace(letter) {
				continue
			}
			hash = (hash ^ uint64(unicode.ToLower(letter))) * 1099511628211
			if count++; count == letters {
				return hash | 1
			}
		}
	}
	if count == 0 {
		return 0
	}
	return hash | 1
}

func (in *memoryInjectionBaselineInput) texts() []baselineText {
	texts := make([]baselineText, 0, len(in.memories)+len(in.evidence)+len(in.kgTriples)+len(in.worldRules)+2*len(in.charStates)+
		len(in.activeStates)+len(in.canonicalLayers)+len(in.personaEntries)+len(in.characterPrivateMemories)+
		len(in.storylines)+len(in.pendingThreads)+len(in.episodeSums))
	add := func(surface, table string, id int64, parts ...string) {
		text := baselineText{surface: surface, table: table, id: id}
		copy(text.parts[:], parts)
		texts = append(texts, text)
	}
	for i := range in.memories {
		add("memory", "memory", in.memories[i].ID) // its text is read below
	}
	for i := range in.evidence {
		add("direct_evidence", "direct_evidence", in.evidence[i].ID, in.evidence[i].EvidenceText)
	}
	for i := range in.kgTriples {
		row := &in.kgTriples[i]
		add("kg", "kg", row.ID, row.Subject, row.Predicate, row.Object)
	}
	for i := range in.worldRules {
		add("state", "world_rule", in.worldRules[i].ID, in.worldRules[i].Key, in.worldRules[i].ValueJSON)
	}
	for i := range in.charStates {
		row := &in.charStates[i]
		add("state", "character_state", row.ID, row.CharacterName, row.StatusJSON, row.AppearanceJSON, row.PersonalityJSON)
		add("relationship", "character_relationship", row.ID, row.RelationshipsJSON)
	}
	for i := range in.activeStates {
		add("state", "active_state", in.activeStates[i].ID, in.activeStates[i].Content)
	}
	for i := range in.canonicalLayers {
		add("state", "canonical_state", in.canonicalLayers[i].ID, in.canonicalLayers[i].Content)
	}
	for i := range in.personaEntries {
		add("persona", "persona_memory", in.personaEntries[i].ID, in.personaEntries[i].MemoryText)
	}
	for i := range in.characterPrivateMemories {
		add("persona", "protagonist_memory", in.characterPrivateMemories[i].ID, in.characterPrivateMemories[i].MemoryText)
	}
	for i := range in.storylines {
		add("storyline", "storyline", in.storylines[i].ID, in.storylines[i].Name, in.storylines[i].CurrentContext)
	}
	for i := range in.pendingThreads {
		add("pending_thread", "pending_thread", in.pendingThreads[i].ID, in.pendingThreads[i].Title, in.pendingThreads[i].Description)
	}
	for i := range in.episodeSums {
		add("hierarchy_summary", "episode_summary", in.episodeSums[i].ID, in.episodeSums[i].SummaryText)
	}
	prepareTurnParallelFor(len(texts), func(i int) {
		if i < len(in.memories) {
			texts[i].parts[0] = prepareTurnMemorySummary(in.memories[i])
		}
		texts[i].start = textStart(texts[i].parts[:]...)
	})
	return slices.DeleteFunc(texts, func(text baselineText) bool { return text.start == 0 })
}

// duplicates lists the texts that rows of several kinds have in common, and
// the memories that repeat the user's input or a message of the chat.
func (in *memoryInjectionBaselineInput) duplicates() (semantic, context []any) {
	texts := in.texts()
	return in.textsOfSeveralKinds(texts), in.memoriesInTheChat(texts)
}

func (in *memoryInjectionBaselineInput) textsOfSeveralKinds(texts []baselineText) []any {
	byStart := make(map[uint64][]*baselineText, len(texts))
	for i := range texts {
		byStart[texts[i].start] = append(byStart[texts[i].start], &texts[i])
	}
	severalKinds := func(group []*baselineText) bool {
		return slices.ContainsFunc(group, func(text *baselineText) bool { return text.surface != group[0].surface })
	}
	groups := map[string][]*baselineText{}
	for _, group := range byStart {
		if severalKinds(group) {
			for _, text := range group {
				fingerprint := text.fingerprint()
				groups[fingerprint] = append(groups[fingerprint], text)
			}
		}
	}
	found := []any{}
	for _, fingerprint := range slices.Sorted(maps.Keys(groups)) {
		group := groups[fingerprint]
		if !severalKinds(group) {
			continue
		}
		kinds, refs := []string{}, []string{}
		for _, text := range group {
			kinds, refs = append(kinds, text.surface), append(refs, text.ref(in.sessionID))
		}
		slices.Sort(kinds)
		slices.Sort(refs)
		found = append(found, map[string]any{"fingerprint": fingerprint, "surfaces": slices.Compact(kinds), "source_refs": refs})
	}
	return found
}

func (in *memoryInjectionBaselineInput) memoriesInTheChat(texts []baselineText) []any {
	memories := map[uint64][]*baselineText{}
	for i := range texts {
		if texts[i].surface == "memory" {
			memories[texts[i].start] = append(memories[texts[i].start], &texts[i])
		}
	}
	type repeat struct {
		memoryRef, of string
		entry         map[string]any
	}
	repeats := []repeat{}
	compare := func(content string, same func(ref, fingerprint string)) {
		candidates := memories[textStart(content)]
		if len(candidates) == 0 {
			return
		}
		fingerprint := memoryInjectionBaselineFingerprint(content)
		for _, memory := range candidates {
			if memory.fingerprint() == fingerprint {
				same(memory.ref(in.sessionID), fingerprint)
			}
		}
	}
	compare(in.rawUserInput, func(ref, fingerprint string) {
		repeats = append(repeats, repeat{ref, "current_user_input", map[string]any{
			"source_ref": ref, "duplicate_of": "current_user_input", "fingerprint": fingerprint,
		}})
	})
	messages := map[string]map[string]any{} // the entries so far, by memory
	for i := range in.chatLogs {
		compare(in.chatLogs[i].Content, func(ref, fingerprint string) {
			entry := messages[ref]
			if entry == nil {
				entry = map[string]any{
					"source_ref": ref, "duplicate_of": "recent_risu_context", "recent_source_refs": []string{}, "fingerprint": fingerprint,
				}
				messages[ref] = entry
				repeats = append(repeats, repeat{ref, "recent_risu_context", entry})
			}
			entry["recent_source_refs"] = append(entry["recent_source_refs"].([]string), fmt.Sprintf("chat_log:%s:%d", in.sessionID, in.chatLogs[i].ID))
		})
	}
	slices.SortFunc(repeats, func(a, b repeat) int {
		return cmp.Or(cmp.Compare(a.memoryRef, b.memoryRef), cmp.Compare(a.of, b.of))
	})
	found := make([]any, 0, len(repeats))
	for _, repeat := range repeats {
		found = append(found, repeat.entry)
	}
	return found
}

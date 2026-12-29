package httpapi

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// addCharacters adds the characters' states and relationships.
func (run *prepareTurnAssembly) addCharacters() {
	run.fragmentStart = prepareTurnFactFragmentStart(&run.out)
	run.charLines = make([]string, 0, len(run.charStates))
	run.charRelationshipLines = make([]string, 0, len(run.charStates))
	run.addCharacterStates()
	run.addCharacterSupport()
	run.addBodyTracking()
	run.out.CharacterText = makePrepareTurnSection("[Characters]", run.charLines)
	run.out.CharacterObjectiveText = makePrepareTurnSection("[Character Objective States]", run.charObjectiveLines)
	run.addInteractions()
	run.out.CharacterRelationshipText = makePrepareTurnSection("[Character Relationships]", run.charRelationshipLines)
}

// prepareTurnCharacter is what a stored character state says for this turn.
type prepareTurnCharacter struct {
	state         store.CharacterState
	name          string
	objective     string // the state and the way of speaking, if in the scene
	relationships string // those that matter now
	detail        string // all of it
	mentionRank   int
	overlap       int // words shared with the request
}

// addCharacterStates adds the stored states: mentioned characters first, then
// those that share the most words with the request, then the latest.
func (run *prepareTurnAssembly) addCharacterStates() {
	aliases := prepareTurnExplicitAliasLists(run.entityIdentityAliases)
	characters := make([]prepareTurnCharacter, 0, len(run.charStates))
	for _, state := range run.charStates {
		if character, relevant := run.readCharacter(state, aliases); relevant {
			characters = append(characters, character)
		}
	}
	slices.SortStableFunc(characters, func(a, b prepareTurnCharacter) int {
		return cmp.Or(cmp.Compare(b.mentionRank, a.mentionRank), cmp.Compare(b.overlap, a.overlap), cmp.Compare(b.state.TurnIndex, a.state.TurnIndex))
	})

	var reversibleValues []store.StatusCurrentValue
	if run.perspectiveInput != nil {
		reversibleValues, run.fieldStoryClock = run.perspectiveInput.ReversibleValues, run.perspectiveInput.StoryClock
	}
	currentReadings := prepareTurnCharacterFieldCurrentReadings(run.narrativeCurrentStates, reversibleValues, run.fieldStoryClock)
	for i := range characters {
		character := &characters[i]
		run.charLines = append(run.charLines, "- "+character.name+": "+character.detail)
		if character.objective != "" {
			line := "- " + character.name + ": " + character.objective
			run.charObjectiveLines = append(run.charObjectiveLines, line)
			run.addCharacterSource(character, "character_objective", "objective", line, "general", "", currentReadings)
		}
		if character.relationships != "" {
			line := "- " + character.name + ": relationships=" + compactPrepareTurnLine(character.relationships, 0)
			run.charRelationshipLines = append(run.charRelationshipLines, line)
			run.addCharacterSource(character, "subjective_relationship", "relationship", line, "perspective_scoped", character.name, currentReadings)
		}
	}
}

// readCharacter reads a stored state. One that neither is in the scene nor has
// a relationship that matters now is not relevant.
func (run *prepareTurnAssembly) readCharacter(state store.CharacterState, aliases map[string][]string) (prepareTurnCharacter, bool) {
	character := prepareTurnCharacter{state: state, name: strings.TrimSpace(state.CharacterName)}
	inScene := prepareTurnRelationshipNameInList(character.name, run.objectiveEntityNames)
	parts := []string{}
	add := func(label, text string) {
		if text != "" {
			parts = append(parts, label+"="+text)
		}
	}
	if inScene {
		// Existing character-state rows remain a read-only compatibility
		// surface until source-backed rebuild has materialized their
		// reversible fields. New writes no longer put reversible current
		// values in this legacy projection.
		add("state", prepareTurnSurfaceText(sanitizeLegacyReversibleMap(parseSurfacePayload(state.StatusJSON))))
		add("speech_style", run.characterSpeechStyle(state))
		character.objective = compactPrepareTurnLine(strings.Join(parts, "; "), 0)
	}
	relationships, dropped := prepareTurnRelevantRelationshipSurface(state.RelationshipsJSON, character.name, run.rawUserInput, run.entityScope.Scene, run.entityScope.Known)
	run.characterRelationshipIrrelevantDropped += dropped
	character.relationships = relationships
	add("relationships", relationships)
	character.detail = compactPrepareTurnLine(strings.Join(parts, "; "), 0)
	if character.name == "" && character.detail == "" {
		return character, false
	}
	if !inScene && relationships == "" {
		run.characterIrrelevantDropped++
		return character, false
	}
	character.mentionRank = prepareTurnDirectEntityMentionRank(run.rawUserInput, character.name, aliases)
	character.overlap = prepareTurnRecallOverlapCount(run.relationshipQuery, character.name+" "+character.detail)
	return character, true
}

func (run *prepareTurnAssembly) characterSpeechStyle(state store.CharacterState) string {
	payload := parseSurfacePayload(state.SpeechStyleJSON)
	principles := store.CharacterManualVoicePrinciples(state)
	speech := mapFromAny(payload)
	if extractionStringFromAny(speech["contract_version"]) != voiceBehaviorProjectionContractVersion && speech["manual_overrides"] == nil && len(principles) == 0 {
		return prepareTurnSurfaceText(payload)
	}
	// 3.9-D owns durable modeling. 3.9-E will own scoped,
	// privacy-aware delivery; the legacy character surface must not
	// become a parallel injection path for the typed projection.
	run.typedVoiceProjectionDeferred++
	// Explicit operator settings have no story-source revision. Use
	// the existing manual character surface and its budget; automatic
	// principles still use the scoped typed delivery owner.
	manual := map[string]any{}
	maps.Copy(manual, mapFromAny(speech["manual_overrides"]))
	if len(principles) > 0 {
		manual["principles"] = principles
	}
	if len(manual) == 0 {
		return ""
	}
	return "manual_override=" + prepareTurnSurfaceText(manual)
}

func (run *prepareTurnAssembly) addCharacterSource(character *prepareTurnCharacter, lane, occurrence, line, visibility, owner string, currentReadings map[string][]*prepareTurnMemoryPart) {
	var viewers []string
	if visibility == "perspective_scoped" {
		viewers = []string{owner}
	}
	state, seedStart := character.state, len(run.out.PriorityFactSeeds)
	appendPrepareTurnPrioritySourceMetadata(&run.out, lane, "character_states", "required", line,
		prepareTurnPriorityStoredOccurrence("character_states", state.ID, occurrence),
		prepareTurnPriorityStoredRowID(state.ID), state.TurnIndex, 0, false, visibility, owner, viewers)
	prepareTurnAttachCharacterFieldContext(&run.out, seedStart, state, currentReadings)
}

// addCharacterSupport adds what the characters' memory fields say.
func (run *prepareTurnAssembly) addCharacterSupport() {
	run.out.CharacterMemorySupport = buildPrepareTurnCharacterMemorySupport(
		extractionStringFromAny(run.characterMemoryReadContext["chat_session_id"]),
		run.charStates,
		run.entityScope,
		run.perspectiveContext,
		run.characterMemoryReadContext,
	)
	for _, raw := range outputFidelityLineageSlice(run.out.CharacterMemorySupport["eligible_items"]) {
		item := mapFromAny(raw)
		line := strings.TrimSpace(stringFromMap(item, "text"))
		switch stringFromMap(item, "class") {
		case "character_objective":
			run.charObjectiveLines = append(run.charObjectiveLines, line)
		case "subjective_relationship":
			run.charRelationshipLines = append(run.charRelationshipLines, line)
		default:
			continue
		}
		prepareTurnAppendCharacterMemorySource(&run.out, item)
	}
}

func (run *prepareTurnAssembly) addBodyTracking() {
	if run.perspectiveInput == nil || run.perspectiveInput.BodyTracking == nil {
		return
	}
	tracking, scene := run.perspectiveInput.BodyTracking, run.recollectionContext
	names := make([]string, 0, len(tracking.Config.Characters))
	for _, character := range tracking.Config.Characters {
		names = append(names, character.CharacterName)
	}
	scope := buildPrepareTurnRequestEntityScopeWithAliases(run.rawUserInput, scene.currentEntities, names, run.entityIdentityAliases, scene.currentAssistantContext, extractionStringFromAny(run.perspectiveContext["current_pov"]))
	prepareTurnAppendBodyTracking(&run.out, tracking, scope, run.perspectiveContext, run.fieldStoryClock)
}

// addInteractions adds how characters treat each other now.
func (run *prepareTurnAssembly) addInteractions() {
	if run.interactionPublicCandidateText == "" {
		return
	}
	sources := map[string]map[string]any{}
	if run.perspectiveInput != nil {
		for _, raw := range run.perspectiveInput.InteractionItems {
			item := mapFromAny(raw)
			sources[strings.TrimSpace(stringFromMap(item, "line"))] = item
		}
	}
	for _, line := range prepareTurnDeliveryItems(run.interactionPublicCandidateText) {
		run.charRelationshipLines = append(run.charRelationshipLines, line)
		run.addInteractionSource(line, sources[strings.TrimSpace(line)])
	}
	run.out.Counts["active_interaction_candidate_count"] = run.interactionCandidateCount
}

func (run *prepareTurnAssembly) addInteractionSource(line string, item map[string]any) {
	sourceTable, visibility := "character_states", "source_scoped"
	var rowID any
	if id := stringFromMap(item, "unit_id"); id != "" {
		sourceTable, rowID = "precise_memory_units", id
		visibility = stringFromMap(item, "visibility")
	}
	seedStart := len(run.out.PriorityFactSeeds)
	appendPrepareTurnPrioritySourceMetadata(&run.out, "subjective_relationship", sourceTable, "required", line,
		stringFromMap(item, "source_ref"), rowID, intFromAny(item["source_turn"], 0), 0, false,
		visibility, stringFromMap(item, "perspective_owner"), stringsFromAny(item["allowed_viewers"]))
	for i := seedStart; i < len(run.out.PriorityFactSeeds); i++ {
		seed := &run.out.PriorityFactSeeds[i]
		seed.RenderedSourceTable = "character_states"
		seed.Fact = prepareTurnAttachWholeSourceContext([]prepareTurnPriorityMemoryFact{seed.Fact}, seed.Fact.SourcePath, seed.Fact.Text)[0]
		seed.Fact.TemporalContext = mapFromAny(item["temporal_context"])
	}
}

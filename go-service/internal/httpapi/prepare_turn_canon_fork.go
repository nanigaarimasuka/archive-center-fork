package httpapi

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// prepareTurnCanonProjection are the canonical states chosen for a recall.
type prepareTurnCanonProjection struct {
	run *prepareTurnAssembly
	out *prepareTurnInjectionAssembly
	// worldRules are the signatures of the world rules delivered on their own.
	worldRules map[string]bool
	latestTurn map[string]int // of the scene and of the world

	lines                                    []string // all, in order
	events, characters, relationships, world []string

	untrue                  int // left out because they are not current truth
	irrelevant              int
	irrelevantRelationships int
	rosterOnly              int // layers whose characters have only names
	typeCounts              map[string]int
}

// projectCanon adds the current states of characters, relationships and the world.
func (run *prepareTurnAssembly) projectCanon(out *prepareTurnInjectionAssembly, selectedWorldRuleSignatures map[string]bool) prepareTurnCanonProjection {
	canon := prepareTurnCanonProjection{run: run, out: out, worldRules: selectedWorldRuleSignatures, latestTurn: map[string]int{}, typeCounts: map[string]int{}}
	for i := range run.canonicalLayers {
		if layer := &run.canonicalLayers[i]; canonicalLayerEligibleForCurrentTruth(*layer) {
			layerType := strings.TrimSpace(layer.LayerType)
			canon.latestTurn[layerType] = max(canon.latestTurn[layerType], canonicalLayerObservedTurn(layer))
		}
	}
	for i := range run.canonicalLayers {
		if len(canon.lines) >= run.recallLimit {
			break
		}
		canon.add(&run.canonicalLayers[i])
	}
	out.CanonText = makePrepareTurnSection("[Canonical State]", canon.lines)
	out.CanonEventText = makePrepareTurnSection("[Canonical Events]", canon.events)
	out.CanonCharacterText = makePrepareTurnSection("[Canonical Character States]", canon.characters)
	out.CanonRelationshipText = makePrepareTurnSection("[Canonical Relationships]", canon.relationships)
	out.CanonWorldText = makePrepareTurnSection("[Canonical World States]", canon.world)
	return canon
}

func canonicalLayerObservedTurn(layer *store.CanonicalStateLayer) int {
	return max(layer.TurnIndex, layer.SourceTurn, layer.LastVerifiedTurn)
}

func (canon *prepareTurnCanonProjection) add(layer *store.CanonicalStateLayer) {
	run := canon.run
	if !canonicalLayerEligibleForCurrentTruth(*layer) {
		canon.untrue++
		return
	}
	content := run.preparation.surface(layer.Content)
	if content == "" {
		return
	}
	layerType := extractionFirstNonEmpty(strings.TrimSpace(layer.LayerType), "state")
	selected := false
	switch layerType {
	case "relationship_state":
		selected = canon.addRelationships(layer)
	case "entity_state":
		selected = !canon.olderThanAnswer(layer) && canon.addEntities(layer)
	case "scene_state":
		if !canon.olderThanAnswer(layer) {
			content = prepareTurnSceneStateWithoutUnresolvedThreads(layer.Content)
			selected = content != "" && canon.addWorld(layer, layerType, content)
		}
	case "unresolved_threads":
	case "world_state":
		selected = canon.addWorld(layer, layerType, canon.worldContent(layer, content))
	default:
		// Canonical current-state layers are already truth-filtered. One exact
		// request/scene term is sufficient here; the stricter historical-memory
		// threshold would discard concise location/state facts.
		terms := prepareTurnDistinctiveRecallTerms(strings.TrimSpace(run.rawSupportQuery + "\n" + run.worldQuery))
		if selected = prepareTurnDistinctiveRecallOverlapCount(terms, content) > 0; selected {
			canon.append(&canon.world, layer, "world_state", layerType, "general", layerType+": "+content)
		}
	}
	if !selected {
		canon.irrelevant++
		return
	}
	canon.typeCounts[layerType]++
}

// olderThanAnswer tells whether the story has gone on since the layer was made.
func (canon *prepareTurnCanonProjection) olderThanAnswer(layer *store.CanonicalStateLayer) bool {
	answered := canon.run.recollectionContext.latestAssistantTurn
	return layer.TurnIndex > 0 && answered > 0 && layer.TurnIndex < answered
}

func (canon *prepareTurnCanonProjection) append(group *[]string, layer *store.CanonicalStateLayer, lane, occurrence, visibility, text string) {
	line := "- " + text
	canon.lines = append(canon.lines, line)
	*group = append(*group, line)
	appendPrepareTurnPrioritySourceMetadata(canon.out, lane, "canonical_state_layers", "required", line,
		prepareTurnPriorityStoredOccurrence("canonical_state_layers", layer.ID, occurrence),
		prepareTurnPriorityStoredRowID(layer.ID), canonicalLayerObservedTurn(layer), layer.Confidence, layer.Confidence > 0, visibility, "", nil)
}

func (canon *prepareTurnCanonProjection) addRelationships(layer *store.CanonicalStateLayer) bool {
	run := canon.run
	text, dropped := prepareTurnRelevantCanonicalRelationshipSurface(layer.Content, run.rawUserInput, run.entityScope.Scene, run.entityScope.Known)
	canon.irrelevantRelationships += dropped
	if text != "" {
		canon.append(&canon.relationships, layer, "subjective_relationship", "relationship", "source_scoped", "relationship_state: "+text)
	}
	return text != ""
}

// addEntities adds the relevant ones of the events, the characters in the
// scene, and the background and items.
func (canon *prepareTurnCanonProjection) addEntities(layer *store.CanonicalStateLayer) bool {
	run, before := canon.run, len(canon.lines)
	entity := run.preparation.sourceMap(layer.Content)
	add := func(group *[]string, lane, query, fallbackQuery string, subset map[string]any) {
		if len(subset) == 0 {
			return
		}
		encoded, _ := json.Marshal(subset)
		text := compactPrepareTurnLine(string(encoded), 0)
		if text != "" && prepareTurnRequestFirstRelevant(query, fallbackQuery, text) {
			canon.append(group, layer, lane, "entity", "general", "entity_state: "+text)
		}
	}
	if events, ok := entity["events"]; ok {
		add(&canon.events, "event_recent", run.memoryQuery, "", map[string]any{"events": events})
	}
	if characters, ok := entity["characters"]; ok {
		if present, ok := prepareTurnCanonicalCharactersForScene(characters, run.objectiveEntityNames); ok {
			add(&canon.characters, "character_objective", run.objectiveQuery, "", map[string]any{"characters": present})
		} else {
			canon.rosterOnly++
		}
	}
	world := map[string]any{}
	for _, key := range []string{"background", "items"} {
		if value, ok := entity[key]; ok {
			world[key] = value
		}
	}
	add(&canon.world, "world_state", run.rawSupportQuery, run.worldQuery, world)
	return len(canon.lines) > before
}

// addWorld adds the state of the scene or of the world if it is relevant,
// telling whether it is the latest one.
func (canon *prepareTurnCanonProjection) addWorld(layer *store.CanonicalStateLayer, layerType, content string) bool {
	if !prepareTurnRequestFirstRelevant(canon.run.rawSupportQuery, canon.run.worldQuery, content) {
		return false
	}
	label := layerType
	if turn := canonicalLayerObservedTurn(layer); turn > 0 {
		status := "historical"
		if turn == canon.latestTurn[layerType] {
			status = "latest_observed"
		}
		label = fmt.Sprintf("%s [%s turn=%d]", layerType, status, turn)
	}
	canon.append(&canon.world, layer, "world_state", layerType, "general", label+": "+content)
	return true
}

// worldContent is the text of a world state without the rules that are
// delivered on their own, or empty if it says nothing else.
func (canon *prepareTurnCanonProjection) worldContent(layer *store.CanonicalStateLayer, content string) string {
	state := maps.Clone(mapFromAny(canon.run.preparation.payload(layer.Content)))
	if len(state) == 0 {
		return content
	}
	if stored, ok := state["rules"]; ok {
		rules := []any{}
		for _, rule := range sliceFromAny(stored) {
			if signature := canon.run.worldStateRuleSignature(layer.ChatSessionID, rule); signature == "" || !canon.worldRules[signature] {
				rules = append(rules, rule)
			}
		}
		if len(rules) == 0 {
			delete(state, "rules")
		} else {
			state["rules"] = rules
		}
	}
	for key, value := range state {
		if key != "version" && key != "confidence" && key != "verification" && hasMeaningfulPayload(value) {
			return prepareTurnSurfaceText(state)
		}
	}
	return ""
}

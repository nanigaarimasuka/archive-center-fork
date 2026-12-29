package httpapi

import "strings"

// inputAnchorKinds is how many kinds of anchors inputAnchorCount looks for.
const inputAnchorKinds = 7

// inputAnchorCount counts what the turn can be tied to: the recent chat, the
// resume pack, a scene, an entity, open threads, episodes and storylines.
func (run *prepareTurnRun) inputAnchorCount() int {
	hasScene, hasEntity := false, false
	for _, state := range run.activeStates {
		switch strings.ToLower(strings.TrimSpace(state.StateType)) {
		case "scene":
			hasScene = true
		case "entity", "character", "npc":
			hasEntity = true
		}
	}
	for _, layer := range run.canonicalLayers {
		kind := strings.ToLower(layer.LayerType)
		hasScene = hasScene || strings.Contains(kind, "scene") || strings.Contains(kind, "world")
		hasEntity = hasEntity || strings.Contains(kind, "entity") || strings.Contains(kind, "character")
	}
	count := 0
	for _, found := range [inputAnchorKinds]bool{
		len(run.chatLogs) > 0,
		run.resumePack != nil && strings.TrimSpace(run.resumePack.AssembledText) != "",
		hasScene, hasEntity,
		len(run.pendingThreads) > 0, len(run.episodeSums) > 0, len(run.storylines) > 0,
	} {
		if found {
			count++
		}
	}
	return count
}

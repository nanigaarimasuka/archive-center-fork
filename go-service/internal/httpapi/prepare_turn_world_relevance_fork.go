package httpapi

import (
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// prepareTurnWorldRuleRelevance decides which world rules apply to a request.
// It only reads, so the rules of a long session are weighed concurrently.
type prepareTurnWorldRuleRelevance struct {
	rawQuery, query string
	sceneTerms      []string       // what the current scene is about
	sceneNeedles    []string       // the names of who is in it
	hydrated        map[int64]bool // rules the vector search found
}

// prepareTurnWorldRulePersistent reports a rule that applies everywhere.
func prepareTurnWorldRulePersistent(wr *store.WorldRule) bool {
	scope := strings.ToLower(strings.TrimSpace(wr.Scope))
	return wr.Pinned || scope == "root" || scope == "global"
}

func (r *prepareTurnWorldRuleRelevance) of(wr *store.WorldRule, desc string) bool {
	if prepareTurnWorldRulePersistent(wr) || (wr.ID > 0 && r.hydrated[wr.ID]) {
		return true
	}
	bindings := 0
	descNeedle := normalizePrepareTurnEntityNeedle(desc)
	for _, needle := range r.sceneNeedles {
		if strings.Contains(descNeedle, needle) {
			bindings++
		}
	}
	if bindings > 1 {
		return true
	}
	scope := strings.ToLower(strings.TrimSpace(wr.Scope))
	sceneScoped := scope == "location" || scope == "region" || scope == "area" || scope == "place"
	if sceneScoped && strings.TrimSpace(wr.ScopeName) != "" && prepareTurnRecallContainsAnchor(r.query, wr.ScopeName) {
		return true
	}
	if len(r.sceneTerms) > 0 && prepareTurnDistinctiveRecallOverlapCount(r.sceneTerms, desc) > 0 {
		return true
	}
	return !sceneScoped && prepareTurnRequestFirstRelevant(r.rawQuery, r.query, desc, wr.ScopeName, wr.Key)
}

// worldRuleDescription is the rule as a line of text.
func (run *prepareTurnAssembly) worldRuleDescription(wr store.WorldRule) string {
	desc := strings.TrimSpace(wr.Key)
	if desc == "" {
		desc = strings.TrimSpace(wr.Scope)
	}
	if value := run.preparation.surface(wr.ValueJSON); value != "" {
		desc = strings.TrimSpace(desc + ": " + value)
	}
	return desc
}

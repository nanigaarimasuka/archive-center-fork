package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// World rules: R1 read, R2 write

func (s *Server) handleWorldRulesGet(w http.ResponseWriter, r *http.Request) {
	sid := r.PathValue("chat_session_id")
	if sid == "" {
		writeError(w, http.StatusBadRequest, "missing_param", "chat_session_id is required")
		return
	}
	items, err := s.Store.ListWorldRules(r.Context(), sid)
	if err != nil {
		if errors.Is(err, store.ErrNotEnabled) {
			items = nil
		} else {
			writeInternalError(w, err.Error())
			return
		}
	}
	responseItems := worldRuleResponseItems(items, "")
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"items":  responseItems,
		"count":  len(responseItems),
	})
}

func (s *Server) handleWorldRulesInherited(w http.ResponseWriter, r *http.Request) {
	sid := r.PathValue("chat_session_id")
	if sid == "" {
		writeError(w, http.StatusBadRequest, "missing_param", "chat_session_id is required")
		return
	}
	activeScope := strings.TrimSpace(r.URL.Query().Get("active_scope"))
	scopeName := strings.TrimSpace(r.URL.Query().Get("scope_name"))
	if activeScope == "" {
		if saved, _, err := s.resolveActiveScope(r.Context(), sid); err == nil && saved != nil {
			activeScope = strings.TrimSpace(saved.ActiveScope)
			if scopeName == "" {
				scopeName = strings.TrimSpace(saved.ScopeName)
			}
		} else if err != nil {
			writeInternalError(w, err.Error())
			return
		}
	}
	if activeScope == "" {
		activeScope = "root"
	}
	if !isValidWorldRuleScope(activeScope) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"status": "error",
			"detail": "active_scope must be one of [root region location faction system session]",
		})
		return
	}
	scopeChain := worldRuleScopeChain(activeScope)
	items, err := s.Store.ListInheritedWorldRules(r.Context(), sid, activeScope, scopeName)
	if err != nil {
		if errors.Is(err, store.ErrNotEnabled) {
			items = nil
		} else {
			writeInternalError(w, err.Error())
			return
		}
	}
	rules := worldRuleResponseItems(items, activeScope)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":       "ok",
		"active_scope": activeScope,
		"scope_name":   nullableString(scopeName),
		"scope_chain":  scopeChain,
		"rules":        rules,
		"count":        len(rules),
	})
}

func (s *Server) handleWorldRulePatch(w http.ResponseWriter, r *http.Request) {
	ruleID, ok := parseNarrativeInt64Path(w, r, "rule_id")
	if !ok {
		return
	}
	mutator, ok := s.Store.(interface {
		PatchWorldRule(context.Context, int64, map[string]any) ([]string, error)
	})
	if !ok {
		writeShadowGuard(w, "PATCH /world-rules/{rule_id}")
		return
	}
	payload, err := decodeNarrativeJSONMap(r)
	if err != nil {
		writeBadRequest(w, "invalid JSON body")
		return
	}
	updates, err := normalizeWorldRulePatchPayload(payload)
	if err != nil {
		writeBadRequest(w, err.Error())
		return
	}
	updatedFields, err := mutator.PatchWorldRule(r.Context(), ruleID, updates)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeNotFound(w, fmt.Sprintf("world rule %d not found", ruleID))
			return
		}
		if errors.Is(err, store.ErrNotEnabled) {
			writeShadowGuard(w, "PATCH /world-rules/{rule_id}")
			return
		}
		writeInternalError(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "rule_id": ruleID, "updated_fields": updatedFields})
}

func (s *Server) handleWorldRuleTrust(w http.ResponseWriter, r *http.Request) {
	ruleID, ok := parseNarrativeInt64Path(w, r, "rule_id")
	if !ok {
		return
	}
	mutator, ok := s.Store.(interface {
		PatchWorldRuleTrust(context.Context, int64, map[string]any) ([]string, error)
	})
	if !ok {
		writeShadowGuard(w, "PATCH /world-rules/{rule_id}/trust")
		return
	}
	payload, err := decodeNarrativeJSONMap(r)
	if err != nil {
		writeBadRequest(w, "invalid JSON body")
		return
	}
	updates, err := normalizeWorldRuleTrustPayload(payload)
	if err != nil {
		writeBadRequest(w, err.Error())
		return
	}
	updatedFields, err := mutator.PatchWorldRuleTrust(r.Context(), ruleID, updates)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeNotFound(w, fmt.Sprintf("world rule %d not found", ruleID))
			return
		}
		if errors.Is(err, store.ErrNotEnabled) {
			writeShadowGuard(w, "PATCH /world-rules/{rule_id}/trust")
			return
		}
		writeInternalError(w, err.Error())
		return
	}
	resp := map[string]any{"status": "ok", "rule_id": ruleID, "updated_fields": updatedFields}
	for _, key := range []string{"pinned", "suppressed", "user_corrected"} {
		if val, exists := updates[key]; exists {
			resp[key] = val
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleWorldRuleDelete(w http.ResponseWriter, r *http.Request) {
	ruleID, ok := parseNarrativeInt64Path(w, r, "rule_id")
	if !ok {
		return
	}
	mutator, ok := s.Store.(interface {
		DeleteWorldRule(context.Context, int64) error
	})
	if !ok {
		writeShadowGuard(w, "DELETE /world-rules/{rule_id}")
		return
	}
	if err := mutator.DeleteWorldRule(r.Context(), ruleID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeNotFound(w, fmt.Sprintf("world rule %d not found", ruleID))
			return
		}
		if errors.Is(err, store.ErrNotEnabled) {
			writeShadowGuard(w, "DELETE /world-rules/{rule_id}")
			return
		}
		writeInternalError(w, err.Error())
		return
	}
	sid := strings.TrimSpace(r.URL.Query().Get("chat_session_id"))
	vectorCleanup := map[string]any{"attempted": false, "ok": true, "skipped_reason": "chat_session_id_not_provided"}
	if sid != "" {
		vectorCleanup = s.deleteDerivedArtifactVectorDocuments(r.Context(), sid, "world_rule", ruleID)
	}
	status := "ok"
	if ok, _ := vectorCleanup["ok"].(bool); !ok {
		status = "partial_error"
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": status, "deleted_id": ruleID, "vector_cleanup": vectorCleanup})
}

func normalizeWorldRulePatchPayload(payload map[string]any) (map[string]any, error) {
	updates := make(map[string]any)
	for _, key := range []string{"scope", "scope_name", "category", "key", "genre"} {
		val, exists := payload[key]
		if !exists {
			continue
		}
		rawText, ok := storylineNullableStringPatchValue(val)
		if !ok {
			return nil, fmt.Errorf("%s must be a string or null", key)
		}
		text, _ := rawText.(string)
		if key == "scope" {
			text = store.NormalizeWorldRuleScope(firstNonEmpty(strings.TrimSpace(text), "root"))
			if !isValidWorldRuleScope(text) {
				return nil, fmt.Errorf("invalid scope: %s", text)
			}
		}
		if key == "key" && strings.TrimSpace(text) == "" {
			return nil, fmt.Errorf("key must be a non-empty string")
		}
		if key == "scope_name" && strings.TrimSpace(text) == "" {
			updates[key] = nil
			continue
		}
		updates[key] = text
	}
	if val, exists := payload["value_json"]; exists {
		updates["value_json"] = normalizeWorldRuleValueJSON(val)
	} else if val, exists := payload["value"]; exists {
		updates["value_json"] = normalizeWorldRuleValueJSON(val)
	}
	if val, exists := payload["source_turn"]; exists {
		i, ok := storylineIntPatchValue(val)
		if !ok || i < 0 {
			return nil, fmt.Errorf("source_turn must be a non-negative integer")
		}
		updates["source_turn"] = i
	}
	return updates, nil
}

func normalizeWorldRuleTrustPayload(payload map[string]any) (map[string]any, error) {
	updates := make(map[string]any)
	for _, key := range []string{"pinned", "suppressed", "user_corrected"} {
		val, exists := payload[key]
		if !exists {
			continue
		}
		b, ok := val.(bool)
		if !ok {
			return nil, fmt.Errorf("%s must be a boolean", key)
		}
		updates[key] = b
	}
	return updates, nil
}

func normalizeWorldRuleValueJSON(val any) string {
	if val == nil {
		return ""
	}
	if text, ok := val.(string); ok {
		text = strings.TrimSpace(text)
		if text == "" {
			return ""
		}
		var decoded any
		if err := json.Unmarshal([]byte(text), &decoded); err == nil {
			return mustCompactJSON(decoded)
		}
		return mustCompactJSON(text)
	}
	return mustCompactJSON(val)
}

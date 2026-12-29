package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func statusSchemaProposalFromCreateRequest(req statusSchemaCreateRequest) (store.StatusSchemaProposal, error) {
	sid := strings.TrimSpace(req.ChatSessionID)
	if sid == "" {
		return store.StatusSchemaProposal{}, errors.New("chat_session_id is required")
	}
	channel := statusSchemaNormalizeInputChannel(req.InputChannel)
	if channel == "" {
		return store.StatusSchemaProposal{}, errors.New("input_channel must be one of bootstrap, direct_json, portable_import")
	}
	schemaName := strings.TrimSpace(req.SchemaName)
	if schemaName == "" {
		return store.StatusSchemaProposal{}, errors.New("schema_name is required")
	}
	schemaJSON, err := statusSchemaCompactJSONObject(req.SchemaJSON, "schema_json")
	if err != nil {
		return store.StatusSchemaProposal{}, err
	}
	provenanceJSON, err := statusSchemaCompactOptionalJSONObject(req.ProvenanceJSON, "provenance_json")
	if err != nil {
		return store.StatusSchemaProposal{}, err
	}
	if channel == "portable_import" && provenanceJSON == "" {
		return store.StatusSchemaProposal{}, errors.New("provenance_json is required for portable_import")
	}
	return store.StatusSchemaProposal{
		ChatSessionID:  sid,
		InputChannel:   channel,
		ProposalState:  "pending_review",
		SchemaName:     schemaName,
		RulesetLabel:   strings.TrimSpace(req.RulesetLabel),
		SchemaJSON:     schemaJSON,
		ProvenanceJSON: provenanceJSON,
	}, nil
}

func statusSchemaProposalFromStore(item store.StatusSchemaProposal) statusSchemaProposalResponse {
	return statusSchemaProposalResponse{
		ID:             item.ID,
		ChatSessionID:  item.ChatSessionID,
		InputChannel:   item.InputChannel,
		ProposalState:  item.ProposalState,
		SchemaName:     item.SchemaName,
		RulesetLabel:   item.RulesetLabel,
		SchemaJSON:     item.SchemaJSON,
		ProvenanceJSON: item.ProvenanceJSON,
		ReviewNote:     item.ReviewNote,
		Reviewer:       item.Reviewer,
		ReviewedAt:     item.ReviewedAt,
		CreatedAt:      item.CreatedAt,
		UpdatedAt:      item.UpdatedAt,
	}
}

func statusSchemaTruthBoundaryValue() statusSchemaTruthBoundary {
	return statusSchemaTruthBoundary{
		ProposalOnly:                 true,
		CanonicalStatusWriter:        false,
		ReviewRequiredBeforeCanon:    true,
		ApprovalRegistersSchema:      false,
		CurrentValueWritesAllowed:    false,
		EffectLifecycleWritesAllowed: false,
		ArbitraryCodeFormulaAllowed:  false,
		AcceptedInputChannels:        []string{"bootstrap", "direct_json", "portable_import"},
		AcceptedReviewStates:         []string{"approved", "rejected", "needs_revision"},
	}
}

func statusSchemaVectorPolicyValue() statusSchemaVectorPolicy {
	return statusSchemaVectorPolicy{
		ChromaLinked:          true,
		VectorLane:            "chroma_support_only",
		Tier:                  "status_schema_proposal",
		SourceTable:           "status_schema_proposals",
		HydrateRequired:       true,
		CanonicalTruthSource:  "mariadb.status_schema_proposals",
		TruthWriter:           false,
		IndexPendingProposals: true,
		IndexReviewedStates:   true,
	}
}

func statusSchemaRegistryPolicyValue() statusSchemaRegistryPolicy {
	return statusSchemaRegistryPolicy{
		CanonicalSchemaRegistry:     true,
		RequiresApprovedProposal:    true,
		CurrentValueWritesAllowed:   false,
		EffectLifecycleAllowed:      false,
		HardcodedStatusNamesAllowed: false,
		AcceptedOwnerScopes:         []string{"character", "party", "faction", "world", "entity", "session"},
		AcceptedValueKinds:          []string{"scalar", "resource", "enum", "boolean", "clock", "tags", "note", "derived"},
		VectorLane:                  "chroma_support_only",
		VectorTier:                  "status_schema_definition",
		VectorSourceTable:           "status_schema_registry",
		HydrateRequired:             true,
	}
}

func statusCurrentValuePolicyValue() statusCurrentValuePolicy {
	return statusCurrentValuePolicy{
		CanonicalCurrentValueWriter: true,
		RequiresActiveRegistry:      true,
		EvidenceRequired:            true,
		HistoryWritesAllowed:        false,
		EffectLifecycleAllowed:      false,
		VectorTruthWriter:           false,
		DirectDerivedWritesAllowed:  false,
		AcceptedOwnerScopes:         []string{"character", "party", "faction", "world", "entity", "session"},
		AcceptedValueKinds:          []string{"scalar", "resource", "enum", "boolean", "clock", "tags", "note"},
		CanonicalTruthSource:        "mariadb.status_current_values",
	}
}

func statusLifecyclePolicyValue() statusLifecyclePolicy {
	return statusLifecyclePolicy{
		ChangeEventLedgerWriter:      true,
		EffectLifecycleWriter:        true,
		RequiresActiveRegistry:       true,
		EvidenceRequired:             true,
		RequiresStoryClockForEffects: true,
		CurrentValueMutationAllowed:  false,
		VectorTruthWriter:            false,
		AcceptedEventKinds:           []string{"set", "change", "reaffirm", "reversal", "recovery", "correction", "reveal", "resolve", "uncertain", "clear", "event_observed", "increase", "decrease", "effect_applied", "effect_expired", "effect_cleared"},
		AcceptedEffectKinds:          []string{"temporary_effect", "buff", "debuff", "injury", "cooldown"},
		AcceptedEffectStates:         []string{"pending", "active", "expired", "cleared"},
		CanonicalEventSource:         "mariadb.status_change_events",
		CanonicalEffectSource:        "mariadb.status_effects",
	}
}

func statusQueryProjectionPolicyValue() statusQueryProjectionPolicy {
	return statusQueryProjectionPolicy{
		CanonFirstQuery:                   true,
		SemanticMemoryFallbackAsTruth:     false,
		ExternalRuntimeAuthoritySupported: true,
		ExternalRuntimeOverridesArchive:   true,
		UnknownStatusCreatesCanon:         false,
		UnknownStatusProposalOnly:         true,
		VectorTruthWriter:                 false,
		AcceptedAuthorityModes:            []string{"auto", "archive_canonical", "external_runtime"},
		AcceptedProjectionDensities:       []string{"auto", "full", "light"},
		CanonicalValueSource:              "mariadb.status_current_values",
		CanonicalEffectSource:             "mariadb.status_effects",
	}
}

func statusSchemaRegistryCounts(definitions []store.StatusSchemaDefinition) map[string]int {
	counts := map[string]int{"total": len(definitions)}
	for _, definition := range definitions {
		state := strings.TrimSpace(definition.RegistryState)
		if state == "" {
			state = "active"
		}
		counts[state]++
	}
	return counts
}

func statusCurrentValueCounts(values []store.StatusCurrentValue) map[string]int {
	counts := map[string]int{"total": len(values)}
	for _, value := range values {
		scope := strings.TrimSpace(value.OwnerScope)
		if scope == "" {
			scope = "unknown"
		}
		counts["owner_scope:"+scope]++
	}
	return counts
}

func statusChangeEventCounts(events []store.StatusChangeEvent) map[string]int {
	counts := map[string]int{"total": len(events)}
	for _, event := range events {
		kind := strings.TrimSpace(event.EventKind)
		if kind == "" {
			kind = "unknown"
		}
		counts["event_kind:"+kind]++
	}
	return counts
}

func statusEffectCounts(effects []store.StatusEffect) map[string]int {
	counts := map[string]int{"total": len(effects)}
	for _, effect := range effects {
		state := strings.TrimSpace(effect.EffectState)
		if state == "" {
			state = "active"
		}
		counts[state]++
	}
	return counts
}

func statusProjectionCounts(items []statusProjectionItem) map[string]int {
	counts := map[string]int{"total": len(items)}
	for _, item := range items {
		counts["density:"+item.Density]++
		counts["authority:"+item.AuthorityMode]++
		counts["source:"+item.ValueSource]++
	}
	return counts
}

// statusQueryResultState tells how far the found items answer the query.
func statusQueryResultState(items []statusProjectionItem) string {
	result := "archive_value_missing"
	for _, item := range items {
		switch item.ValueSource {
		case "archive_current", "external_runtime":
			return "answered"
		case "external_value_required":
			result = "external_value_required"
		}
	}
	return result
}

func statusQueryProposalGateResponse(sid string, req statusQueryRequest, reason string) statusQueryResponse {
	suggestedKey := statusSuggestedProposalKey(req)
	return statusQueryResponse{
		Status:          "ok",
		ContractVersion: statusSchemaQueryContractVersion,
		ChatSessionID:   sid,
		ResultState:     "proposal_required",
		Definitions:     []store.StatusSchemaDefinition{},
		Projection:      []statusProjectionItem{},
		ProposalGate: statusProposalGate{
			Required:              true,
			Reason:                reason,
			SuggestedStatusKey:    suggestedKey,
			ProposalOnly:          true,
			AutoCanonWriteAllowed: false,
			ProposalTemplate:      statusProposalTemplate(req, suggestedKey),
		},
		Policy: statusQueryProjectionPolicyValue(),
	}
}

func statusSuggestedProposalKey(req statusQueryRequest) string {
	if statusSchemaValidKey(strings.TrimSpace(req.StatusKey)) {
		return strings.TrimSpace(req.StatusKey)
	}
	for _, key := range req.CandidateKeys {
		if statusSchemaValidKey(strings.TrimSpace(key)) {
			return strings.TrimSpace(key)
		}
	}
	return ""
}

func statusProposalTemplate(req statusQueryRequest, key string) map[string]any {
	if key == "" {
		return nil
	}
	ownerScope := strings.TrimSpace(req.OwnerScope)
	if ownerScope == "" {
		ownerScope = "<review_required>"
	}
	return map[string]any{
		"input_channel":   "direct_json",
		"schema_name":     "status_schema",
		"review_required": true,
		"schema_json": map[string]any{
			"stats": []map[string]any{
				{
					"status_key":  key,
					"label":       key,
					"owner_scope": ownerScope,
					"value_kind":  "<review_required>",
					"note":        "Query saw an unregistered status key; review schema before import.",
				},
			},
		},
	}
}

func (s *Server) buildStatusProjection(ctx context.Context, query statusListQuery, definitions []store.StatusSchemaDefinition, requestedAuthority, requestedDensity string, externalValues []statusExternalRuntimeValue, queryFocused bool) ([]statusProjectionItem, error) {
	values, err := s.statusCurrentValues(ctx, query)
	if err != nil {
		return nil, err
	}
	effects, err := s.statusEffects(ctx, query, "active")
	if err != nil {
		return nil, err
	}
	external := statusNormalizeExternalValues(externalValues)
	out := make([]statusProjectionItem, 0, len(definitions))
	for _, definition := range definitions {
		density := statusDefinitionProjectionDensity(definition, requestedDensity, queryFocused)
		authority := statusDefinitionAuthorityMode(definition, requestedAuthority)
		add := func(source, text string) *statusProjectionItem {
			out = append(out, statusProjectionItem{
				Definition: definition, AuthorityMode: authority, ValueSource: source, Density: density,
				ProjectionText: extractionFirstNonEmpty(definition.Label, definition.StatusKey) + ": " + text,
			})
			return &out[len(out)-1]
		}
		if authority == "external_runtime" {
			matches := statusExternalValuesForDefinition(external, definition, query.ownerID)
			if len(matches) == 0 && queryFocused {
				add("external_value_required", "delegated to external runtime; value not supplied")
			}
			for _, value := range matches {
				if density == "full" {
					add("external_runtime", value.ValueJSON+" (external_runtime)").ExternalRuntime = &value
				} else {
					add("external_runtime", "external runtime value available")
				}
			}
			continue
		}
		matches := statusValuesForDefinition(values, definition, query.ownerID)
		if len(matches) == 0 && queryFocused {
			add("archive_value_missing", "registered but no archive current value")
		}
		for _, value := range matches {
			active := statusEffectsForValue(effects, value)
			count := "; active_effects=" + strconv.Itoa(len(active))
			if density == "full" {
				item := add("archive_current", value.ValueJSON+count)
				item.Value, item.Effects = &value, active
			} else {
				add("archive_current", "current value available"+count)
			}
		}
	}
	return out, nil
}

func (s *Server) statusCurrentValues(ctx context.Context, query statusListQuery) ([]store.StatusCurrentValue, error) {
	return statusRowsOf(s, func(st store.StatusCurrentValueStore) ([]store.StatusCurrentValue, error) {
		return st.ListStatusCurrentValues(ctx, query.sid, query.ownerScope, query.ownerID, query.statusKey, query.limit)
	})
}

func (s *Server) statusEffects(ctx context.Context, query statusListQuery, state string) ([]store.StatusEffect, error) {
	return statusRowsOf(s, func(st store.StatusLifecycleStore) ([]store.StatusEffect, error) {
		return st.ListStatusEffects(ctx, query.sid, query.ownerScope, query.ownerID, state, query.limit)
	})
}

func statusMatchDefinitions(definitions []store.StatusSchemaDefinition, statusKey string, candidateKeys []string, queryText, ownerScope string) []store.StatusSchemaDefinition {
	if strings.TrimSpace(statusKey) != "" {
		return statusFilterDefinitions(definitions, statusKey, ownerScope)
	}
	candidates := map[string]bool{}
	for _, key := range candidateKeys {
		key = strings.TrimSpace(key)
		if statusSchemaValidKey(key) {
			candidates[strings.ToLower(key)] = true
		}
	}
	query := strings.ToLower(strings.TrimSpace(queryText))
	out := make([]store.StatusSchemaDefinition, 0, len(definitions))
	for _, definition := range definitions {
		if ownerScope != "" && definition.OwnerScope != ownerScope {
			continue
		}
		if candidates[strings.ToLower(definition.StatusKey)] {
			out = append(out, definition)
			continue
		}
		if query != "" {
			key := strings.ToLower(strings.TrimSpace(definition.StatusKey))
			label := strings.ToLower(strings.TrimSpace(definition.Label))
			if (key != "" && strings.Contains(query, key)) || (label != "" && strings.Contains(query, label)) {
				out = append(out, definition)
			}
		}
	}
	return out
}

func statusFilterDefinitions(definitions []store.StatusSchemaDefinition, statusKey, ownerScope string) []store.StatusSchemaDefinition {
	return keepOnly(definitions, func(definition store.StatusSchemaDefinition) bool {
		return (statusKey == "" || definition.StatusKey == statusKey) && (ownerScope == "" || definition.OwnerScope == ownerScope)
	})
}

func statusNormalizeExternalValues(values []statusExternalRuntimeValue) []statusExternalRuntimeProjection {
	out := make([]statusExternalRuntimeProjection, 0, len(values))
	for _, value := range values {
		statusKey := strings.TrimSpace(value.StatusKey)
		ownerScope := statusSchemaNormalizeOwnerScope(value.OwnerScope)
		ownerID := strings.TrimSpace(value.OwnerID)
		if !statusSchemaValidKey(statusKey) || ownerScope == "" || ownerID == "" {
			continue
		}
		valueJSON, err := statusSchemaCompactRawJSON(value.ValueJSON, "value_json")
		if err != nil {
			continue
		}
		evidenceJSON, _ := statusSchemaCompactOptionalRawJSON(value.EvidenceJSON, "evidence_json")
		out = append(out, statusExternalRuntimeProjection{
			StatusKey:    statusKey,
			OwnerScope:   ownerScope,
			OwnerID:      ownerID,
			ValueJSON:    valueJSON,
			EvidenceJSON: evidenceJSON,
			RuntimeName:  strings.TrimSpace(value.RuntimeName),
			UpdatedAt:    strings.TrimSpace(value.UpdatedAt),
		})
	}
	return out
}

func statusValuesForDefinition(values []store.StatusCurrentValue, definition store.StatusSchemaDefinition, ownerID string) []store.StatusCurrentValue {
	return keepOnly(values, func(value store.StatusCurrentValue) bool {
		return value.StatusKey == definition.StatusKey && value.OwnerScope == definition.OwnerScope && (ownerID == "" || value.OwnerID == ownerID)
	})
}

func statusEffectsForValue(effects []store.StatusEffect, value store.StatusCurrentValue) []store.StatusEffect {
	return keepOnly(effects, func(effect store.StatusEffect) bool {
		return effect.StatusKey == value.StatusKey && effect.OwnerScope == value.OwnerScope && effect.OwnerID == value.OwnerID
	})
}

// keepOnly is a new list of the items that fit.
func keepOnly[T any](items []T, fits func(T) bool) []T {
	out := make([]T, 0, len(items))
	for _, item := range items {
		if fits(item) {
			out = append(out, item)
		}
	}
	return out
}

func statusExternalValuesForDefinition(values []statusExternalRuntimeProjection, definition store.StatusSchemaDefinition, ownerID string) []statusExternalRuntimeProjection {
	return keepOnly(values, func(value statusExternalRuntimeProjection) bool {
		return value.StatusKey == definition.StatusKey && value.OwnerScope == definition.OwnerScope && (ownerID == "" || value.OwnerID == ownerID)
	})
}

func statusDefinitionAuthorityMode(definition store.StatusSchemaDefinition, requested string) string {
	requested = strings.TrimSpace(requested)
	if requested == "archive_canonical" || requested == "external_runtime" {
		return requested
	}
	options := statusDefinitionOptions(definition)
	if statusOptionBool(options, "external_runtime_authority") {
		return "external_runtime"
	}
	for _, key := range []string{"authority_mode", "value_authority", "runtime_authority"} {
		value := strings.ToLower(strings.TrimSpace(statusOptionString(options, key)))
		if value == "external_runtime" || value == "lua" || value == "lua_runtime" {
			return "external_runtime"
		}
	}
	return "archive_canonical"
}

func statusDefinitionProjectionDensity(definition store.StatusSchemaDefinition, requested string, queryFocused bool) string {
	requested = strings.TrimSpace(requested)
	if requested == "full" || requested == "light" {
		return requested
	}
	if queryFocused {
		return "full"
	}
	options := statusDefinitionOptions(definition)
	optionDensity := strings.ToLower(strings.TrimSpace(statusOptionString(options, "projection_density")))
	if optionDensity == "full" || optionDensity == "light" {
		return optionDensity
	}
	if statusOptionBool(options, "scene_blocking") || statusOptionBool(options, "critical") {
		return "full"
	}
	return "light"
}

func statusDefinitionOptions(definition store.StatusSchemaDefinition) map[string]any {
	raw := strings.TrimSpace(definition.OptionsJSON)
	if raw == "" {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

func statusOptionString(options map[string]any, key string) string {
	text, _ := options[key].(string)
	return text
}

func statusOptionBool(options map[string]any, key string) bool {
	yes, _ := options[key].(bool)
	text := statusOptionString(options, key)
	return yes || strings.EqualFold(text, "true") || strings.EqualFold(text, "yes")
}

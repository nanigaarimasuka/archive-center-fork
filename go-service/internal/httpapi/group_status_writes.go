package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// statusRegistryError is an error of the registry, not of the request.
type statusRegistryError struct{ error }

func (e statusRegistryError) Unwrap() error { return e.error }

// statusWriteTarget is the status of one owner that a request writes about.
type statusWriteTarget struct{ sid, statusKey, ownerScope, ownerID string }

func newStatusWriteTarget(sid, statusKey, ownerScope, ownerID string) (statusWriteTarget, error) {
	target := statusWriteTarget{strings.TrimSpace(sid), strings.TrimSpace(statusKey), statusSchemaNormalizeOwnerScope(ownerScope), strings.TrimSpace(ownerID)}
	switch {
	case target.sid == "":
		return target, errors.New("chat_session_id is required")
	case !statusSchemaValidKey(target.statusKey):
		return target, errors.New("status_key is invalid")
	case target.ownerScope == "":
		return target, errors.New("owner_scope is invalid")
	case target.ownerID == "":
		return target, errors.New("owner_id is required")
	}
	return target, nil
}

func (target statusWriteTarget) definition(ctx context.Context, registry store.StatusSchemaRegistryStore) (store.StatusSchemaDefinition, error) {
	definition, err := registry.GetStatusSchemaDefinitionByKey(ctx, target.sid, target.statusKey, target.ownerScope)
	if err != nil {
		return definition, statusRegistryError{err}
	}
	return definition, nil
}

func statusCurrentValueFromWriteRequest(ctx context.Context, registry store.StatusSchemaRegistryStore, req statusCurrentValueWriteRequest) (definition store.StatusSchemaDefinition, value store.StatusCurrentValue, err error) {
	target, err := newStatusWriteTarget(req.ChatSessionID, req.StatusKey, req.OwnerScope, req.OwnerID)
	if err != nil {
		return definition, value, err
	}
	valueJSON, err := statusSchemaCompactRawJSON(req.ValueJSON, "value_json")
	if err != nil {
		return definition, value, err
	}
	evidenceJSON, err := statusSchemaCompactRawJSON(req.EvidenceJSON, "evidence_json")
	if err != nil {
		return definition, value, err
	}
	if definition, err = target.definition(ctx, registry); err != nil {
		return definition, value, err
	}
	valueKind := statusSchemaNormalizeValueKind(definition.ValueKind)
	if valueKind == "" {
		return definition, value, errors.New("registered value_kind is invalid")
	}
	if err := statusCurrentValueMatchesKind(valueJSON, valueKind); err != nil {
		return definition, value, err
	}
	return definition, store.StatusCurrentValue{
		ChatSessionID: target.sid,
		RegistryID:    definition.ID,
		StatusKey:     definition.StatusKey,
		OwnerScope:    definition.OwnerScope,
		OwnerID:       target.ownerID,
		OwnerLabel:    strings.TrimSpace(req.OwnerLabel),
		ValueKind:     valueKind,
		ValueJSON:     valueJSON,
		EvidenceJSON:  evidenceJSON,
		SourceTurn:    req.SourceTurn,
		WriteState:    "current",
	}, nil
}

func statusChangeEventFromWriteRequest(ctx context.Context, registry store.StatusSchemaRegistryStore, req statusChangeEventWriteRequest) (definition store.StatusSchemaDefinition, event store.StatusChangeEvent, err error) {
	target, err := newStatusWriteTarget(req.ChatSessionID, req.StatusKey, req.OwnerScope, req.OwnerID)
	if err != nil {
		return definition, event, err
	}
	eventKind := statusNormalizeEventKind(req.EventKind)
	if eventKind == "" {
		return definition, event, errors.New("event_kind must be one of " + strings.Join(statusEventKinds, ", "))
	}
	evidenceJSON, err := statusSchemaCompactRawJSON(req.EvidenceJSON, "evidence_json")
	if err != nil {
		return definition, event, err
	}
	previousValueJSON, err := statusSchemaCompactOptionalRawJSON(req.PreviousValueJSON, "previous_value_json")
	if err != nil {
		return definition, event, err
	}
	newValueJSON, err := statusSchemaCompactOptionalRawJSON(req.NewValueJSON, "new_value_json")
	if err != nil {
		return definition, event, err
	}
	if eventKind != "clear" && eventKind != "effect_expired" && eventKind != "effect_cleared" && newValueJSON == "" {
		return definition, event, errors.New("new_value_json is required for this event_kind")
	}
	storyClockJSON, err := statusSchemaCompactOptionalRawJSON(req.StoryClockJSON, "story_clock_json")
	if err != nil {
		return definition, event, err
	}
	if definition, err = target.definition(ctx, registry); err != nil {
		return definition, event, err
	}
	if statusSchemaNormalizeValueKind(definition.ValueKind) == "derived" {
		return definition, event, errors.New("derived status events are projection-only")
	}
	return definition, store.StatusChangeEvent{
		ChatSessionID:     target.sid,
		RegistryID:        definition.ID,
		StatusValueID:     req.StatusValueID,
		StatusKey:         definition.StatusKey,
		OwnerScope:        definition.OwnerScope,
		OwnerID:           target.ownerID,
		EventKind:         eventKind,
		PreviousValueJSON: previousValueJSON,
		NewValueJSON:      newValueJSON,
		EvidenceJSON:      evidenceJSON,
		SourceTurn:        req.SourceTurn,
		StoryClockJSON:    storyClockJSON,
		EventState:        "recorded",
	}, nil
}

func statusEffectFromWriteRequest(ctx context.Context, registry store.StatusSchemaRegistryStore, req statusEffectWriteRequest) (definition store.StatusSchemaDefinition, effect store.StatusEffect, err error) {
	target, err := newStatusWriteTarget(req.ChatSessionID, req.StatusKey, req.OwnerScope, req.OwnerID)
	if err != nil {
		return definition, effect, err
	}
	effectKind := statusNormalizeEffectKind(req.EffectKind)
	if effectKind == "" {
		return definition, effect, errors.New("effect_kind must be one of temporary_effect, buff, debuff, injury, cooldown")
	}
	state := statusNormalizeEffectState(firstNonEmptyStringLocal(req.EffectState, "active"))
	if state == "" {
		return definition, effect, errors.New("effect_state must be one of pending, active, expired, cleared")
	}
	evidenceJSON, err := statusSchemaCompactRawJSON(req.EvidenceJSON, "evidence_json")
	if err != nil {
		return definition, effect, err
	}
	startClockJSON, err := statusSchemaCompactJSONObject(req.StartClockJSON, "start_clock_json")
	if err != nil {
		return definition, effect, err
	}
	durationJSON, err := statusSchemaCompactOptionalJSONObject(req.DurationJSON, "duration_json")
	if err != nil {
		return definition, effect, err
	}
	expiresJSON, err := statusSchemaCompactOptionalJSONObject(req.ExpiresAtClockJSON, "expires_at_clock_json")
	if err != nil {
		return definition, effect, err
	}
	if durationJSON == "" && expiresJSON == "" {
		return definition, effect, errors.New("duration_json or expires_at_clock_json is required")
	}
	payloadJSON, err := statusSchemaCompactOptionalRawJSON(req.EffectPayloadJSON, "effect_payload_json")
	if err != nil {
		return definition, effect, err
	}
	if definition, err = target.definition(ctx, registry); err != nil {
		return definition, effect, err
	}
	if statusSchemaNormalizeValueKind(definition.ValueKind) == "derived" {
		return definition, effect, errors.New("derived status effects are projection-only")
	}
	return definition, store.StatusEffect{
		ChatSessionID:      target.sid,
		RegistryID:         definition.ID,
		StatusKey:          definition.StatusKey,
		OwnerScope:         definition.OwnerScope,
		OwnerID:            target.ownerID,
		EffectKind:         effectKind,
		EffectLabel:        strings.TrimSpace(req.EffectLabel),
		EffectPayloadJSON:  payloadJSON,
		EvidenceJSON:       evidenceJSON,
		SourceTurn:         req.SourceTurn,
		StartClockJSON:     startClockJSON,
		DurationJSON:       durationJSON,
		ExpiresAtClockJSON: expiresJSON,
		EffectState:        state,
	}, nil
}

func statusEffectStateUpdateFromRequest(req statusEffectStateRequest) (string, string, error) {
	state := statusNormalizeEffectState(req.EffectState)
	if state == "" {
		return "", "", errors.New("effect_state must be one of pending, active, expired, cleared")
	}
	evidenceJSON, err := statusSchemaCompactOptionalRawJSON(req.ClearedEvidenceJSON, "cleared_evidence_json")
	if err != nil {
		return "", "", err
	}
	if (state == "expired" || state == "cleared") && evidenceJSON == "" {
		return "", "", errors.New("cleared_evidence_json is required for expired or cleared effect_state")
	}
	return state, evidenceJSON, nil
}

func statusCurrentValueMatchesKind(valueJSON, valueKind string) error {
	var value any
	if err := json.Unmarshal([]byte(valueJSON), &value); err != nil {
		return errors.New("value_json must be valid JSON")
	}
	switch valueKind {
	case "boolean":
		if _, ok := value.(bool); !ok {
			return errors.New("boolean status value must be true or false")
		}
	case "tags":
		if _, ok := value.([]any); !ok {
			return errors.New("tags status value must be a JSON array")
		}
	case "note":
		if _, ok := value.(string); !ok {
			return errors.New("note status value must be a JSON string")
		}
	case "enum":
		if _, ok := value.(string); !ok {
			return errors.New("enum status value must be a JSON string")
		}
	case "derived":
		return errors.New("derived status values are projection-only and cannot be written directly")
	}
	return nil
}

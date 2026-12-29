package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// A repair is an explicit interpretation of an existing source. The source is
// read from storage; a summary is never presented as a new raw observation.
type adminStateRepairSource struct {
	Kind string `json:"kind"`
	ID   int64  `json:"id"`
	Turn int    `json:"turn,omitempty"`
}

type adminStateRepairEntry struct {
	OperationID      string                 `json:"operation_id,omitempty"`
	StatusKey        string                 `json:"status_key,omitempty"`
	OwnerScope       string                 `json:"owner_scope,omitempty"`
	OwnerID          string                 `json:"owner_id,omitempty"`
	PendingThreadKey string                 `json:"pending_thread_key,omitempty"`
	Replacement      map[string]any         `json:"replacement,omitempty"`
	Source           adminStateRepairSource `json:"source"`
	UndoEventID      int64                  `json:"undo_event_id,omitempty"`
}

type adminCharacterProvenanceUndo struct {
	CharacterName string `json:"character_name"`
	EventID       int64  `json:"event_id"`
}

type adminStateRepairPlan struct {
	OperationID   string                           `json:"operation_id"`
	Before        *store.StatusCurrentValue        `json:"before,omitempty"`
	BeforePending *store.PendingThread             `json:"before_pending,omitempty"`
	After         *store.StatusCurrentValue        `json:"after,omitempty"`
	Event         store.StatusChangeEvent          `json:"event"`
	Source        map[string]any                   `json:"source"`
	Transition    store.ReversibleStatusTransition `json:"-"`
}

func (s *Server) runAdminStateRepair(ctx context.Context, sid string, req adminSessionNormalizeRequest, progress adminJobProgressFunc) (map[string]any, error) {
	items := []map[string]any{}
	now := time.Now().UTC()
	for _, entry := range req.StateRepairs {
		plan, err := s.planAdminStateRepair(ctx, sid, entry, now)
		item := map[string]any{"operation_id": entry.OperationID, "status": "unconfirmed"}
		if err != nil {
			item["detail"] = err.Error()
		} else {
			item["plan"], item["operation_id"], item["status"] = plan, plan.OperationID, "preview"
			if !req.DryRun {
				writer, ok := s.Store.(store.ReversibleStatusTransitionStore)
				if !ok {
					item["status"], item["detail"] = "error", "atomic state transition store unavailable"
				} else {
					transition := plan.Transition
					if transition.Event.RegistryID == 0 {
						result := &artifactSaveResult{}
						definition, found := s.ensureNarrativeStateDefinition(ctx, sid, now, result)
						if !found {
							return nil, fmt.Errorf("repair definition: %v", result.ErrorDetails)
						}
						transition.Event.RegistryID = definition.ID
						if transition.CurrentValue != nil {
							transition.CurrentValue.RegistryID = definition.ID
						}
					}
					saved, saveErr := writer.ApplyReversibleStatusTransition(ctx, transition)
					if saveErr != nil {
						item["status"], item["detail"] = "error", saveErr.Error()
					} else {
						item["status"], item["event_id"], item["replayed"] = "applied", saved.Event.ID, saved.Replayed
						// These are the same derived views as ordinary lifecycle writes.
						// The pending/current/history transaction is already canonical.
						pending := narrativePendingSnapshot(parseJSONMap(saved.Event.NewValueJSON))
						projectCurrent, projectionErr := s.adminRepairEventIsCurrent(ctx, sid, saved.Event, saved.Replayed)
						if projectionErr != nil {
							item["status"], item["projection_errors"] = "partial_error", []string{projectionErr.Error()}
						} else if pending != nil && projectCurrent {
							result := &artifactSaveResult{}
							projection := *pending
							metadata := parseJSONMap(projection.HookMetadataJSON)
							metadata["repair_recorded_turn"] = store.StatusChangeEventObservationTurn(saved.Event)
							projection.HookMetadataJSON = mustCompactJSON(metadata)
							projectionServer := &Server{Store: &adminRepairProjectionStore{Store: s.Store}}
							projectionServer.projectNarrativePendingArtifacts(ctx, sid, store.StatusChangeEventObservationTurn(saved.Event), projection, map[string]any{}, now, result, nil, &canonicalStateWriteCostMeasurement{})
							if result.Errors > 0 {
								item["status"], item["projection_errors"] = "partial_error", result.ErrorDetails
							}
						}
					}
				}
			}
		}
		items = append(items, item)
	}
	for _, name := range req.CharacterProvenanceRepairs {
		items = append(items, s.adminRepairCharacterProvenance(ctx, sid, name, 0, req.DryRun, now))
	}
	for _, undo := range req.CharacterProvenanceUndo {
		items = append(items, s.adminRepairCharacterProvenance(ctx, sid, undo.CharacterName, undo.EventID, req.DryRun, now))
	}
	status := "ok"
	for _, item := range items {
		if item["status"] == "error" || item["status"] == "partial_error" || item["status"] == "unconfirmed" {
			status = "partial_error"
		}
	}
	result := map[string]any{"status": status, "contract_version": store.StateRepairContract, "chat_session_id": sid, "dry_run": req.DryRun, "items": items, "ai_calls": 0, "reindex_requested": false}
	if progress != nil {
		progress(map[string]any{"status": status, "stage": "state_repair", "progress_percent": 100})
	}
	return result, nil
}

func (s *Server) adminRepairEventIsCurrent(ctx context.Context, sid string, event store.StatusChangeEvent, replayed bool) (bool, error) {
	if !replayed {
		return true, nil
	}
	reader := s.Store.(store.ReversibleStatusTransitionStore)
	events, err := reader.ListLatestReversibleCurrentProjectionEvents(ctx, sid, []string{event.StatusKey})
	if err != nil {
		return false, err
	}
	for _, current := range events {
		if current.OwnerScope == event.OwnerScope && current.OwnerID == event.OwnerID {
			return current.ID == event.ID, nil
		}
	}
	return false, nil
}

// Retrying an explicit repair completes only its missing existing projections.
// The canonical event remains the operation identity and the current authority.
type adminRepairProjectionStore struct{ store.Store }

func (s *adminRepairProjectionStore) SaveActiveState(ctx context.Context, next *store.ActiveState) error {
	rows, err := s.Store.ListActiveStates(ctx, next.ChatSessionID, next.StateType)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.StateType == next.StateType && row.TurnIndex == next.TurnIndex && reflect.DeepEqual(parseJSONMap(row.Content), parseJSONMap(next.Content)) {
			return nil
		}
	}
	writer, ok := s.Store.(activeStateSaver)
	if !ok {
		return fmt.Errorf("active state projection writer unavailable")
	}
	return writer.SaveActiveState(ctx, next)
}

func (s *adminRepairProjectionStore) SaveCanonicalStateLayer(ctx context.Context, next *store.CanonicalStateLayer) error {
	rows, err := s.Store.ListCanonicalStateLayers(ctx, next.ChatSessionID, next.LayerType)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.LayerType == next.LayerType && row.TurnIndex == next.TurnIndex && row.SourceTurn == next.SourceTurn && reflect.DeepEqual(parseJSONMap(row.Content), parseJSONMap(next.Content)) {
			return nil
		}
	}
	writer, ok := s.Store.(canonicalStateLayerSaver)
	if !ok {
		return fmt.Errorf("canonical state projection writer unavailable")
	}
	return writer.SaveCanonicalStateLayer(ctx, next)
}

func (s *adminRepairProjectionStore) SaveStoryline(ctx context.Context, next *store.Storyline) error {
	rows, err := s.Store.ListStorylines(ctx, next.ChatSessionID)
	if err != nil {
		return err
	}
	metadata := parseJSONMap(next.OngoingTensionsJSON)
	key := stringFromMap(metadata, "lifecycle_key")
	for _, row := range rows {
		previousMetadata := parseJSONMap(row.OngoingTensionsJSON)
		if (key != "" && stringFromMap(previousMetadata, "lifecycle_key") != key) || (key == "" && row.Name != next.Name) {
			continue
		}
		merged := row
		merged.Status, merged.LastTurn, merged.LastEvidenceTurn = next.Status, next.LastTurn, next.LastEvidenceTurn
		merged.UpdatedAt = next.UpdatedAt
		if !row.UserCorrected {
			merged.Name = next.Name
		}
		for _, field := range []string{"lifecycle_key", "status", "transition", "value", "source_turn", "repair_recorded_turn"} {
			if value, exists := metadata[field]; exists {
				previousMetadata[field] = value
			}
		}
		merged.OngoingTensionsJSON = mustCompactJSON(previousMetadata)
		if row.Name == merged.Name && row.Status == merged.Status && row.LastTurn == merged.LastTurn && row.LastEvidenceTurn == merged.LastEvidenceTurn && reflect.DeepEqual(parseJSONMap(row.OngoingTensionsJSON), previousMetadata) {
			return nil
		}
		*next = merged
		break
	}
	writer, ok := s.Store.(storylineSaver)
	if !ok {
		return fmt.Errorf("storyline projection writer unavailable")
	}
	return writer.SaveStoryline(ctx, next)
}

func (s *Server) adminStateRepairTail(ctx context.Context, sid string) (int, error) {
	if reader, ok := s.Store.(interface {
		LatestSessionTurnIndex(context.Context, string) (int, error)
	}); ok {
		return reader.LatestSessionTurnIndex(ctx, sid)
	}
	logs, err := s.Store.ListChatLogs(ctx, sid, 0, 0)
	tail := 0
	for _, row := range logs {
		if row.TurnIndex > tail {
			tail = row.TurnIndex
		}
	}
	return tail, err
}

func (s *Server) adminStateRepairStoredSource(ctx context.Context, sid string, ref adminStateRepairSource) (map[string]any, int, string, error) {
	source := map[string]any{"kind": ref.Kind, "id": ref.ID, "source_session_id": sid}
	turn, text, revision := 0, "", ""
	switch ref.Kind {
	case "memory_summary":
		items, err := s.Store.ListMemories(ctx, sid, ref.Turn, ref.Turn)
		if err != nil {
			return nil, 0, "", err
		}
		for _, row := range items {
			if row.ID == ref.ID {
				turn, text = row.TurnIndex, row.SummaryJSON
				source["evidence_kind"] = "stored_summary"
				break
			}
		}
	case "chat_log":
		items, err := s.Store.ListChatLogs(ctx, sid, ref.Turn, ref.Turn)
		if err != nil {
			return nil, 0, "", err
		}
		for _, row := range items {
			if row.ID == ref.ID {
				turn, text = row.TurnIndex, row.Content
				source["role"], source["evidence_kind"] = row.Role, "raw_log"
				break
			}
		}
	case "status_event":
		reader, ok := s.Store.(store.StatusLifecycleStore)
		if !ok {
			return nil, 0, "", fmt.Errorf("status history unavailable")
		}
		row, err := adminStatusEvent(ctx, reader, sid, ref.ID)
		if err != nil {
			return nil, 0, "", err
		}
		if row != nil {
			turn, text = row.SourceTurn, row.NewValueJSON
			revision = stringFromMap(parseJSONMap(row.EvidenceJSON), "source_revision")
			source["evidence_kind"] = "change_history"
		}
	case "episode_summary":
		row, err := s.Store.GetEpisodeSummary(ctx, ref.ID)
		if err != nil {
			return nil, 0, "", err
		}
		if row != nil && row.ChatSessionID == sid {
			turn, text = row.ToTurn, row.SummaryText
			source["from_turn"], source["to_turn"], source["evidence_kind"] = row.FromTurn, row.ToTurn, "stored_summary_range"
		}
	default:
		return nil, 0, "", fmt.Errorf("source kind %q is not a stored repair source", ref.Kind)
	}
	if text == "" {
		return nil, 0, "", fmt.Errorf("stored source %s/%d not found; occurrence and completion remain unconfirmed", ref.Kind, ref.ID)
	}
	// Legacy raw/summary rows do not carry a revision identity. Their existing
	// source-turn cleanup remains authoritative; a revision at the same turn
	// is not invented as their origin. Status history retains its actual link.
	source["text"], source["source_turn"] = text, turn
	source["occurrence_time"] = "unknown unless explicitly stated in the stored source"
	return source, turn, revision, nil
}

func (s *Server) adminRepairCharacterProvenance(ctx context.Context, sid, name string, undoID int64, dryRun bool, now time.Time) map[string]any {
	item := map[string]any{"character_name": name, "status": "unconfirmed", "undo_event_id": undoID}
	current, err := s.Store.GetCharacterState(ctx, sid, name)
	if err != nil || current == nil {
		item["detail"] = "character snapshot unavailable"
		return item
	}
	next := *current
	operation := ""
	if undoID > 0 {
		events, err := s.Store.ListCharacterEvents(ctx, sid, name)
		if err != nil {
			item["detail"] = err.Error()
			return item
		}
		found := false
		for _, event := range events {
			if event.ID != undoID || event.EventType != "field_provenance_repair" {
				continue
			}
			var before store.CharacterState
			if json.Unmarshal([]byte(mustCompactJSON(parseJSONMap(event.DetailsJSON)["before"])), &before) != nil {
				continue
			}
			next.FieldProvenanceJSON, found = before.FieldProvenanceJSON, true
			operation = fmt.Sprintf("field-provenance-undo:%d", undoID)
			break
		}
		if !found {
			item["detail"] = "field provenance repair event unavailable"
			return item
		}
	} else {
		reader, ok := s.Store.(store.CharacterStateHistoryStore)
		if !ok {
			item["detail"] = "character snapshot history unavailable"
			return item
		}
		history := []store.CharacterState{}
		for offset := 0; ; offset += 200 {
			page, err := reader.ListCharacterStateHistory(ctx, sid, name, 200, offset)
			if err != nil {
				item["detail"] = err.Error()
				return item
			}
			history = append(history, page...)
			if len(page) < 200 {
				break
			}
		}
		next.FieldProvenanceJSON = store.BuildCharacterFieldProvenanceFromHistory(history)
		operation = stableKey("field-provenance", sid+name+next.FieldProvenanceJSON)
		item["history_rows"] = len(history)
	}
	next.CreatedAt, next.UpdatedAt = now, now
	item["before"], item["after"], item["operation_id"], item["status"] = current.FieldProvenanceJSON, next.FieldProvenanceJSON, operation, "preview"
	if !dryRun {
		writer, ok := s.Store.(store.CharacterProvenanceRepairStore)
		if !ok {
			item["status"], item["detail"] = "error", "atomic character provenance repair unavailable"
			return item
		}
		event, err := writer.ApplyCharacterProvenanceRepair(ctx, *current, next, operation)
		if err != nil {
			item["status"], item["detail"] = "error", err.Error()
		} else {
			item["status"], item["event_id"] = "applied", event.ID
		}
	}
	return item
}

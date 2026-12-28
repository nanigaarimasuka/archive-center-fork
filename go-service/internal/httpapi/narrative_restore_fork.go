package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// saveNarrativeRestoredStates writes each owner's latest surviving state back
// as its current value, with the pending thread and storyline it stands for.
// A long session has over a thousand of them, so the values are saved in groups
// and the stored threads and storylines are read once.
func saveNarrativeRestoredStates(ctx context.Context, st store.Store, currentStore store.StatusCurrentValueStore, sid string, latest map[string]store.StatusChangeEvent, before narrativeManualTrustSnapshot) (int, error) {
	stored, err := st.ListStorylines(ctx, sid)
	if err != nil && !errors.Is(err, store.ErrNotEnabled) {
		return 0, err
	}
	storylines, prior := indexNarrativeStorylines(stored), indexNarrativeStorylines(before.Storylines)

	type restoredState struct {
		payload map[string]any
		legacy  bool // written before source revisions were recorded
	}
	states := make([]restoredState, 0, len(latest))
	values := make([]store.StatusCurrentValue, 0, len(latest))
	for _, event := range latest {
		evidence := parseJSONMap(event.EvidenceJSON)
		if stringFromMap(evidence, "projection_action") == "remove" {
			// The latest repair records absence. Its pending snapshot is an
			// exact undo value, not a narrative current value to resurrect.
			continue
		}
		payload := map[string]any{}
		if json.Unmarshal([]byte(event.NewValueJSON), &payload) != nil {
			continue
		}
		claim := narrativeStateClaim{
			Subject:          strings.TrimSpace(extractionStringFromAny(payload["subject"])),
			StateSlot:        strings.TrimSpace(extractionStringFromAny(payload["state_slot"])),
			PerspectiveOwner: strings.TrimSpace(extractionStringFromAny(payload["perspective_owner"])),
		}
		values = append(values, store.StatusCurrentValue{
			ChatSessionID: sid,
			RegistryID:    event.RegistryID,
			StatusKey:     narrativeStateStatusKey,
			OwnerScope:    event.OwnerScope,
			OwnerID:       event.OwnerID,
			OwnerLabel:    narrativeStateOwnerLabel(claim),
			ValueKind:     "note",
			ValueJSON:     event.NewValueJSON,
			EvidenceJSON:  event.EvidenceJSON,
			SourceTurn:    event.SourceTurn,
			WriteState:    "current",
			CreatedAt:     event.CreatedAt,
			UpdatedAt:     time.Now().UTC(),
		})
		states = append(states, restoredState{payload, stringFromMap(evidence, "source_revision") == ""})
	}
	if err := saveStatusCurrentValues(ctx, currentStore, values); err != nil {
		return 0, err
	}

	pendingWriter, canSavePending := st.(pendingThreadSaver)
	storylineWriter, canSaveStoryline := st.(storylineSaver)
	var threads []store.PendingThread
	threadsRead := false
	for restored, state := range states {
		snapshot := narrativePendingSnapshot(state.payload)
		if snapshot == nil {
			continue
		}
		if canSavePending && state.legacy && state.payload["repair_pending_snapshot"] != true {
			if !threadsRead {
				if threads, err = st.ListPendingThreads(ctx, sid, "all"); err != nil {
					return restored, err
				}
				threadsRead = true
			}
			thread := *snapshot
			thread.ID = 0
			if i := slices.IndexFunc(threads, func(item store.PendingThread) bool { return item.ThreadKey == thread.ThreadKey }); i >= 0 {
				thread.ID = threads[i].ID
			}
			thread.UpdatedAt = time.Now().UTC()
			if err := pendingWriter.SavePendingThread(ctx, &thread); err != nil {
				return restored, err
			}
			// A new thread gets its id from the store, so the next one reads
			// the list again.
			threadsRead = thread.ID > 0
		}
		if canSaveStoryline {
			item := narrativePendingStoryline(sid, *snapshot, nil, time.Now().UTC())
			if _, present := storylines.find(*item); present {
				continue
			}
			if old, ok := prior.find(*item); ok {
				item.Pinned, item.Suppressed, item.UserCorrected = old.Pinned, old.Suppressed, old.UserCorrected
			}
			if err := storylineWriter.SaveStoryline(ctx, item); err != nil {
				return restored, err
			}
			storylines.add(*item)
		}
	}
	return len(states), nil
}

func saveStatusCurrentValues(ctx context.Context, st store.StatusCurrentValueStore, values []store.StatusCurrentValue) error {
	if batch, ok := st.(store.StatusCurrentValueBatchSaver); ok {
		return batch.SaveStatusCurrentValues(ctx, values)
	}
	for _, value := range values {
		if _, err := st.SaveStatusCurrentValue(ctx, value); err != nil {
			return err
		}
	}
	return nil
}

// narrativeStorylineIndex finds the storyline of a lifecycle key, or of a name
// for one without a key. The first of several wins.
type narrativeStorylineIndex struct {
	byKey, byName map[string]store.Storyline
}

func indexNarrativeStorylines(items []store.Storyline) narrativeStorylineIndex {
	index := narrativeStorylineIndex{map[string]store.Storyline{}, map[string]store.Storyline{}}
	for _, item := range items {
		index.add(item)
	}
	return index
}

func narrativeStorylineKey(item store.Storyline) string {
	return stringFromMap(parseJSONMap(item.OngoingTensionsJSON), "lifecycle_key")
}

func (x narrativeStorylineIndex) add(item store.Storyline) {
	if key := narrativeStorylineKey(item); key != "" {
		if _, taken := x.byKey[key]; !taken {
			x.byKey[key] = item
		}
	}
	if _, taken := x.byName[item.Name]; !taken {
		x.byName[item.Name] = item
	}
}

func (x narrativeStorylineIndex) find(item store.Storyline) (store.Storyline, bool) {
	if key := narrativeStorylineKey(item); key != "" {
		found, ok := x.byKey[key]
		return found, ok
	}
	found, ok := x.byName[item.Name]
	return found, ok
}

package httpapi

import (
	"context"
	"errors"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// sessionMigrationRows are the rows of a session that a migration looks at.
// The texts of the logs, memories and evidence are left out: the report counts
// these rows and compares their turns, hashes and marks.
type sessionMigrationRows struct {
	logs      []store.ChatLog
	evidence  []store.DirectEvidence
	memories  []store.Memory
	triples   []store.KGTriple
	canonical []store.CanonicalStateLayer
}

func readSessionMigrationRows(ctx context.Context, st store.Store, sid string) (rows sessionMigrationRows, err error) {
	outline := store.WithRowOutline(ctx)
	if rows.logs, err = st.ListChatLogs(outline, sid, 0, 0); err != nil {
		return rows, err
	}
	if rows.evidence, err = st.ListEvidence(outline, sid); err != nil {
		return rows, err
	}
	if rows.memories, err = st.ListMemories(outline, sid, 0, 0); err != nil {
		return rows, err
	}
	if rows.triples, err = st.ListKGTriples(ctx, sid); err != nil {
		return rows, err
	}
	if rows.canonical, err = st.ListCanonicalStateLayers(ctx, sid, ""); errors.Is(err, store.ErrNotEnabled) {
		err = nil
	}
	return rows, err
}

func (rows sessionMigrationRows) counts() map[string]int {
	return map[string]int{
		"chat_logs":               len(rows.logs),
		"memories":                len(rows.memories),
		"direct_evidence_records": len(rows.evidence),
		"kg_triples":              len(rows.triples),
		"canonical_state_layers":  len(rows.canonical),
	}
}

// buildSessionMigrationReport tells what a migration would move from the source
// session to the target, what the target already has, and whether the migration
// may go ahead.
func (s *Server) buildSessionMigrationReport(ctx context.Context, sourceSID, targetSID string) (map[string]any, error) {
	source, err := readSessionMigrationRows(ctx, s.Store, sourceSID)
	if err != nil {
		return nil, err
	}
	target, err := readSessionMigrationRows(ctx, s.Store, targetSID)
	if err != nil {
		return nil, err
	}
	merge := mergeSessionMigrationEvidence(source.evidence, target.evidence)

	gateReasons := []string{}
	if len(source.logs) == 0 && len(source.evidence) == 0 && len(source.memories) == 0 && len(source.canonical) == 0 {
		gateReasons = append(gateReasons, "source_session_empty")
	}
	if merge.unresolved > 0 {
		gateReasons = append(gateReasons, "unresolved_superseded_duplicate")
	}
	gateStatus := "blocked"
	if len(gateReasons) == 0 {
		gateStatus = "ready"
		gateReasons = append(gateReasons, "source_hash_source_turn_session_origin_gate_ready")
	}
	newEvidence := len(source.evidence) - len(merge.duplicates)
	moveCandidates := len(source.logs) + len(source.memories) + newEvidence + len(source.triples)
	return map[string]any{
		"status":                     "ok",
		"source":                     s.storeWriteSource(),
		"source_session_id":          sourceSID,
		"target_session_id":          targetSID,
		"gate_status":                gateStatus,
		"gate_reasons":               gateReasons,
		"policy_versions":            []string{"sp1a.v1", "sp1b.v1", "sp1c.v1", "sp1d.v1", "sp1e.v1"},
		"ingest_gate_policy_version": "sp1b.v1",
		"merge_policy_version":       "sp1c.v1",
		"package_policy_version":     "sp1a.v1",
		"lineage_preserve_fields":    []string{"source_hash", "source_turn", "source_turn_start", "source_turn_end", "turn_anchor", "session_origin", "tombstoned", "superseded_by_id"},
		"dedupe_keys":                []string{"direct_evidence_records.source_hash", "effective_inputs.source_turn", "canonical_state_layers.layer_type+source_turn", "session_origin"},
		"session_origin":             sourceSID,
		"source_counts":              source.counts(),
		"target_counts":              target.counts(),
		"dedupe_report": map[string]any{
			"direct_evidence_duplicate_source_hash": len(merge.duplicates),
			"memory_duplicate_source_turn":          countShared(source.memories, target.memories, func(item store.Memory) int { return item.TurnIndex }),
			"kg_duplicate_rows":                     countShared(source.triples, target.triples, sessionMigrationKGKey),
			"canonical_layer_collisions":            countShared(source.canonical, target.canonical, sessionMigrationCanonicalKey),
			"dropped_direct_evidence_duplicates":    len(merge.duplicates),
		},
		"merge_report": map[string]any{
			"tombstone_propagations":       merge.tombstoned,
			"supersede_propagations":       merge.superseded,
			"unresolved_superseded_blocks": merge.unresolved,
			"candidates":                   merge.duplicates,
		},
		"rebuild_handoff": map[string]any{
			"policy_version":   "sp1d.v1",
			"dirty_event_type": "backfill_import",
			"rebuild_mode":     "selective",
			"start_point":      "next_prepare_turn_fetch",
			"rebuild_targets":  []string{"direct_evidence", "canonical_state", "dense_summary", "sidecar"},
			"runtime_versions": map[string]string{"dirty_matrix": "or1h.v1", "rebuild": "or1i.v1", "stale_serving_guard": "or1j.v1"},
			"canonical_layers": "read_only_handoff",
		},
		"move_candidates":        moveCandidates,
		"moved_rows":             0,
		"source_rows_remaining":  moveCandidates,
		"apply_candidate_counts": map[string]int{"direct_evidence_records": newEvidence},
	}, nil
}

// sessionMigrationMerge describes the source evidence that the target already
// has, and which of its marks the target's copy takes over.
type sessionMigrationMerge struct {
	duplicates []map[string]any
	tombstoned int
	superseded int
	unresolved int // superseded by evidence that neither session has
}

func mergeSessionMigrationEvidence(source, target []store.DirectEvidence) sessionMigrationMerge {
	merge := sessionMigrationMerge{duplicates: []map[string]any{}}
	targetByHash, known := map[string]store.DirectEvidence{}, map[int64]bool{}
	for _, item := range target {
		known[item.ID] = true
		targetByHash[strings.TrimSpace(item.SourceHash)] = item
	}
	for _, item := range source {
		known[item.ID] = true
	}
	for _, item := range source {
		hash := strings.TrimSpace(item.SourceHash)
		copied, duplicate := targetByHash[hash]
		if hash == "" || !duplicate {
			continue
		}
		row := map[string]any{
			"source_hash":             hash,
			"source_record_id":        item.ID,
			"target_record_id":        copied.ID,
			"merge_policy":            "sp1c.v1",
			"source_tombstoned":       item.Tombstoned,
			"source_superseded_by_id": item.SupersededByID,
			"action":                  "drop_duplicate",
		}
		merge.duplicates = append(merge.duplicates, row)
		if item.Tombstoned && !copied.Tombstoned {
			merge.tombstoned++
			row["action"] = "propagate_tombstone_then_drop_duplicate"
		}
		if item.SupersededByID <= 0 {
			continue
		}
		if known[item.SupersededByID] {
			merge.superseded++
			row["action"] = "propagate_supersede_then_drop_duplicate"
		} else {
			merge.unresolved++
			row["action"] = "block_unresolved_superseded_duplicate"
			row["unresolved_superseded_by_id"] = item.SupersededByID
		}
	}
	return merge
}

// countShared counts the items whose key another list has too.
func countShared[T any, K comparable](items, others []T, key func(T) K) int {
	keys := make(map[K]bool, len(others))
	for _, item := range others {
		keys[key(item)] = true
	}
	shared := 0
	for _, item := range items {
		if keys[key(item)] {
			shared++
		}
	}
	return shared
}

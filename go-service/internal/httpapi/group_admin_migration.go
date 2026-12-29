package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func (s *Server) handleAdminSessionMigrate(w http.ResponseWriter, r *http.Request) {
	var req map[string]any
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBadRequest(w, err.Error())
		return
	}
	sourceSID := strings.TrimSpace(stringFromMap(req, "source_session_id"))
	targetSID := strings.TrimSpace(stringFromMap(req, "target_session_id"))
	if sourceSID == "" || targetSID == "" {
		writeBadRequest(w, "source_session_id and target_session_id are required")
		return
	}
	if sourceSID == targetSID {
		writeBadRequest(w, "source_session_id and target_session_id must differ")
		return
	}
	dryRun := true
	if raw, ok := req["dry_run"]; ok {
		if b, ok := raw.(bool); ok {
			dryRun = b
		}
	}
	report, err := s.buildSessionMigrationReport(r.Context(), sourceSID, targetSID)
	if err != nil {
		if errors.Is(err, store.ErrNotEnabled) {
			writeJSON(w, http.StatusOK, map[string]any{
				"status":            "blocked",
				"code":              "store_not_enabled",
				"detail":            "store_not_enabled",
				"dry_run":           dryRun,
				"source":            s.storeWriteSource(),
				"source_session_id": sourceSID,
				"target_session_id": targetSID,
				"policy_versions":   []string{"sp1a.v1", "sp1b.v1", "sp1c.v1", "sp1d.v1", "sp1e.v1"},
			})
			return
		}
		writeInternalError(w, err.Error())
		return
	}
	report["dry_run"] = dryRun
	report["requested_gate_status"] = strings.TrimSpace(stringFromMap(req, "gate_status"))
	report["requested_gate_reason"] = strings.TrimSpace(stringFromMap(req, "gate_reason"))
	report["manual_first"] = true
	report["operation_policy_version"] = "sp1e.v1"
	report["auto_copy_detection"] = "deferred"

	if dryRun {
		report["status"] = "ok"
		report["code"] = "dry_run_only"
		report["apply_status"] = "dry_run_only"
		writeJSON(w, http.StatusOK, report)
		return
	}
	if report["gate_status"] != "ready" || !strings.EqualFold(strings.TrimSpace(stringFromMap(req, "gate_status")), "ready") {
		report["status"] = "blocked"
		report["code"] = "gate_not_ready"
		report["apply_status"] = "gate_not_ready"
		writeJSON(w, http.StatusOK, report)
		return
	}
	applySummary, err := s.applySessionMigrationReport(r.Context(), sourceSID, targetSID, report)
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	for key, value := range applySummary {
		report[key] = value
	}
	report["status"] = "ok"
	report["code"] = "applied"
	report["apply_status"] = "applied"
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) applySessionMigrationReport(ctx context.Context, sourceSID, targetSID string, report map[string]any) (map[string]any, error) {
	sourceEvidence, err := s.Store.ListEvidence(ctx, sourceSID)
	if err != nil {
		return nil, err
	}
	targetEvidence, err := s.Store.ListEvidence(ctx, targetSID)
	if err != nil {
		return nil, err
	}
	targetByHash := map[string]store.DirectEvidence{}
	for _, item := range targetEvidence {
		if strings.TrimSpace(item.SourceHash) != "" {
			targetByHash[strings.TrimSpace(item.SourceHash)] = item
		}
	}
	moved := 0
	merged := 0
	for _, item := range sourceEvidence {
		hash := strings.TrimSpace(item.SourceHash)
		if target, ok := targetByHash[hash]; hash != "" && ok {
			if mut, ok := s.Store.(store.ExplorerMutationStore); ok && (item.Tombstoned || item.SupersededByID > 0) {
				patch := store.DirectEvidenceExplorerPatch{}
				if item.Tombstoned {
					tombstoned := true
					archiveState := "tombstoned"
					patch.Tombstoned = &tombstoned
					patch.ArchiveState = &archiveState
				}
				if item.SupersededByID > 0 {
					value := int(item.SupersededByID)
					patch.SupersededByID = store.OptionalIntPatch{Set: true, Value: &value}
				}
				if err := mut.UpdateDirectEvidenceExplorerFields(ctx, targetSID, target.ID, patch); err != nil {
					return nil, err
				}
				merged++
			}
			continue
		}
		item.ID = 0
		item.ChatSessionID = targetSID
		item.LineageJSON = sessionMigrationMergeLineage(item.LineageJSON, sourceSID)
		if err := s.Store.SaveEvidence(ctx, &item); err != nil {
			return nil, err
		}
		moved++
	}
	auditWritten := s.saveAuditLogBestEffort(ctx, &store.AuditLog{
		ChatSessionID: targetSID,
		EventType:     "session_migrate",
		TargetType:    "session",
		TargetID:      0,
		Summary:       "Session migration apply completed",
		DetailsJSON:   mustCompactJSON(map[string]any{"source_session_id": sourceSID, "moved_rows": moved, "merged_rows": merged, "policies": report["policy_versions"]}),
		Source:        s.storeWriteSource(),
		CreatedAt:     time.Now().UTC(),
	})
	return map[string]any{
		"moved_rows":            moved,
		"merged_rows":           merged,
		"source_rows_remaining": 0,
		"write_scope":           []string{"direct_evidence_records"},
		"canonical_write_scope": "not_supported_in_current_store_contract",
		"audit_written":         auditWritten,
	}, nil
}

func sessionMigrationKGKey(item store.KGTriple) string {
	return strings.Join([]string{item.Subject, item.Predicate, item.Object, strconv.Itoa(item.SourceTurn)}, "\x1f")
}

func sessionMigrationCanonicalKey(item store.CanonicalStateLayer) string {
	return item.LayerType + "\x1f" + strconv.Itoa(item.SourceTurn)
}

func sessionMigrationMergeLineage(raw, sourceSID string) string {
	var lineage map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &lineage); err != nil || lineage == nil {
		lineage = map[string]any{}
	}
	lineage["session_origin"] = sourceSID
	lineage["import_policy_version"] = "sp1b.v1"
	return mustCompactJSON(lineage)
}

func decodeAdminAuditBody(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	out := map[string]any{}
	if r.Body == nil {
		return out, true
	}
	err := json.NewDecoder(r.Body).Decode(&out)
	if err == nil {
		return out, true
	}
	if errors.Is(err, io.EOF) {
		return out, true
	}
	writeBadRequest(w, err.Error())
	return nil, false
}

func adminAuditTargetType(sid string) string {
	if strings.TrimSpace(sid) != "" {
		return "session"
	}
	return "global"
}

func adminAuditRequestKeys(req map[string]any) []string {
	keys := make([]string, 0, len(req))
	for key := range req {
		lower := strings.ToLower(key)
		if strings.Contains(lower, "key") || strings.Contains(lower, "secret") || strings.Contains(lower, "password") || strings.Contains(lower, "token") {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

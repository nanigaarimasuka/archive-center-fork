package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const CanonPackDiagnosticsContract = "canon_pack_diagnostics.v1"

func (m *mariadbStore) SearchCanonRegistry(ctx context.Context, query string, limit int) ([]CanonRegistryItem, error) {
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	lookup := canonNormalize(query)
	if lookup == "" {
		return nil, ErrInvalidReference
	}
	querySQL := `
		SELECT i.install_id, i.pack_id, i.pack_version, i.lifecycle_status,
		       i.work_id, i.edition_row_id, e.stable_work_id, e.edition_id, w.title,
		       t.title_text, i.review_status, i.trust_status, i.manifest_json,
		       i.coverage_report_json,
		       (SELECT COUNT(*) FROM reference_source_observations s WHERE s.install_id = i.install_id)
		FROM canon_pack_installs i
		JOIN reference_work_editions e ON e.edition_row_id = i.edition_row_id
		JOIN reference_works w ON w.work_id = i.work_id
		JOIN reference_work_titles t ON t.edition_row_id = i.edition_row_id
		WHERE i.lifecycle_status <> 'removed' AND t.normalized_lookup_key LIKE ?
		ORDER BY (t.normalized_lookup_key = ?) DESC, i.updated_at DESC, t.title_kind, t.title_text
	`
	args := []any{"%" + lookup + "%", lookup}
	if limit > 0 {
		querySQL += " LIMIT ?"
		args = append(args, limit*4)
	}
	rows, err := m.db.QueryContext(ctx, querySQL, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []CanonRegistryItem{}
	byInstall := map[string]int{}
	for rows.Next() {
		var item CanonRegistryItem
		var matchedTitle string
		var manifestRaw, coverageRaw []byte
		if err := rows.Scan(&item.InstallID, &item.PackID, &item.PackVersion, &item.LifecycleStatus,
			&item.WorkID, &item.EditionRowID, &item.StableWorkID, &item.EditionID, &item.Title,
			&matchedTitle, &item.ReviewStatus, &item.TrustStatus, &manifestRaw, &coverageRaw,
			&item.SourceCount); err != nil {
			return nil, err
		}
		if index, exists := byInstall[item.InstallID]; exists {
			items[index].MatchedTitles = appendUniqueString(items[index].MatchedTitles, matchedTitle)
			continue
		}
		if limit > 0 && len(items) == limit {
			continue // Later rows may hold more titles of the packs that were found.
		}
		var manifest map[string]any
		if item.CoverageReport, manifest, err = canonPackReports(coverageRaw, manifestRaw); err != nil {
			return nil, err
		}
		item.ConflictCount = len(canonArray(manifest["conflicts"]))
		item.UncertainCount = len(canonArray(manifest["uncertainties"]))
		item.MatchedTitles = []string{matchedTitle}
		byInstall[item.InstallID] = len(items)
		items = append(items, item)
	}
	if err := finishRows(rows); err != nil {
		return nil, err
	}
	continuitiesByWork := map[string][]string{}
	for i := range items {
		if cached, ok := continuitiesByWork[items[i].WorkID]; ok {
			items[i].Continuities = cached
			continue
		}
		continuityRows, err := m.db.QueryContext(ctx, `SELECT continuity_key FROM reference_continuities WHERE work_id=? AND status='active' ORDER BY continuity_key`, items[i].WorkID)
		if err != nil {
			return nil, err
		}
		values := []string{}
		for continuityRows.Next() {
			var value string
			if err := continuityRows.Scan(&value); err != nil {
				continuityRows.Close()
				return nil, err
			}
			values = append(values, value)
		}
		if err := finishRows(continuityRows); err != nil {
			return nil, err
		}
		continuitiesByWork[items[i].WorkID] = values
		items[i].Continuities = values
	}
	return items, nil
}

func (m *mariadbStore) GetCanonPackDiagnostics(ctx context.Context, installID string) (*CanonPackDiagnostics, error) {
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	installID = strings.TrimSpace(installID)
	var lifecycle string
	var manifestRaw, coverageRaw []byte
	if err := m.db.QueryRowContext(ctx, `
		SELECT lifecycle_status, manifest_json, coverage_report_json
		FROM canon_pack_installs WHERE install_id = ?
	`, installID).Scan(&lifecycle, &manifestRaw, &coverageRaw); errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	result := &CanonPackDiagnostics{
		Contract: CanonPackDiagnosticsContract, InstallID: installID,
		LifecycleStatus: lifecycle, Sources: []map[string]any{}, Quality: map[string]any{},
	}
	coverage, manifest, err := canonPackReports(coverageRaw, manifestRaw)
	if err != nil {
		return nil, err
	}
	result.CoverageReport = coverage
	result.Conflicts = canonArray(manifest["conflicts"])
	result.Uncertainties = canonArray(manifest["uncertainties"])

	rows, err := m.db.QueryContext(ctx, `
		SELECT source_key, source_type, COALESCE(source_uri, ''), access_class,
		       retrieved_at, document_sha256, COALESCE(document_id, '')
		FROM reference_source_observations WHERE install_id = ?
		ORDER BY source_type, source_key
	`, installID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var key, sourceType, uri, accessClass, hash, documentID string
		var retrievedAt any
		if err := rows.Scan(&key, &sourceType, &uri, &accessClass, &retrievedAt, &hash, &documentID); err != nil {
			rows.Close()
			return nil, err
		}
		result.Sources = append(result.Sources, map[string]any{
			"source_key": key, "source_type": sourceType, "uri": uri,
			"access_class": accessClass, "retrieved_at": retrievedAt,
			"document_sha256": hash, "document_id": documentID,
		})
	}
	if err := finishRows(rows); err != nil {
		return nil, err
	}

	var itemCount, evidenceBound, multiSource, claimCount, connectedClaims, logicalFacts int
	if err := m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM reference_item_origins WHERE install_id = ?`, installID).Scan(&itemCount); err != nil {
		return nil, err
	}
	if err := m.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM (
			SELECT o.item_kind, o.source_item_id
			FROM reference_item_origins o
			JOIN reference_item_evidence ev ON
				(o.item_kind='entity' AND ev.entity_id=o.entity_id) OR
				(o.item_kind='timeline' AND ev.node_id=o.node_id) OR
				(o.item_kind='claim' AND ev.claim_id=o.claim_id)
			WHERE o.install_id = ? GROUP BY o.item_kind, o.source_item_id
		) grounded
	`, installID).Scan(&evidenceBound); err != nil {
		return nil, err
	}
	if err := m.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM (
			SELECT o.item_kind, o.source_item_id
			FROM reference_item_origins o
			JOIN reference_item_evidence ev ON
				(o.item_kind='entity' AND ev.entity_id=o.entity_id) OR
				(o.item_kind='timeline' AND ev.node_id=o.node_id) OR
				(o.item_kind='claim' AND ev.claim_id=o.claim_id)
			WHERE o.install_id = ? GROUP BY o.item_kind, o.source_item_id
			HAVING COUNT(DISTINCT ev.source_observation_id) > 1
		) corroborated
	`, installID).Scan(&multiSource); err != nil {
		return nil, err
	}
	if err := m.db.QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(SUM(CASE WHEN c.subject_entity_id IS NOT NULL THEN 1 ELSE 0 END), 0)
		FROM reference_item_origins o JOIN reference_claims c ON c.claim_id=o.claim_id
		WHERE o.install_id=? AND o.item_kind='claim'
	`, installID).Scan(&claimCount, &connectedClaims); err != nil {
		return nil, err
	}
	if err := m.db.QueryRowContext(ctx, `
		SELECT COUNT(DISTINCT fi.logical_fact_id)
		FROM reference_item_origins o JOIN reference_fact_identities fi ON fi.claim_id=o.claim_id
		WHERE o.install_id=? AND o.item_kind='claim'
	`, installID).Scan(&logicalFacts); err != nil {
		return nil, err
	}
	result.Quality = map[string]any{
		"traceability":                 map[string]any{"status": diagnosticStatus(itemCount == evidenceBound), "items": itemCount, "evidence_bound_items": evidenceBound},
		"evidence":                     map[string]any{"status": diagnosticStatus(evidenceBound > 0 || itemCount == 0), "source_observations": len(result.Sources)},
		"independent_source_agreement": map[string]any{"status": "unassessed", "multi_source_items": multiSource, "single_source_or_unassessed_items": evidenceBound - multiSource, "note": "Multiple observations are not treated as independent until mirror and repost relationships are classified."},
		"duplicate_and_conflict":       map[string]any{"logical_facts": logicalFacts, "conflicts": len(result.Conflicts), "uncertainties": len(result.Uncertainties)},
		"entity_connectivity":          map[string]any{"claims": claimCount, "claims_linked_to_entity": connectedClaims},
		"coverage":                     result.CoverageReport,
	}
	return result, nil
}

// canonPackReports reads the two texts kept with a pack; either may be missing.
func canonPackReports(coverageRaw, manifestRaw []byte) (coverage, manifest map[string]any, err error) {
	if len(coverageRaw) > 0 {
		if err := json.Unmarshal(coverageRaw, &coverage); err != nil {
			return nil, nil, fmt.Errorf("coverage report of a canon pack: %w", err)
		}
	}
	if len(manifestRaw) > 0 {
		if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
			return nil, nil, fmt.Errorf("manifest of a canon pack: %w", err)
		}
	}
	return coverage, manifest, nil
}

func appendUniqueString(values []string, value string) []string {
	if slices.Contains(values, value) {
		return values
	}
	return append(values, value)
}

func diagnosticStatus(ok bool) string {
	if ok {
		return "satisfied"
	}
	return "needs_attention"
}

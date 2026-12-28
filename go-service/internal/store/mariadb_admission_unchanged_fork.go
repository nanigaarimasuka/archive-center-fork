package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// Saving a turn's result again mostly finds its precise memory units as they
// were. This file recognizes them from one read of the turn's rows, instead of
// trying to write each unit and each of its links again, and writes what did
// change in few statements.

// savedUnitDependencies are the links stored for the units of one source.
type savedUnitDependencies struct {
	links map[unitDependency]bool
	// active lists the versions of each unit's active links.
	active map[string][]dependencyVersions
}

type unitDependency struct {
	unitID, parentKind, parentID string
	dependencyVersions
}

type dependencyVersions struct{ derivation, extractor, index string }

func listSavedUnitDependenciesTx(ctx context.Context, tx *sql.Tx, sourceRevision string) (*savedUnitDependencies, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT child_artifact_id, parent_artifact_type, parent_artifact_id,
		       derivation_version, extractor_version, index_version, lifecycle_state
		FROM memory_derivation_dependencies
		WHERE source_revision = ? AND child_artifact_type = 'precise_memory_unit'
		FOR UPDATE
	`, sourceRevision)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	saved := &savedUnitDependencies{links: map[unitDependency]bool{}, active: map[string][]dependencyVersions{}}
	for rows.Next() {
		var link unitDependency
		var lifecycle string
		if err := rows.Scan(
			&link.unitID, &link.parentKind, &link.parentID,
			&link.derivation, &link.extractor, &link.index, &lifecycle,
		); err != nil {
			return nil, err
		}
		saved.links[link] = true
		if lifecycle == "active" {
			saved.active[link.unitID] = append(saved.active[link.unitID], link.dependencyVersions)
		}
	}
	return saved, rows.Err()
}

func (d *savedUnitDependencies) has(unitID, parentKind, parentID, derivation, extractor, index string) bool {
	return d != nil && d.links[unitDependency{
		unitID, parentKind, parentID, dependencyVersions{derivation, extractor, index},
	}]
}

// haveOtherVersion reports whether the unit has active links that another
// version made.
func (d *savedUnitDependencies) haveOtherVersion(unit *PreciseMemoryUnit) bool {
	for _, link := range d.active[unit.UnitID] {
		if link != (dependencyVersions{unit.DerivationVersion, unit.ExtractorVersion, unit.IndexVersion}) {
			return true
		}
	}
	return false
}

// holds reports whether the stored row already says what saving unit would
// write, except for the time.
func (r admissionPreciseRow) holds(unit *PreciseMemoryUnit) bool {
	return r.lifecycle == "active" && r.rootEvidenceID == max(unit.RootEvidenceID, 0) &&
		r.evidenceIDs == unit.DirectEvidenceIDsJSON
}

// unchangedPreciseUnits collects, by save time, units that only need that time.
type unchangedPreciseUnits map[time.Time][]any

func (u unchangedPreciseUnits) add(id int64, at time.Time) { u[at] = append(u[at], id) }

func (u unchangedPreciseUnits) renewTx(ctx context.Context, tx *sql.Tx) error {
	for at, ids := range u {
		if _, err := tx.ExecContext(ctx,
			`UPDATE precise_memory_units SET updated_at = ? WHERE id IN `+placeholders(len(ids)),
			append([]any{at}, ids...)...); err != nil {
			return err
		}
	}
	return nil
}

func placeholders(n int) string { return "(?" + strings.Repeat(", ?", n-1) + ")" }

// retirePreciseUnitsTx invalidates units the result no longer has, with their
// links and waiting vectors, and queues the removal of their stored vectors.
// It returns how many removals it queued.
func retirePreciseUnitsTx(ctx context.Context, tx *sql.Tx, admission *MemoryAdmission, units []admissionPreciseRow) (int, error) {
	if len(units) == 0 {
		return 0, nil
	}
	at := nonZeroTime(admission.CreatedAt)
	ids, unitIDs, documentIDs := []any{}, []any{}, []any{}
	for _, unit := range units {
		ids = append(ids, unit.id)
		unitIDs = append(unitIDs, unit.unitID)
		documentIDs = append(documentIDs, "precise_memory:"+admission.ChatSessionID+":"+unit.unitID)
	}
	in := placeholders(len(units))
	if _, err := tx.ExecContext(ctx, `
		UPDATE precise_memory_units
		SET lifecycle_state = 'invalidated', updated_at = ?
		WHERE source_revision = ? AND id IN `+in,
		append([]any{at, admission.SourceRevision}, ids...)...); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE memory_derivation_dependencies
		SET lifecycle_state = 'invalidated', invalidated_at = ?, updated_at = ?
		WHERE source_revision = ? AND child_artifact_type = 'precise_memory_unit'
		  AND lifecycle_state = 'active' AND child_artifact_id IN `+in,
		append([]any{at, at, admission.SourceRevision}, unitIDs...)...); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE memory_vector_outbox
		SET status = 'stale_rejected', lease_owner = NULL, lease_until = NULL,
		    last_error = 'precise_unit_replaced', updated_at = ?
		WHERE operation = 'upsert'
		  AND status IN ('pending', 'retryable', 'needs_embedding')
		  AND document_id IN `+in,
		append([]any{at}, documentIDs...)...); err != nil {
		return 0, err
	}
	queued := 0
	for _, documentID := range documentIDs {
		added, err := enqueueAdmissionVectorDeleteTx(ctx, tx, admission, documentID.(string), "active", "retired_precise_memory")
		if err != nil {
			return queued, err
		}
		if added {
			queued++
		}
	}
	return queued, nil
}

type operationsOfSourceKey struct{}

// withOperationsOfSourceTx reads the keys of the vector operations the source
// has, so that an operation it does not have yet is queued without looking.
func withOperationsOfSourceTx(ctx context.Context, tx *sql.Tx, admission *MemoryAdmission) (context.Context, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT operation_key
		FROM memory_vector_outbox
		WHERE chat_session_id = ? AND source_revision = ?
	`, admission.ChatSessionID, admission.SourceRevision)
	if err != nil {
		return ctx, err
	}
	defer rows.Close()
	known := map[string]bool{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return ctx, err
		}
		known[key] = true
	}
	return context.WithValue(ctx, operationsOfSourceKey{}, known), rows.Err()
}

func operationsOfSource(ctx context.Context) map[string]bool {
	known, _ := ctx.Value(operationsOfSourceKey{}).(map[string]bool)
	return known
}

// admissionEvidenceValues are the columns an admission writes to an evidence
// row that is there already.
type admissionEvidenceValues struct {
	kind, messageIDs, hash, archiveState, verification, gate, lineage string
	// setAside is true for a row that needs repair or was superseded; an
	// admission ends both.
	setAside bool
}

func admissionEvidenceValuesOf(evidence *DirectEvidence) admissionEvidenceValues {
	return admissionEvidenceValues{
		kind: evidence.EvidenceKind, messageIDs: savedText(evidence.SourceMessageIDsJSON),
		hash: savedText(evidence.SourceHash), archiveState: evidence.ArchiveState,
		verification: evidence.CaptureVerification, gate: savedText(evidence.CommittedGate),
		lineage: savedText(evidence.LineageJSON),
	}
}

// savedText is what reads back from a column written with nullableString.
func savedText(value string) string {
	text, _ := nullableString(value).(string)
	return text
}

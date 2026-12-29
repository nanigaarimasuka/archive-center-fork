package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

var admissionEvidenceColumns = []string{
	"id", "evidence_text", "tombstoned", "evidence_kind", "source_message_ids_json", "source_hash",
	"archive_state", "capture_verification", "committed_gate", "lineage_json", "set_aside",
}

// Saving a result again writes only the evidence whose values differ.
func TestReplayLeavesUnchangedEvidenceAlone(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	evidence := func(text, lineage string) *DirectEvidence {
		return &DirectEvidence{EvidenceText: text, EvidenceKind: "turn_excerpt", ArchiveState: "verified_direct",
			CaptureVerification: "verified", LineageJSON: lineage}
	}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT id, evidence_text, tombstoned").WillReturnRows(sqlmock.NewRows(admissionEvidenceColumns).
		AddRow(1, "same", false, "turn_excerpt", "", "", "verified_direct", "verified", "", `{"a":1}`, false).
		AddRow(2, "other lineage", false, "turn_excerpt", "", "", "verified_direct", "verified", "", `{"a":1}`, false).
		AddRow(3, "superseded", false, "turn_excerpt", "", "", "verified_direct", "verified", "", `{"a":1}`, true))
	mock.ExpectExec("UPDATE direct_evidence_records").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE direct_evidence_records").WillReturnResult(sqlmock.NewResult(0, 1))
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	ids, _, err := reconcileAdmissionEvidenceTx(context.Background(), tx, &MemoryAdmission{
		ChatSessionID: "s", TurnIndex: 3, Evidence: []*DirectEvidence{
			evidence("same", `{"a":1}`), evidence("other lineage", `{"a":2}`), evidence("superseded", `{"a":1}`),
		},
	})
	if err != nil || ids["same"] != 1 || ids["other lineage"] != 2 || ids["superseded"] != 3 {
		t.Fatalf("ids=%v err=%v", ids, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// A replay looks a name up once, until a write adds a row.
func TestIdentityReplayRemembersNamesUntilARowIsAdded(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m := &mariadbStore{db: db}
	ctx := m.WithIdentityReplay(context.Background())
	expectLookup := func() {
		mock.ExpectQuery("SELECT STRAIGHT_JOIN").WillReturnRows(sqlmock.NewRows(make([]string, 11)))
	}
	lookup := func(ctx context.Context) {
		t.Helper()
		if _, err := m.ResolveUniqueActiveEntityIdentityBySurface(ctx, "s", "name"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("lookup err=%v", err)
		}
	}
	save := func(ctx context.Context) error {
		return m.SaveEntityIdentitySurface(ctx, &EntityIdentitySurface{
			ChatSessionID: "s", SourceContract: acceptedSourceObservationContract, SourceRevision: "r", CreatedAt: time.Now(),
		})
	}

	mock.ExpectBegin()
	expectLookup()
	mock.ExpectQuery("SELECT lifecycle_state").WillReturnRows(sqlmock.NewRows([]string{"s"}).AddRow("active"))
	mock.ExpectExec("INSERT INTO entity_identity_surfaces").WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec("INSERT INTO entity_identity_surfaces").WillReturnResult(sqlmock.NewResult(0, 1))
	expectLookup()
	mock.ExpectCommit()
	if err := m.SaveTurnIdentities(ctx, func(ctx context.Context) {
		lookup(ctx)
		_ = save(ctx) // was there already
		lookup(ctx)
		_ = save(ctx) // added
		lookup(ctx)
	}); err != nil {
		t.Fatal(err)
	}

	// A failed write drops the whole turn.
	failed := errors.New("write failed")
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT lifecycle_state").WillReturnRows(sqlmock.NewRows([]string{"s"}).AddRow("active"))
	mock.ExpectExec("INSERT INTO entity_identity_surfaces").WillReturnError(failed)
	mock.ExpectRollback()
	if err := m.SaveTurnIdentities(ctx, func(ctx context.Context) {
		_ = save(ctx)
		_ = save(ctx) // not tried any more
	}); !errors.Is(err, failed) {
		t.Fatalf("err=%v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// Saving a result again renews the units it still has with one statement and
// retires the ones it lost with one statement per table.
func TestReplayRenewsAndRetiresUnitsTogether(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Date(2026, 12, 29, 1, 0, 0, 0, time.UTC)
	unit := func(id string) *PreciseMemoryUnit {
		// A private unit has no vector of its own to queue.
		return &PreciseMemoryUnit{UnitID: id, ChatSessionID: "s", SourceRevision: "r", IdempotencyKey: "key-" + id,
			DirectEvidenceIDsJSON: "[7]", RootEvidenceID: 7, KnowledgeHolderEntityID: "holder",
			DerivationVersion: "d", ExtractorVersion: "e", IndexVersion: "i", UpdatedAt: now}
	}
	versions := []string{"d", "e", "i"}
	units := sqlmock.NewRows([]string{"id", "unit_id", "idempotency_key", "lifecycle_state", "root_evidence_id", "direct_evidence_ids_json"})
	links := sqlmock.NewRows([]string{"child", "parent_type", "parent", "derivation", "extractor", "index", "lifecycle"})
	for i, id := range []string{"kept-1", "kept-2", "lost-1", "lost-2"} {
		units.AddRow(i+1, id, "key-"+id, "active", 7, "[7]")
		links.AddRow(id, "source_revision", "r", versions[0], versions[1], versions[2], "active")
		links.AddRow(id, "direct_evidence", "7", versions[0], versions[1], versions[2], "active")
	}
	units.AddRow(5, "lost-before", "key", "invalidated", 7, "[7]")

	mock.MatchExpectationsInOrder(false)
	mock.ExpectBegin()
	mock.ExpectQuery("FROM precise_memory_units").WillReturnRows(units)
	mock.ExpectQuery("FROM memory_derivation_dependencies").WillReturnRows(links)
	for range 2 { // the kept units are private: their waiting vectors go away
		mock.ExpectExec("UPDATE memory_vector_outbox\\s+SET status = 'stale_rejected'").WithArgs("private_precise_memory", now, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))
	}
	mock.ExpectExec("UPDATE precise_memory_units SET updated_at").WithArgs(now, 1, 2).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec("UPDATE precise_memory_units\\s+SET lifecycle_state = 'invalidated'").
		WithArgs(now, "r", sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec("UPDATE memory_derivation_dependencies").
		WithArgs(now, now, "r", sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 4))
	mock.ExpectExec("last_error = 'precise_unit_replaced'").
		WithArgs(now, sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))
	for range 4 { // no operation is known, so none is looked for first
		mock.ExpectExec("INSERT INTO memory_vector_outbox").WillReturnResult(sqlmock.NewResult(1, 1))
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithMemoryAdmissionVectorReplay(context.Background(), true, false)
	ctx = context.WithValue(ctx, operationsOfSourceKey{}, map[string]bool{})
	got, err := reconcileAdmissionPreciseMemoryTx(ctx, tx, &MemoryAdmission{
		ChatSessionID: "s", SourceRevision: "r", CreatedAt: now,
		PreciseUnits: []*PreciseMemoryUnit{unit("kept-1"), unit("kept-2")},
	})
	if err != nil || got.retired != 2 || got.inserted != 0 || got.vectorOperations != 4 {
		t.Fatalf("result=%+v err=%v", got, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

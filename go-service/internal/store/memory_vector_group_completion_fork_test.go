package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestCompleteMemoryVectorOperationsJudgesEachAndCommitsOnce(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Date(2026, 12, 29, 1, 0, 0, 0, time.UTC)
	lease := now.Add(time.Minute)
	mock.ExpectBegin()
	rows := sqlmock.NewRows([]string{
		"id", "status", "operation", "chat_session_id", "source_revision", "document_id",
		"lease_owner", "lease_until", "required_source_state", "lifecycle_state", "turn_index",
	}).
		AddRow(1, "leased", "delete", "s", "r1", "d1", "worker", lease, "inactive", "deleted", 1).
		AddRow(2, "leased", "upsert", "s", "r2", "d2", "worker", lease, "active", "superseded", 2).
		AddRow(3, "leased", "upsert", "s", "r3", "d3", "other", lease, "active", "active", 3).
		AddRow(4, "leased", "upsert", "s", "r4", "d4", "worker", lease, "active", "active", 4).
		AddRow(5, "stale_rejected", "upsert", "s", "r5", "d5", nil, nil, "active", "superseded", 5).
		AddRow(7, "leased", "upsert", "s", "r7", "d7", "worker", lease, "active", "active", 7)
	mock.ExpectQuery(`(?s)WHERE o.id IN \(\?, \?, \?, \?, \?, \?, \?\).*FOR UPDATE`).
		WithArgs(1, 2, 3, 4, 5, 6, 7).WillReturnRows(rows)
	mock.ExpectQuery(`(?s)SELECT turn_index.*FROM memories`).WithArgs(70, "s").
		WillReturnRows(sqlmock.NewRows([]string{"turn_index"}).AddRow(8))
	mock.ExpectExec(`(?s)SET status = 'stale_rejected'.*WHERE id IN \(\?\)`).WithArgs(now, 2).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`(?s)SET status = 'completed'.*WHERE id IN \(\?, \?\)`).WithArgs(now, 1, 4).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	results, err := (&mariadbStore{db: db}).CompleteMemoryVectorOperations(context.Background(), "worker", now, []MemoryVectorCompletion{
		{OutboxID: 1}, {OutboxID: 2}, {OutboxID: 3}, {OutboxID: 4}, {OutboxID: 5}, {OutboxID: 6},
		{OutboxID: 7, Materialization: &MemoryVectorMaterialization{
			ChatSessionID: "s", SourceRevision: "r7", DocumentID: "d7", SourceRowID: 70, EmbeddingJSON: "[1]", EmbeddingModel: "m",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []error{nil, ErrSourceRevisionStale, ErrLeaseExpired, nil, ErrSourceRevisionStale, ErrLeaseExpired} {
		if !errors.Is(results[i], want) {
			t.Fatalf("operation %d: %v, want %v", i+1, results[i], want)
		}
	}
	if results[6] == nil {
		t.Fatal("a vector was accepted for a memory of another turn")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

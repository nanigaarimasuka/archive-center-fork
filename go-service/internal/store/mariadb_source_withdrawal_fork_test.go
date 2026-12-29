package store

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

// A key that is there already goes through the path that can give it a new key;
// the operations around it stay in order.
func TestNewVectorOperationsKeepTheirOrderAroundAnExistingKey(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	items := []*MemoryVectorOutboxItem{}
	for _, key := range []string{"a", "b", "c", "d"} {
		items = append(items, &MemoryVectorOutboxItem{ContractVersion: "v", OperationKey: key, Operation: "delete", ChatSessionID: "s", SourceRevision: "r", DocumentID: "doc-" + key, EmbeddingReady: true, RequiredSourceState: "inactive", Status: "pending"})
	}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT operation_key").WithArgs("a", "b", "c", "d").WillReturnRows(sqlmock.NewRows([]string{"operation_key"}).AddRow("c"))
	mock.ExpectExec(`VALUES \([^)]*\), \([^)]*\)$`).WillReturnResult(sqlmock.NewResult(1, 2))
	mock.ExpectExec(`VALUES \([^)]*\)$`).WillReturnResult(sqlmock.NewResult(3, 1))
	mock.ExpectExec(`VALUES \([^)]*\)$`).WillReturnResult(sqlmock.NewResult(4, 1))
	mock.ExpectCommit()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := enqueueNewMemoryVectorOperationsTx(context.Background(), tx, items); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

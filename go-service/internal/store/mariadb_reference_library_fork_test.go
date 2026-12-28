package store

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestReferenceClaimKnowersAreReadInBatches(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	items := make([]ReferenceClaim, referenceKnowerBatch+1)
	for i := range items {
		items[i].ClaimID = fmt.Sprintf("claim-%d", i)
	}
	last := items[referenceKnowerBatch].ClaimID
	columns := []string{"claim_id", "entity_id"}
	mock.ExpectQuery("FROM reference_claim_knowers").WillReturnRows(sqlmock.NewRows(columns).
		AddRow("claim-0", "a").AddRow("claim-0", "b").AddRow("claim-2", "a"))
	mock.ExpectQuery("FROM reference_claim_knowers").WithArgs(last).WillReturnRows(sqlmock.NewRows(columns).AddRow(last, "c"))
	if err := (&mariadbStore{db: db}).fillReferenceClaimKnowers(context.Background(), items); err != nil {
		t.Fatal(err)
	}
	for index, want := range map[int][]string{0: {"a", "b"}, 1: {}, 2: {"a"}, referenceKnowerBatch: {"c"}} {
		if !reflect.DeepEqual(items[index].KnowerEntityIDs, want) {
			t.Errorf("claim %d knowers = %#v, want %#v", index, items[index].KnowerEntityIDs, want)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

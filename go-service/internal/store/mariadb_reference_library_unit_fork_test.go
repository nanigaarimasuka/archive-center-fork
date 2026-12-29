package store

import (
	"context"

	"errors"

	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/go-sql-driver/mysql"
)

// What the database refuses is told apart from a broken database.
func TestDeleteReferenceWorkThatIsNeeded(t *testing.T) {
	for number, want := range map[uint16]error{1451: ErrReferenceConflict, 1062: ErrReferenceConflict, 1146: nil} {
		refused := &mysql.MySQLError{Number: number}
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT binding_id").WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec("DELETE FROM reference_works").WillReturnError(refused)
		mock.ExpectRollback()
		err = (&mariadbStore{db: db}).DeleteReferenceWork(context.Background(), "w")
		if want == nil && err != error(refused) || want != nil && !errors.Is(err, want) || number == 1451 && !strings.Contains(err.Error(), "remove session links") {
			t.Errorf("%d: %v", number, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
		db.Close()
	}
}

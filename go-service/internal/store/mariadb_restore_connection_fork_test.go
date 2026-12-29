package store

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestRestoreConnection(t *testing.T) {
	for name, failure := range map[string]error{"restored": nil, "cannot be restored": errors.New("gone")} {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		conn, err := db.Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		restore := mock.ExpectExec("RELEASE_LOCK").WithArgs("name")
		want := 1 // The connection stays for the next call.
		if failure == nil {
			restore.WillReturnResult(sqlmock.NewResult(0, 0))
		} else {
			restore.WillReturnError(failure)
			mock.ExpectClose()
			want = 0
		}
		restoreConnection(conn, "SELECT RELEASE_LOCK(?)", "name")
		_ = conn.Close()
		if open := db.Stats().OpenConnections; open != want {
			t.Errorf("%s: %d open connections, want %d", name, open, want)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

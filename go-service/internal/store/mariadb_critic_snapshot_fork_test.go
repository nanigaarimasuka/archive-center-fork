package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestSaveCriticInputSnapshot(t *testing.T) {
	const snapshot = `{"turn":1}`
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(snapshot)))
	lost := errors.New("connection lost")
	none := sqlmock.NewResult(0, 0)
	found := func(state string, hash any) *sqlmock.Rows {
		return sqlmock.NewRows([]string{"lifecycle_state", "critic_input_snapshot_hash"}).AddRow(state, hash)
	}
	for name, test := range map[string]struct {
		session, revision, snapshot, hash string
		expect                            func(sqlmock.Sqlmock)
		want                              string
	}{
		"no session":     {" ", "r", snapshot, hash, nil, "invalid critic input snapshot"},
		"no revision":    {"s", "", snapshot, hash, nil, "invalid critic input snapshot"},
		"no snapshot":    {"s", "r", " ", hash, nil, "invalid critic input snapshot"},
		"no hash":        {"s", "r", snapshot, "", nil, "invalid critic input snapshot"},
		"broken":         {"s", "r", "{", hash, nil, "invalid critic input snapshot json"},
		"hash of others": {"s", "r", snapshot, strings.Repeat("0", 64), nil, "critic input snapshot hash mismatch"},
		"saved": {" s ", " r ", " " + snapshot + " ", " " + strings.ToUpper(hash), func(mock sqlmock.Sqlmock) {
			mock.ExpectExec("UPDATE memory_source_revisions").WithArgs(snapshot, hash, time.Unix(1, 0).UTC(), "s", "r").WillReturnResult(sqlmock.NewResult(0, 1))
		}, ""},
		"cannot be saved": {"s", "r", snapshot, hash, func(mock sqlmock.Sqlmock) {
			mock.ExpectExec("UPDATE").WillReturnError(lost)
		}, "connection lost"},
		"unknown whether saved": {"s", "r", snapshot, hash, func(mock sqlmock.Sqlmock) {
			mock.ExpectExec("UPDATE").WillReturnResult(sqlmock.NewErrorResult(lost))
		}, "connection lost"},
		"saved before": {"s", "r", snapshot, hash, func(mock sqlmock.Sqlmock) {
			mock.ExpectExec("UPDATE").WillReturnResult(none)
			mock.ExpectQuery("SELECT lifecycle_state").WithArgs("s", "r").WillReturnRows(found("active", hash))
		}, ""},
		"another was saved": {"s", "r", snapshot, hash, func(mock sqlmock.Sqlmock) {
			mock.ExpectExec("UPDATE").WillReturnResult(none)
			mock.ExpectQuery("SELECT lifecycle_state").WillReturnRows(found("active", "other"))
		}, ErrSourceRevisionConflict.Error()},
		"turn replaced": {"s", "r", snapshot, hash, func(mock sqlmock.Sqlmock) {
			mock.ExpectExec("UPDATE").WillReturnResult(none)
			mock.ExpectQuery("SELECT lifecycle_state").WillReturnRows(found("superseded", nil))
		}, ErrSourceRevisionStale.Error()},
		"turn gone": {"s", "r", snapshot, hash, func(mock sqlmock.Sqlmock) {
			mock.ExpectExec("UPDATE").WillReturnResult(none)
			mock.ExpectQuery("SELECT lifecycle_state").WillReturnError(sql.ErrNoRows)
		}, ErrSourceRevisionStale.Error()},
		// A lost connection does not mean that the turn was replaced.
		"cannot be looked up": {"s", "r", snapshot, hash, func(mock sqlmock.Sqlmock) {
			mock.ExpectExec("UPDATE").WillReturnResult(none)
			mock.ExpectQuery("SELECT lifecycle_state").WillReturnError(lost)
		}, "connection lost"},
	} {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		if test.expect != nil {
			test.expect(mock)
		}
		err = (&mariadbStore{db: db}).SaveCriticInputSnapshot(context.Background(), test.session, test.revision, test.snapshot, test.hash, time.Unix(1, 0).UTC())
		if got := errorText(err); got != test.want {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		db.Close()
	}
}

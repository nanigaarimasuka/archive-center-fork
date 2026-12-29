package store

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

// Arcs 1 to 5, the newest first; the first and the third are open.
func TestListArcSummariesOfAStatus(t *testing.T) {
	arc := func(id int, status string) []driver.Value {
		row := []driver.Value{id, "s", id, id, id, fmt.Sprintf("arc %d", id), status}
		for len(row) < 20 {
			row = append(row, nil)
		}
		return append(row, time.Unix(0, 0))
	}
	for name, test := range map[string]struct {
		status string
		limit  int
		want   []int64
	}{
		"all":               {"", 0, []int64{5, 4, 3, 2, 1}},
		"open":              {" open ", 0, []int64{3, 1}},
		"open beyond limit": {"open", 2, []int64{3, 1}},
		"first open":        {"open", 1, []int64{3}},
		"none like that":    {"lost", 3, nil},
	} {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		columns := make([]string, 21)
		rows := sqlmock.NewRows(columns)
		for id := 5; id > 0; id-- {
			rows.AddRow(arc(id, map[int]string{1: "open", 3: "open"}[id])...)
		}
		args := []driver.Value{"s", ""}
		for range 11 {
			args = append(args, "%%")
		}
		args = append(args, 0, 0, 0, 0)
		mock.ExpectQuery("FROM arc_summaries").WithArgs(args...).WillReturnRows(rows)
		found, err := (&mariadbStore{db: db}).ListArcSummaries(context.Background(), "s", test.status, test.limit)
		var ids []int64
		for _, item := range found {
			ids = append(ids, item.ID)
		}
		if err != nil || !reflect.DeepEqual(ids, test.want) {
			t.Errorf("%s: %v, %v, want %v", name, ids, err, test.want)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		lost := errors.New("connection lost")
		mock.ExpectQuery("FROM arc_summaries").WillReturnError(lost)
		if found, err := (&mariadbStore{db: db}).ListArcSummaries(context.Background(), "s", test.status, test.limit); !errors.Is(err, lost) || found != nil {
			t.Errorf("%s without a connection: %v, %v", name, found, err)
		}
		db.Close()
	}
}

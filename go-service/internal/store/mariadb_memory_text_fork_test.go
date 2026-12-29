package store

import (
	"context"

	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/go-sql-driver/mysql"
)

func TestWriteMemoryTexts(t *testing.T) {
	ctx := context.Background()
	refused := &mysql.MySQLError{Number: 1406, Message: "too long"}
	deadlock := &mysql.MySQLError{Number: 1213, Message: "deadlock"}
	lost := errors.New("connection lost")
	memory := func(id int64) MemoryTextUpdate {
		return MemoryTextUpdate{Table: "memories", ID: id, Before: map[string]string{"summary_json": "a"}, After: map[string]string{"summary_json": "b"}}
	}
	const update = "UPDATE memories SET summary_json = ? WHERE id = ? AND chat_session_id = ? AND COALESCE(CAST(summary_json AS CHAR), '') = ?"
	expect := func(mock sqlmock.Sqlmock, id int64) *sqlmock.ExpectedExec {
		return mock.ExpectExec(update).WithArgs("b", id, "s", "a")
	}
	written := MemoryTextUpdateResult{Written: true}
	invalid := func(update MemoryTextUpdate) MemoryTextUpdateResult {
		_, _, err := memoryTextUpdateSQL("s", update)
		if err == nil {
			t.Fatalf("%+v is valid", update)
		}
		return MemoryTextUpdateResult{Err: err}
	}
	bad := []MemoryTextUpdate{
		{Table: "users", ID: 1, After: map[string]string{"name": "x"}},
		{Table: "memories", ID: 0, After: map[string]string{"summary_json": "b"}},
		{Table: "memories", ID: -1, After: map[string]string{"summary_json": "b"}},
		{Table: "memories", ID: 1},
		{Table: "memories", ID: 1, After: map[string]string{"id = 1; --": "b"}},
		{Table: "memories", ID: 1, After: map[string]string{"derived_result_hash": "b"}},
		{Table: "memories", ID: 1, Before: map[string]string{"importance": "1"}, After: map[string]string{"summary_json": "b"}},
		{Table: "character_states", ID: 1, Before: map[string]string{"character_name": "x"}, After: map[string]string{"character_name": "y"}},
	}
	for name, test := range map[string]struct {
		updates []MemoryTextUpdate
		expect  func(sqlmock.Sqlmock)
		want    []MemoryTextUpdateResult
	}{
		"nothing": {nil, func(sqlmock.Sqlmock) {}, []MemoryTextUpdateResult{}},
		"one written, one changed since, one refused, one more": {[]MemoryTextUpdate{memory(1), memory(2), memory(3), memory(4)}, func(mock sqlmock.Sqlmock) {
			mock.ExpectBegin()
			expect(mock, 1).WillReturnResult(sqlmock.NewResult(0, 1))
			expect(mock, 2).WillReturnResult(sqlmock.NewResult(0, 0))
			expect(mock, 3).WillReturnError(refused)
			expect(mock, 4).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
		}, []MemoryTextUpdateResult{written, {}, {Err: refused}, written}},
		"invalid ones between good ones": {append([]MemoryTextUpdate{memory(1)}, bad...), func(mock sqlmock.Sqlmock) {
			mock.ExpectBegin()
			expect(mock, 1).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
		}, append([]MemoryTextUpdateResult{written}, invalid(bad[0]), invalid(bad[1]), invalid(bad[2]), invalid(bad[3]), invalid(bad[4]), invalid(bad[5]), invalid(bad[6]), invalid(bad[7]))},
		"a deadlock undoes all": {[]MemoryTextUpdate{memory(1), memory(2), memory(3)}, func(mock sqlmock.Sqlmock) {
			mock.ExpectBegin()
			expect(mock, 1).WillReturnResult(sqlmock.NewResult(0, 1))
			expect(mock, 2).WillReturnError(deadlock)
			mock.ExpectRollback()
		}, []MemoryTextUpdateResult{{Err: deadlock}, {Err: deadlock}, {Err: deadlock}}},
		"a lost connection undoes all": {[]MemoryTextUpdate{memory(1), memory(2)}, func(mock sqlmock.Sqlmock) {
			mock.ExpectBegin()
			expect(mock, 1).WillReturnResult(sqlmock.NewResult(0, 1))
			expect(mock, 2).WillReturnError(lost)
			mock.ExpectRollback()
		}, []MemoryTextUpdateResult{{Err: lost}, {Err: lost}}},
		"no transaction": {[]MemoryTextUpdate{memory(1)}, func(mock sqlmock.Sqlmock) { mock.ExpectBegin().WillReturnError(lost) }, []MemoryTextUpdateResult{{Err: lost}}},
		"not committed": {[]MemoryTextUpdate{memory(1), memory(2)}, func(mock sqlmock.Sqlmock) {
			mock.ExpectBegin()
			expect(mock, 1).WillReturnResult(sqlmock.NewResult(0, 1))
			expect(mock, 2).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit().WillReturnError(lost)
		}, []MemoryTextUpdateResult{{Err: lost}, {Err: lost}}},
		"a character that is gone, one that changed, one written": {[]MemoryTextUpdate{character(1), character(2), character(3)}, func(mock sqlmock.Sqlmock) {
			const read = "SELECT COALESCE(CAST(appearance_json AS CHAR), '') FROM character_states WHERE id = ? AND chat_session_id = ? FOR UPDATE"
			mock.ExpectBegin()
			mock.ExpectQuery(read).WithArgs(1, "s").WillReturnRows(sqlmock.NewRows([]string{"a"}))
			mock.ExpectQuery(read).WithArgs(2, "s").WillReturnRows(sqlmock.NewRows([]string{"a"}).AddRow(`{"a":3}`))
			mock.ExpectQuery(read).WithArgs(3, "s").WillReturnRows(sqlmock.NewRows([]string{"a"}).AddRow(`{"a":1}`))
			mock.ExpectExec("UPDATE character_states SET appearance_json = ? WHERE id = ? AND chat_session_id = ? AND COALESCE(CAST(appearance_json AS CHAR), '') = ?").
				WithArgs(`{"a":2}`, 3, "s", `{"a":1}`).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
		}, []MemoryTextUpdateResult{{}, {}, written}},
		"a character that cannot be read": {[]MemoryTextUpdate{memory(1), character(2)}, func(mock sqlmock.Sqlmock) {
			mock.ExpectBegin()
			expect(mock, 1).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery("SELECT").WillReturnError(lost)
			mock.ExpectRollback()
		}, []MemoryTextUpdateResult{{Err: lost}, {Err: lost}}},
	} {
		t.Run(name, func(t *testing.T) {
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherFunc(func(want, got string) error {
				if !strings.HasPrefix(got, want) {
					return errors.New("another statement: " + got)
				}
				return nil
			})))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			test.expect(mock)
			if got := (&mariadbStore{db: db}).UpdateMemoryTextRows(ctx, " s ", test.updates); !reflect.DeepEqual(got, test.want) {
				t.Errorf("got %+v, want %+v", got, test.want)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Error(err)
			}
		})
	}
	if got := (&mariadbStore{}).UpdateMemoryTextRows(ctx, "s", []MemoryTextUpdate{memory(1)}); len(got) != 1 || got[0].Err == nil || got[0].Written {
		t.Errorf("without a database: %+v", got)
	}
	query, args, err := memoryTextUpdateSQL(" s ", MemoryTextUpdate{Table: MemoryTextSourceTable, ID: 4, After: map[string]string{"raw_user_content": "u", "derived_result_hash": "h"}})
	if want := []any{"h", "u", int64(4), "s"}; err != nil || query != "UPDATE memory_source_revisions SET derived_result_hash = ?, raw_user_content = ? WHERE id = ? AND chat_session_id = ?" || !reflect.DeepEqual(args, want) {
		t.Errorf("%s %v, %v", query, args, err)
	}
}

func character(id int64) MemoryTextUpdate {
	return MemoryTextUpdate{Table: "character_states", ID: id, Before: map[string]string{"appearance_json": `{"a":1}`}, After: map[string]string{"appearance_json": `{"a":2}`}}
}

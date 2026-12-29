package store

import (
	"errors"
	"fmt"

	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
)

func TestStatusEvidenceTexts(t *testing.T) {
	contract := `"source_contract":"` + StateRepairContract + `","source_revision":"r","source_unit_id":"u"`
	for raw, want := range map[string]string{
		"":     `{"current_projection":true,` + contract + `}`,
		"null": `{"current_projection":true,` + contract + `}`,
		"[1]":  `{"current_projection":true,` + contract + `}`,
		`{"a":9007199254740993,"source_revision":"old"}`: `{"a":9007199254740993,"current_projection":true,` + contract + `}`,
	} {
		if got := repairStatusEvidence(raw, "r", "u", false); got != want {
			t.Errorf("%s: %s, want %s", raw, got, want)
		}
	}
	if got, want := repairStatusEvidence("{}", "r", "u", true), `{"current_projection":true,"projection_action":"remove",`+contract+`}`; got != want {
		t.Errorf("removed: %s, want %s", got, want)
	}
	thread := &PendingThread{ThreadKey: "k", CreatedTurn: 3}
	for _, raw := range []string{"", "null", "{", `{"pending_thread":"old"}`} {
		if got, want := repairPendingSnapshotValue(raw, thread), `{"pending_thread":`+jsonOf(t, thread)+`,"repair_pending_snapshot":true}`; got != want {
			t.Errorf("%q: %s, want %s", raw, got, want)
		}
	}
	if got := repairPendingSnapshotValue(`{"id":9007199254740993}`, nil); got != `{"id":9007199254740993}` {
		t.Errorf("no thread: %s", got)
	}
}

func TestStatusLockDiagnostic(t *testing.T) {
	event := StatusChangeEvent{StatusKey: "hp\n\tmax", OwnerScope: "character", OwnerID: strings.Repeat("가", 121)}
	lost := errors.New("connection lost")
	missing := &mysql.MySQLError{Number: 1146}
	if got := reversibleStatusTransitionLockDiagnostic(nil, "r", "u", event); got != nil {
		t.Errorf("nothing wrong: %v", got)
	}
	for _, err := range []error{lost, missing} {
		if got := reversibleStatusTransitionLockDiagnostic(err, "r", "u", event); got != err {
			t.Errorf("%v became %v", err, got)
		}
	}
	for _, test := range []struct {
		err   *mysql.MySQLError
		state string
	}{{&mysql.MySQLError{Number: 1213, SQLState: [5]byte{'4', '0', '0', '0', '1'}, Message: "m"}, "40001"}, {&mysql.MySQLError{Number: 1205, Message: "m"}, "unknown"}} {
		got := reversibleStatusTransitionLockDiagnostic(test.err, "r", "u", event)
		want := fmt.Sprintf(`mariadb_lock_error mysql_error=%d sql_state=%s source_revision="r" source_unit_id="u" status_key="hp max" owner_scope="character" owner_id="%s...": %v`,
			test.err.Number, test.state, strings.Repeat("가", 120), test.err)
		if !errors.Is(got, test.err) || got.Error() != want {
			t.Errorf("got  %v\nwant %s", got, want)
		}
	}
	if got := boundedStatusLockDiagnosticValue(strings.Repeat("가", 120)); got != strings.Repeat("가", 120) {
		t.Errorf("120 characters were cut: %s", got)
	}
}

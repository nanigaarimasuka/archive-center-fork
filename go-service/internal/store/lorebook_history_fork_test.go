package store

import (
	"context"
	"database/sql/driver"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestCompareLorebooksCountsWhatHappenedToTheEntries(t *testing.T) {
	type book = []LorebookReferenceEntryObservation
	key := book{{Comment: "Key", Key: "key", Content: "old"}}
	for name, tc := range map[string]struct {
		before, after           book
		added, changed, removed int
	}{
		"same":                        {key, key, 0, 0, 0},
		"text changed":                {key, book{{Comment: "Key", Key: "key", Content: "new"}}, 0, 1, 0},
		"added":                       {key, append(slices.Clone(key), LorebookReferenceEntryObservation{Comment: "Gate"}), 1, 0, 0},
		"removed":                     {key, nil, 0, 0, 1},
		"renamed without an id":       {key, book{{Comment: "Lock", Key: "key", Content: "old"}}, 1, 0, 1},
		"renamed with an id":          {book{{HostEntryID: "1", Comment: "A"}}, book{{HostEntryID: "1", Comment: "B"}}, 0, 1, 0},
		"one of two equal ones added": {key, append(slices.Clone(key), key...), 1, 0, 0},
		"from another place":          {book{{Key: "k", SourceIdentity: "chat"}}, book{{Key: "k", SourceIdentity: "character"}}, 0, 0, 0},
	} {
		if added, changed, removed := compareLorebooks(tc.before, tc.after); added != tc.added || changed != tc.changed || removed != tc.removed {
			t.Errorf("%s: added=%d changed=%d removed=%d", name, added, changed, removed)
		}
	}
}

func TestApplyLorebookReferenceConfirmsAnUnchangedLorebookWithoutNewRows(t *testing.T) {
	maria, mock := newLorebookReferenceMock(t)
	observedAt := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	character, chat := int64(1), int64(2)
	scope := LorebookReferenceScope{ChatSessionID: "session-a", CharacterIndex: &character, ChatIndex: &chat, EnabledModuleIDs: []string{}}
	_, identityJSON, _ := lorebookScopeJSON(scope)
	entry := LorebookReferenceEntryObservation{Key: "key", Content: "body"}
	mock.ExpectBegin()
	expectLorebookReferenceSessionLock(mock, "session-a")
	mock.ExpectQuery("FROM lorebook_reference_scopes").WithArgs("session-a", character, chat).
		WillReturnRows(sqlmock.NewRows([]string{"scope_id", "enabled_modules_json", "scope_identity_json", "created_at", "updated_at"}).
			AddRow(5, `[]`, identityJSON, observedAt, observedAt))
	before := observedAt.Add(-time.Hour)
	expectLatestLorebookReferenceAuthorityObservation(mock, 5, before)
	expectStoredLorebooks(mock, "session-a", []driver.Value{"stored", 5, character, chat, before, lorebookTestProvenance(t, "{}", entry), false, true, 1, true, before, before})
	mock.ExpectExec("UPDATE lorebook_reference_snapshots SET observed_at").WithArgs(observedAt, "stored").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	result, err := maria.ApplyLorebookReferenceSnapshot(context.Background(), &LorebookReferenceSnapshot{
		SnapshotID: "new", ContractVersion: LorebookReferenceSnapshotContractV1, ConsentState: LorebookConsentActive,
		ObservationState: LorebookObservationObserved, CompleteSnapshot: true, Scope: scope, ObservedAt: observedAt,
		Entries: []LorebookReferenceEntryObservation{entry},
	})
	if err != nil || result.SnapshotID != "stored" || result.CurrentEntryCount != 1 || result.LifecycleAction != "current_projection_confirmed" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteLorebookReferencePastKeepsTheCurrentLorebook(t *testing.T) {
	now := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	stored := [][]driver.Value{
		{"now", 5, nil, nil, now, `{"content_signature":"a"}`, false, true, 3, true, now, now},
		{"other-modules", 6, nil, nil, now.Add(-time.Hour), `{"content_signature":"b"}`, false, true, 2, true, now, now},
		{"before", 5, nil, nil, now.Add(-2 * time.Hour), `{"content_signature":"c"}`, false, true, 2, false, now, now},
	}
	for name, tc := range map[string]struct {
		snapshotID string
		deletes    []driver.Value
		err        error
	}{
		"all but the current": {"", []driver.Value{"other-modules", "before"}, nil},
		"one":                 {"before", []driver.Value{"before"}, nil},
		"the current":         {"now", nil, ErrLorebookReferenceInUse},
		"unknown":             {"elsewhere", nil, ErrNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			maria, mock := newLorebookReferenceMock(t)
			mock.ExpectBegin()
			expectLorebookReferenceSessionLock(mock, "session-a")
			expectStoredLorebooks(mock, "session-a", stored...)
			if tc.err == nil {
				mock.ExpectExec("DELETE FROM lorebook_reference_snapshots").WithArgs(tc.deletes...).WillReturnResult(sqlmock.NewResult(0, int64(len(tc.deletes))))
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			deleted, err := maria.DeleteLorebookReferencePast(context.Background(), "session-a", tc.snapshotID)
			if deleted != len(tc.deletes) || !errors.Is(err, tc.err) {
				t.Fatalf("deleted=%d err=%v", deleted, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A changed lorebook is stored anew, the one before stays, and a still earlier
// one with the same content as the new one goes.
func TestApplyLorebookReferenceKeepsTheLorebookBeforeAChange(t *testing.T) {
	maria, mock := newLorebookReferenceMock(t)
	observedAt := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	character, chat := int64(1), int64(2)
	scope := LorebookReferenceScope{ChatSessionID: "session-a", CharacterIndex: &character, ChatIndex: &chat, EnabledModuleIDs: []string{}}
	_, identityJSON, _ := lorebookScopeJSON(scope)
	now, before := LorebookReferenceEntryObservation{Key: "key", Content: "now"}, LorebookReferenceEntryObservation{Key: "key", Content: "before"}
	mock.ExpectBegin()
	expectLorebookReferenceSessionLock(mock, "session-a")
	mock.ExpectQuery("FROM lorebook_reference_scopes").WithArgs("session-a", character, chat).
		WillReturnRows(sqlmock.NewRows([]string{"scope_id", "enabled_modules_json", "scope_identity_json", "created_at", "updated_at"}).
			AddRow(5, `[]`, identityJSON, observedAt, observedAt))
	hour := func(n int) time.Time { return observedAt.Add(-time.Duration(n) * time.Hour) }
	expectLatestLorebookReferenceAuthorityObservation(mock, 5, hour(1))
	expectStoredLorebooks(mock, "session-a",
		[]driver.Value{"before", 5, character, chat, hour(1), lorebookTestProvenance(t, "{}", before), false, true, 1, true, hour(1), hour(1)},
		[]driver.Value{"same-as-now", 5, character, chat, hour(2), lorebookTestProvenance(t, "{}", now), false, true, 1, false, hour(2), hour(1)})
	mock.ExpectExec("INSERT INTO lorebook_reference_snapshots").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE lorebook_reference_entries").WithArgs(LorebookLifecycleStale, observedAt, int64(5)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO lorebook_reference_entries").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("DELETE FROM lorebook_reference_snapshots").WithArgs("same-as-now").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	result, err := maria.ApplyLorebookReferenceSnapshot(context.Background(), &LorebookReferenceSnapshot{
		SnapshotID: "new", ContractVersion: LorebookReferenceSnapshotContractV1, ConsentState: LorebookConsentActive,
		ObservationState: LorebookObservationObserved, CompleteSnapshot: true, Scope: scope, ObservedAt: observedAt,
		Entries: []LorebookReferenceEntryObservation{now},
	})
	if err != nil || result.SnapshotID != "new" || result.CurrentEntryCount != 1 || result.PreviousCurrentCount != 1 || result.LifecycleAction != "current_projection_replaced" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

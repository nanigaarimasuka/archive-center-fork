package store

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

// The hashes are stored with a copy and compared later, so they must stay what
// they were when all rows were encoded and sorted at once.
func TestCanonicalRowsHashKeepsItsValue(t *testing.T) {
	entry := SessionMigrationManifestEntry{Table: "chat_logs", SessionColumn: "chat_session_id", Direct: true}
	plan := SessionMigrationExecutionPlan{Table: "chat_logs", PrimaryKey: []string{"id"}, Columns: []string{"id", "chat_session_id", "content"}}
	rows := []sessionMigrationRow{}
	encoded := []string{}
	for _, row := range [][2]string{{"10", "b"}, {"9", "long text"}, {"100", ""}, {"9", "a"}, {"2", "z"}} {
		rows = append(rows, sessionMigrationTestRow(map[string]string{"id": row[0], "chat_session_id": "s", "content": row[1]}))
		encoded = append(encoded, fmt.Sprintf("2:id=%d:%s;15:chat_session_id=9:<session>;7:content=%d:%s;", len(row[0]), row[0], len(row[1]), row[1]))
	}
	sort.Strings(encoded)
	want := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(encoded, "\x00")+"\x00")))
	if got := sessionMigrationCanonicalRowsHash(entry, plan, rows, "s", false, nil); got != want {
		t.Errorf("hash %s, want %s", got, want)
	}
	if got := sessionMigrationReadyForParity(entry, plan, rows, "s"); got != want {
		t.Errorf("hash before the parity check %s, want %s", got, want)
	}
	if _, kept := rows[0].Values["content"]; kept || rows[0].Values["id"].Text != "10" {
		t.Errorf("row kept for the parity check: %v", rows[0].Values)
	}
}

func TestTableCopySendsRowsTogether(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	entry, _ := sessionMigrationManifestEntryByTable("character_events")
	plan, _ := SessionMigrationExecutionPlanFor(entry.Table)
	const total = sessionMigrationCopyRows + 3
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `character_events`").WillReturnResult(sqlmock.NewResult(1000, sessionMigrationCopyRows))
	mock.ExpectExec("INSERT INTO `character_events`").WillReturnResult(sqlmock.NewResult(5000, 3))
	mock.ExpectExec("INSERT INTO session_migration_artifact_row_map").WillReturnResult(sqlmock.NewResult(0, total))
	mock.ExpectExec("INSERT INTO session_migration_row_map").WillReturnResult(sqlmock.NewResult(0, total))
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	maps := newSessionMigrationKeyMaps()
	maps.batches = newSessionMigrationMapBatches()
	copied := 0
	table := sessionMigrationTableCopy{tx: tx, migrationID: 1, entry: entry, plan: plan, targetSessionID: "target", maps: maps,
		copied: func(row sessionMigrationPreparedRow) error {
			copied++
			if row.source.Values["id"].Text != fmt.Sprint(copied) || row.target.Values["chat_session_id"].Text != "target" {
				t.Errorf("row %d: %v", copied, row.target.Values)
			}
			return nil
		}}
	for i := range total {
		if err := table.add(ctx, sessionMigrationTestRow(map[string]string{"id": fmt.Sprint(i + 1), "chat_session_id": "source"})); err != nil {
			t.Fatal(err)
		}
	}
	if err := table.flush(ctx); err != nil {
		t.Fatal(err)
	}
	if err := maps.batches.flush(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if copied != total {
		t.Errorf("%d rows copied, want %d", copied, total)
	}
	for source, want := range map[string]string{"1": "1000", "200": "1199", "201": "5000", "203": "5002"} {
		if got, _ := maps.target(entry.Table, "id", source); got != want {
			t.Errorf("row %s became %s, want %s", source, got, want)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Error(err)
	}
}

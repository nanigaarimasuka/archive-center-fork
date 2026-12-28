package store

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	mysql "github.com/go-sql-driver/mysql"
)

// TestMariaDBTurnRowsOnRealSchema compares the rows of one turn, read from
// real MariaDB, with what the same rules keep of the whole session's list. It
// makes and drops its own "test_" database, so the DSN must name none.
func TestMariaDBTurnRowsOnRealSchema(t *testing.T) {
	dsn := os.Getenv("AC_TURN_EDIT_TEST_DSN")
	if dsn == "" {
		t.Skip("set AC_TURN_EDIT_TEST_DSN to a MariaDB account that may create databases")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DBName != "" {
		t.Fatal("AC_TURN_EDIT_TEST_DSN must not name a database; the test makes its own")
	}
	cfg.ParseTime, cfg.MultiStatements = true, true
	open := func() *sql.DB {
		connector, err := mysql.NewConnector(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return sql.OpenDB(connector)
	}
	admin := open()
	defer admin.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	name := fmt.Sprintf("test_ac_turn_rows_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name+" CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := admin.Exec("DROP DATABASE " + name); err != nil {
			t.Errorf("cleanup database: %v", err)
		}
	}()
	cfg.DBName = name
	db := open()
	defer db.Close()
	schema, err := os.ReadFile("../../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, string(schema)); err != nil {
		t.Fatal(err)
	}

	const turns, rows = 12, 400
	random := rand.New(rand.NewSource(1))
	var evidence, triples []string
	for id := 1; id <= rows; id++ {
		session := []string{"s1", "s1", "s1", "s2"}[random.Intn(4)]
		start := random.Intn(turns+3) - 1
		end := start + []int{0, 0, 0, 3, -start}[random.Intn(5)]
		anchor := []string{fmt.Sprint(start), fmt.Sprint(start), "NULL", "0", "-1", fmt.Sprint(random.Intn(turns))}[random.Intn(6)]
		replacedBy := "NULL"
		if random.Intn(8) == 0 {
			replacedBy = fmt.Sprint(1 + random.Intn(rows))
		}
		evidence = append(evidence, fmt.Sprintf("(%d,'%s','turn_excerpt','text %d',%d,%d,%s,%s)", id, session, id, start, end, anchor, replacedBy))
		source := []string{"NULL", fmt.Sprint(start), fmt.Sprint(start)}[random.Intn(3)]
		triples = append(triples, fmt.Sprintf("(%d,'%s','a','knows','b',%s)", id, session, source))
	}
	if _, err := db.ExecContext(ctx, `SET FOREIGN_KEY_CHECKS = 0;
INSERT INTO direct_evidence_records (id, chat_session_id, evidence_kind, evidence_text, source_turn_start, source_turn_end, turn_anchor, superseded_by_id) VALUES `+strings.Join(evidence, ",")+`;
INSERT INTO kg_triples (id, chat_session_id, subject, predicate, object, source_turn) VALUES `+strings.Join(triples, ",")+`;
SET FOREIGN_KEY_CHECKS = 1;`); err != nil {
		t.Fatal(err)
	}

	m := &mariadbStore{db: db}
	all, err := m.ListEvidence(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}
	allTriples, err := m.ListKGTriples(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}
	newest := int64(0)
	for _, item := range all {
		newest = max(newest, item.ID)
	}
	for turn := 1; turn <= turns; turn++ {
		own := map[int64]bool{}
		for _, item := range all {
			own[item.ID] = item.SourceTurnStart == turn
		}
		var want []DirectEvidence
		for _, item := range all {
			spans := item.SourceTurnStart < turn && item.SourceTurnEnd >= turn
			if item.SourceTurnStart <= 0 || item.SourceTurnStart == turn || spans ||
				item.TurnAnchor == turn || item.TurnAnchor < 0 || own[item.SupersededByID] || item.ID == newest {
				want = append(want, item)
			}
		}
		got, err := m.ListEvidenceAbout(ctx, "s1", turn)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) || len(got) == len(all) {
			t.Fatalf("turn %d: %d of %d evidence rows, want %d", turn, len(got), len(all), len(want))
		}
		want = nil
		for _, item := range all {
			if item.SourceTurnStart <= 0 || (item.SourceTurnStart <= turn+2 && (item.SourceTurnEnd >= turn || item.SourceTurnEnd <= 0)) {
				want = append(want, item)
			}
		}
		if got, err = m.ListEvidenceOfTurns(ctx, "s1", turn, turn+2); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("turns %d-%d: %d evidence rows, want %d", turn, turn+2, len(got), len(want))
		}
		var wantTriples []KGTriple
		for _, item := range allTriples {
			if item.SourceTurn == turn {
				wantTriples = append(wantTriples, item)
			}
		}
		gotTriples, err := m.ListTurnKGTriples(ctx, "s1", turn)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(gotTriples, wantTriples) || len(gotTriples) == 0 {
			t.Fatalf("turn %d: %d relations, want %d", turn, len(gotTriples), len(wantTriples))
		}
	}
}

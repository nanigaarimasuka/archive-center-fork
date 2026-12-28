package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	mysql "github.com/go-sql-driver/mysql"
)

// TestMariaDBLatestRowsOnRealSchema reads the latest world rules and
// character states from real MariaDB. Like the edited-turn test it makes and
// drops its own "test_" database, so the DSN must name none.
func TestMariaDBLatestRowsOnRealSchema(t *testing.T) {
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
	name := fmt.Sprintf("test_ac_latest_rows_%d", time.Now().UnixNano())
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
	if _, err := db.ExecContext(ctx, `
INSERT INTO world_rules (id, chat_session_id, scope, scope_name, category, `+"`key`"+`, value_json, source_turn, suppressed) VALUES
 (1,'s1','root',NULL,'a','magic','{}',1,0),
 (2,'s1','root',NULL,'b','magic','{}',3,0),
 (3,'s1','root',NULL,'a','magic','{}',2,0),
 (4,'s1','root','north','a','magic','{}',1,0),
 (5,'s1','root',NULL,'a','tie','{}',NULL,0),
 (6,'s1','root',NULL,'a','tie','{}',0,0),
 (7,'s1','root',NULL,'a','hidden','{}',1,0),
 (8,'s1','root',NULL,'a','hidden','{}',2,1),
 (9,'s2','root',NULL,'a','magic','{}',9,0);
INSERT INTO character_states (id, chat_session_id, character_name, personality_json, turn_index) VALUES
 (1,'s1','Mina','{"v":1}',1),
 (2,'s1','Mina','{"v":2}',3),
 (3,'s1','Mina','{"v":3}',3),
 (4,'s1','mina','{"v":4}',2),
 (5,'s1','Zoë','{"v":5}',2),
 (6,'s1','Zoe','{"v":6}',1),
 (7,'s1','','{"v":7}',1),
 (8,'s1','','{"v":8}',1),
 (9,'s2','Mina','{"v":9}',9);`); err != nil {
		t.Fatal(err)
	}
	m := &mariadbStore{db: db}
	check := func(what string, got any, err error, want any) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s = %v, want %v", what, got, want)
		}
	}
	ruleIDs := func(items []WorldRule) []int64 {
		out := []int64{}
		for _, item := range items {
			out = append(out, item.ID)
		}
		return out
	}
	stateIDs := func(items []CharacterState) []int64 {
		out := []int64{}
		for _, item := range items {
			out = append(out, item.ID)
		}
		return out
	}
	rules, err := m.ListWorldRules(ctx, "s1")
	check("rules", len(rules), err, 4)
	seen := map[int64]bool{}
	for _, id := range ruleIDs(rules) {
		seen[id] = true
	}
	check("latest rules", seen, nil, map[int64]bool{2: true, 4: true, 6: true, 8: true})
	inherited, err := m.ListInheritedWorldRules(ctx, "s1", "root", "")
	check("inherited rules", ruleIDs(inherited), err, []int64{6, 2})
	states, err := m.ListCharacterStates(ctx, "s1")
	check("character states", stateIDs(states), err, []int64{3, 5, 8, 7, 6})
	stateNames := []string{}
	for _, state := range states {
		stateNames = append(stateNames, state.CharacterName)
	}
	names, err := m.ListCharacterNames(ctx, "s1")
	check("character names", names, err, stateNames)
	check("the whole row", states[0].PersonalityJSON, nil, `{"v":3}`)
	before, err := m.ListCharacterStatesCurrentBefore(ctx, "s1", 3)
	check("states before turn 3", stateIDs(before), err, []int64{5, 4, 8})
	all, err := m.ListCharacterStatesCurrentBefore(ctx, "s1", 0)
	check("states with no limit", stateIDs(all), err, []int64{3, 5, 8})

	if _, err := db.ExecContext(ctx, `SET FOREIGN_KEY_CHECKS = 0;
INSERT INTO status_change_events (id, chat_session_id, registry_id, status_key, owner_scope, owner_id, event_kind, evidence_json) VALUES
 (1,'s1',1,'narrative','entity','a','set','{"source_revision":"r1"}'),
 (2,'s1',1,'narrative','entity','a','set','{}'),
 (3,'s1',1,'narrative','entity','a','set','{"source_revision":" "}'),
 (4,'s1',1,'narrative','entity','a','set','{"nested":{"source_revision":"r1"}}'),
 (5,'s1',1,'narrative','entity','a','set','{"source_revision":null}'),
 (6,'s1',1,'narrative','entity','a','set','[]'),
 (7,'s1',1,'clock','entity','a','set','{}'),
 (8,'s2',1,'narrative','entity','a','set','{}');
SET FOREIGN_KEY_CHECKS = 1;`); err != nil {
		t.Fatal(err)
	}
	events, err := m.ListUnsourcedStatusChangeEvents(ctx, "s1", "narrative")
	eventIDs := map[int64]bool{}
	for _, event := range events {
		eventIDs[event.ID] = true
	}
	check("events without a revision", eventIDs, err, map[int64]bool{2: true, 3: true, 4: true, 5: true, 6: true})
}

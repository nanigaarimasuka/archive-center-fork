package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/httpapi"
)

// A lorebook that changes, changes back, is deleted and is read again.
func TestLorebookHistoryHTTPMariaDB(t *testing.T) {
	db, st := feedback43Database(t)
	t.Setenv("ARCHIVE_CENTER_DATA_DIR", t.TempDir())
	cfg := config.Default()
	cfg.StoreMode = config.StoreModeMariaDBAuthority
	server := httpapi.NewServer(cfg)
	server.Store = st
	routes := http.NewServeMux()
	server.RegisterRoutes(routes)
	const session = "lorebook-history"
	call := func(method, path, body string, code int) map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, httptest.NewRequest(method, "/sessions/"+session+"/lorebook-reference/"+path, strings.NewReader(body)))
		if rec.Code != code {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
		}
		var result map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	minute := 0
	sync := func(modules, entries, action string) {
		t.Helper()
		minute++
		result := call("POST", "snapshots", fmt.Sprintf(`{"contract_version":"lorebook_reference_snapshot.v1","consent_state":"active","observation_state":"observed","complete_snapshot":true,
			"character_index":1,"chat_index":2,"enabled_modules_observed":true,"enabled_module_ids":[%s],"observed_at":"2026-12-29T10:%02d:00Z","entries":[%s]}`, modules, minute, entries), 201)
		if got := result["snapshot"].(map[string]any)["lifecycle_action"]; got != action {
			t.Fatalf("lifecycle_action=%v want %s", got, action)
		}
	}
	rows := func(snapshots, entries int) {
		t.Helper()
		var gotSnapshots, gotEntries int
		if err := db.QueryRow(`SELECT COUNT(DISTINCT snapshot.snapshot_id), COUNT(entry.entry_record_id) FROM lorebook_reference_snapshots AS snapshot
			JOIN lorebook_reference_scopes AS scope ON scope.scope_id = snapshot.scope_id AND scope.chat_session_id = ?
			LEFT JOIN lorebook_reference_entries AS entry ON entry.snapshot_id = snapshot.snapshot_id`, session).Scan(&gotSnapshots, &gotEntries); err != nil {
			t.Fatal(err)
		}
		if gotSnapshots != snapshots || gotEntries != entries {
			t.Fatalf("snapshots=%d entries=%d want %d %d", gotSnapshots, gotEntries, snapshots, entries)
		}
	}
	past := func() []map[string]any {
		t.Helper()
		list := []map[string]any{}
		for _, item := range call("GET", "past", "", 200)["items"].([]any) {
			list = append(list, item.(map[string]any))
		}
		return list
	}
	const (
		gate     = `{"id":"gate","key":"gate","comment":"Gate","content":"Opens at dawn.","alwaysActive":true,"insertorder":100,"extentions":{"a":1},"bookVersion":2,"origin":"character"}`
		gateLate = `{"id":"gate","key":"gate","comment":"Gate","content":"Opens at noon.","alwaysActive":true,"insertorder":100,"origin":"character"}`
		inn      = `{"id":"inn","key":"inn","comment":"Inn","content":"Warm soup.","origin":"chat"}`
	)
	const replaced, confirmed = "current_projection_replaced", "current_projection_confirmed"

	sync("", gate, replaced)
	sync("", gate, confirmed)
	sync("", gate, confirmed)
	rows(1, 1)
	if got := past(); len(got) != 0 {
		t.Fatalf("past=%v", got)
	}

	sync("", gateLate+","+inn, replaced)
	rows(2, 3)
	list := past()
	if len(list) != 1 || list[0]["entry_count"] != 1.0 || list[0]["added"] != 1.0 || list[0]["changed"] != 1.0 || list[0]["removed"] != 0.0 {
		t.Fatalf("past=%v", list)
	}
	first := list[0]["snapshot_id"].(string)
	entry := call("GET", "past/"+first, "", 200)["items"].([]any)[0].(map[string]any)
	if entry["content"] != "Opens at dawn." || entry["source_identity"] != "character" || entry["always_active"] != true ||
		entry["insert_order"] != 100.0 || entry["book_version"] != 2.0 || entry["extensions_json"] != `{"a":1}` {
		t.Fatalf("entry=%v", entry)
	}

	// Back to the first: the second is the earlier one now, the first is there once.
	sync("", gate, replaced)
	rows(2, 3)
	if list = past(); len(list) != 1 || list[0]["entry_count"] != 2.0 || list[0]["removed"] != 1.0 || list[0]["changed"] != 1.0 {
		t.Fatalf("past=%v", list)
	}

	// Another set of modules with the same lorebook keeps it once as well, and
	// with another lorebook the one before becomes an earlier one.
	sync(`"m"`, gate, replaced)
	rows(2, 3)
	sync(`"m"`, inn, replaced)
	rows(3, 4)
	if list = past(); len(list) != 2 {
		t.Fatalf("past=%v", list)
	}

	call("DELETE", "past/nothing", "", 404)
	call("GET", "past/nothing", "", 404)
	if got := call("DELETE", "past/"+list[0]["snapshot_id"].(string), "", 200)["deleted"]; got != 1.0 {
		t.Fatalf("deleted=%v", got)
	}
	rows(2, 3)
	if got := call("DELETE", "past", "", 200)["deleted"]; got != 1.0 {
		t.Fatalf("deleted=%v", got)
	}
	rows(1, 1)
	current := call("GET", "current?scope_mode=latest_session", "", 200)
	if items := current["items"].([]any); len(items) != 1 || items[0].(map[string]any)["content"] != "Warm soup." {
		t.Fatalf("current=%v", current)
	}
	call("DELETE", "past/"+current["latest_snapshot"].(map[string]any)["snapshot_id"].(string), "", 409)

	// An empty lorebook leaves the one before as an earlier one.
	sync(`"m"`, "", replaced)
	sync(`"m"`, "", confirmed)
	rows(2, 1)
	if list = past(); len(list) != 1 || list[0]["removed"] != 1.0 {
		t.Fatalf("past=%v", list)
	}
	sync(`"m"`, inn, replaced)
	rows(1, 1)
}

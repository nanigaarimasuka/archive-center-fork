package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// personaBroken fails with err on the calls named in fail; "owner 3" is the
// change of the owner of memory 3.
type personaBroken struct {
	*personaRouteFakeStore
	fail map[string]error
}

func newPersonaBroken(memories ...store.ProtagonistEntityMemory) *personaBroken {
	st := &personaBroken{newPersonaRouteFakeStore(), map[string]error{}}
	for i, memory := range memories {
		memory.ID, memory.SourceChatSessionID = int64(i+1), "s"
		st.entityMemories = append(st.entityMemories, memory)
	}
	return st
}

func (s *personaBroken) CreatePersonaMemoryCapsule(ctx context.Context, capsule *store.PersonaMemoryCapsule, entries []store.PersonaMemoryEntry) (*store.PersonaMemoryCapsule, error) {
	if err := s.fail["create"]; err != nil {
		return nil, err
	}
	return s.personaRouteFakeStore.CreatePersonaMemoryCapsule(ctx, capsule, entries)
}
func (s *personaBroken) ListPersonaMemoryCapsules(ctx context.Context, filter store.PersonaCapsuleFilter) ([]store.PersonaMemoryCapsule, error) {
	items, _ := s.personaRouteFakeStore.ListPersonaMemoryCapsules(ctx, filter)
	return items, s.fail["list"]
}
func (s *personaBroken) GetPersonaMemoryCapsule(ctx context.Context, id int64) (*store.PersonaMemoryCapsule, []store.PersonaMemoryEntry, error) {
	if err := s.fail["get"]; err != nil {
		return nil, nil, err
	}
	return s.personaRouteFakeStore.GetPersonaMemoryCapsule(ctx, id)
}
func (s *personaBroken) DeletePersonaMemoryCapsule(ctx context.Context, id int64) error {
	if err := s.fail["delete"]; err != nil {
		return err
	}
	return s.personaRouteFakeStore.DeletePersonaMemoryCapsule(ctx, id)
}
func (s *personaBroken) AttachPersonaMemoryCapsule(ctx context.Context, attachment *store.PersonaCapsuleAttachment) error {
	if err := s.fail["attach"]; err != nil {
		return err
	}
	return s.personaRouteFakeStore.AttachPersonaMemoryCapsule(ctx, attachment)
}
func (s *personaBroken) DetachPersonaMemoryCapsule(ctx context.Context, id int64, sid string) error {
	if err := s.fail["detach"]; err != nil {
		return err
	}
	return s.personaRouteFakeStore.DetachPersonaMemoryCapsule(ctx, id, sid)
}
func (s *personaBroken) ListPersonaCapsuleAttachments(ctx context.Context, sid string) ([]store.PersonaCapsuleAttachment, error) {
	items, _ := s.personaRouteFakeStore.ListPersonaCapsuleAttachments(ctx, sid)
	return items, s.fail["list"]
}
func (s *personaBroken) ListAttachedPersonaMemoryEntries(ctx context.Context, sid string, limit int) ([]store.PersonaMemoryEntry, error) {
	items, _ := s.personaRouteFakeStore.ListAttachedPersonaMemoryEntries(ctx, sid, limit)
	return items, s.fail["list"]
}
func (s *personaBroken) CreateProtagonistEntityMemory(ctx context.Context, item *store.ProtagonistEntityMemory) (*store.ProtagonistEntityMemory, error) {
	if err := s.fail["create"]; err != nil {
		return nil, err
	}
	return s.personaRouteFakeStore.CreateProtagonistEntityMemory(ctx, item)
}
func (s *personaBroken) ListProtagonistEntityMemories(ctx context.Context, filter store.ProtagonistEntityMemoryFilter) ([]store.ProtagonistEntityMemory, error) {
	items, _ := s.personaRouteFakeStore.ListProtagonistEntityMemories(ctx, filter)
	return items, s.fail["list"]
}
func (s *personaBroken) UpdateProtagonistEntityMemoryOwner(ctx context.Context, update store.ProtagonistEntityMemoryOwnerUpdate) error {
	if err := s.fail[fmt.Sprint("owner ", update.ID)]; err != nil {
		return err
	}
	return s.personaRouteFakeStore.UpdateProtagonistEntityMemoryOwner(ctx, update)
}
func (s *personaBroken) UpdateProtagonistEntityMemory(ctx context.Context, update store.ProtagonistEntityMemoryUpdate) error {
	if err := s.fail["update"]; err != nil {
		return err
	}
	return s.personaRouteFakeStore.UpdateProtagonistEntityMemory(ctx, update)
}
func (s *personaBroken) DeleteProtagonistEntityMemory(ctx context.Context, id int64) error {
	if err := s.fail["delete"]; err != nil {
		return err
	}
	return s.personaRouteFakeStore.DeleteProtagonistEntityMemory(ctx, id)
}

func personaCall(t *testing.T, st store.Store, route, body string) (int, map[string]any) {
	t.Helper()
	mux := http.NewServeMux()
	(&Server{Store: st}).registerPersonaRoutes(mux)
	method, path, _ := strings.Cut(route, " ")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	var answer map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("%s: %q", route, rec.Body)
	}
	return rec.Code, answer
}

const (
	memoryRoute  = "/subjective-entity-memories"
	capsuleRoute = "/persona-capsules"
)

func TestPersonaRoutesThatRefuse(t *testing.T) {
	const bad, missing = "400 bad_request", "400 missing_param"
	for _, test := range [][3]string{
		{"POST " + memoryRoute, "{", bad}, {"POST " + memoryRoute, `{"source_chat_session_id":"s","memory_text":"a"}`, missing}, {"POST " + memoryRoute, `{"owner_entity_key":"a","memory_text":"a"}`, missing}, {"POST " + memoryRoute, `{"owner_entity_key":"a","source_chat_session_id":"s","memory_text":" "}`, missing},
		{"PATCH " + memoryRoute + "/x", "{}", bad}, {"PATCH " + memoryRoute + "/0", "{}", bad}, {"PATCH " + memoryRoute + "/1", "[]", bad}, {"PATCH " + memoryRoute + "/1", "{}", missing}, {"PATCH " + memoryRoute + "/1", `{"persona_entity_key":"a"}`, missing},
		{"PATCH " + memoryRoute + "/1", `{"persona_entity_key":"a","memory_text":"a","tags_json":"{}"}`, bad}, {"PATCH " + memoryRoute + "/1", `{"persona_entity_key":"a","memory_text":"a","tags_json":"[1]"}`, bad}, {"PATCH " + memoryRoute + "/9", `{"persona_entity_key":"a","memory_text":"a"}`, "404 <nil>"},
		{"DELETE " + memoryRoute + "/-1", "", bad}, {"DELETE " + memoryRoute + "/9", "", "404 <nil>"},
		{"GET " + memoryRoute + "/entities?source_chat_session_id=+", "", missing},
		{"POST " + memoryRoute + "/capsule", "", bad}, {"POST " + memoryRoute + "/capsule", `{"source_chat_session_id":"s"}`, missing}, {"POST " + memoryRoute + "/capsule", `{"owner_entity_key":"a"}`, missing}, {"POST " + memoryRoute + "/capsule", `{"owner_entity_key":"nobody","source_chat_session_id":"s"}`, missing}, {"POST " + memoryRoute + "/capsule", `{"owner_entity_key":"a","source_chat_session_id":"s","memory_ids":[9]}`, missing},
		{"POST " + memoryRoute + "/alias-repair", "{", bad}, {"POST " + memoryRoute + "/alias-repair", "", missing},
		{"POST " + memoryRoute + "/force-merge", "", bad}, {"POST " + memoryRoute + "/force-merge", `{"target_owner_key":"a","memory_ids":[1]}`, missing}, {"POST " + memoryRoute + "/force-merge", `{"source_chat_session_id":"s","memory_ids":[1]}`, missing}, {"POST " + memoryRoute + "/force-merge", `{"source_chat_session_id":"s","target_owner_key":"a","memory_ids":[0,-1],"source_owner_keys":[" "]}`, missing},
		{"POST " + capsuleRoute, "", bad}, {"POST " + capsuleRoute, `{"source_chat_session_id":"s"}`, missing}, {"POST " + capsuleRoute, `{"persona_key":"a"}`, missing}, {"POST " + capsuleRoute, `{"persona_key":"a","source_chat_session_id":"s"}`, missing}, {"POST " + capsuleRoute, `{"persona_key":"a","source_chat_session_id":"s","entries":[{"memory_text":" "}]}`, missing},
		{"GET " + capsuleRoute + "/x", "", bad}, {"GET " + capsuleRoute + "/0", "", bad}, {"GET " + capsuleRoute + "/9", "", "404 not_found"}, {"DELETE " + capsuleRoute + "/x", "", bad}, {"DELETE " + capsuleRoute + "/9", "", "404 not_found"},
		{"POST " + capsuleRoute + "/x/attach", "{}", bad}, {"POST " + capsuleRoute + "/1/attach", "", bad}, {"POST " + capsuleRoute + "/1/attach", "{}", missing},
		{"DELETE " + capsuleRoute + "/x/attach?target_chat_session_id=t", "", bad}, {"DELETE " + capsuleRoute + "/1/attach", "", missing}, {"GET " + capsuleRoute + "/attachments", "", missing}, {"GET " + capsuleRoute + "/attached-entries", "", missing},
	} {
		st := newPersonaBroken(store.ProtagonistEntityMemory{OwnerEntityKey: "a", OwnerEntityName: "a", MemoryText: "kept"})
		code, answer := personaCall(t, st, test[0], test[1])
		if got := fmt.Sprint(code, " ", answer["code"]); got != test[2] {
			t.Errorf("%s %s: %s %v", test[0], test[1], got, answer)
		}
		if len(st.entityMemories) != 1 || st.entityMemories[0].MemoryText != "kept" || len(st.capsules)+len(st.attachments) != 0 {
			t.Errorf("%s %s changed something", test[0], test[1])
		}
	}
}

func TestPersonaRoutesWithABrokenStore(t *testing.T) {
	for _, test := range [][3]string{
		{"POST " + memoryRoute, `{"owner_entity_key":"a","source_chat_session_id":"s","memory_text":"a"}`, "create"},
		{"GET " + memoryRoute, "", "list"}, {"GET " + memoryRoute + "?owner_entity_key=a", "", "list"}, {"GET " + memoryRoute + "?owner_entity_key=a&source_chat_session_id=s", "", "list"}, {"GET " + memoryRoute + "/entities?source_chat_session_id=s", "", "list"},
		{"PATCH " + memoryRoute + "/1", `{"owner_entity_key":"a","memory_text":"a"}`, "update"}, {"DELETE " + memoryRoute + "/1", "", "delete"},
		{"POST " + memoryRoute + "/capsule", `{"owner_entity_key":"a","source_chat_session_id":"s"}`, "list"}, {"POST " + memoryRoute + "/capsule", `{"owner_entity_key":"a","source_chat_session_id":"s"}`, "create"},
		{"POST " + memoryRoute + "/alias-repair", `{"source_chat_session_id":"s"}`, "list"}, {"POST " + memoryRoute + "/force-merge", `{"source_chat_session_id":"s","target_owner_key":"b","memory_ids":[1]}`, "list"},
		{"POST " + capsuleRoute, `{"persona_key":"a","source_chat_session_id":"s","entries":[{"memory_text":"a"}]}`, "create"}, {"GET " + capsuleRoute, "", "list"}, {"GET " + capsuleRoute + "/1", "", "get"}, {"DELETE " + capsuleRoute + "/1", "", "delete"},
		{"POST " + capsuleRoute + "/1/attach", `{"target_chat_session_id":"t"}`, "attach"}, {"DELETE " + capsuleRoute + "/1/attach?target_chat_session_id=t", "", "detach"}, {"GET " + capsuleRoute + "/attachments?target_chat_session_id=t", "", "list"}, {"GET " + capsuleRoute + "/attached-entries?target_chat_session_id=t", "", "list"},
	} {
		st := newPersonaBroken(store.ProtagonistEntityMemory{OwnerEntityKey: "a", OwnerEntityName: "a", MemoryText: "kept"})
		st.fail[test[2]] = errBroken
		if code, answer := personaCall(t, st, test[0], test[1]); code != 500 || !strings.Contains(fmt.Sprint(answer["error"]), "disk full") {
			t.Errorf("%s: %d %v", test[0], code, answer)
		}
		if code, _ := personaCall(t, store.NewNoopStore(), test[0], test[1]); code != 501 {
			t.Errorf("%s without the store: %d", test[0], code)
		}
	}
	// One that has the memories but not what the route needs beside them.
	memories := struct {
		store.Store
		store.ProtagonistEntityMemoryStore
	}{store.NewNoopStore(), newPersonaBroken(store.ProtagonistEntityMemory{OwnerEntityKey: "k", OwnerEntityName: "Mina", TagsJSON: `["entity_force_merged"]`})}
	for _, route := range [][2]string{{"/capsule", ""}, {"/force-merge", ""}, {"/alias-repair", `{"source_chat_session_id":"s","apply":true}`}} {
		if code, _ := personaCall(t, memories, "POST "+memoryRoute+route[0], route[1]); code != 501 {
			t.Errorf("%s: %d", route[0], code)
		}
	}
}

func TestEntityMemoryIsKeptWhole(t *testing.T) {
	for _, test := range []struct{ body, want string }{
		{`{"owner_entity_key":" mina ","memory_text":" a "}`, `mina mina mina mina protagonist player_known a portable_persona_recollection requires_explicit_attachment null 0 0`},
		{`{"persona_entity_key":"Mina Lee","memory_text":"a","tags":["x"]}`, `minalee minalee Mina Lee Mina Lee protagonist player_known a portable_persona_recollection requires_explicit_attachment ["x","owner_entity_alias_key:Mina Lee","entity_alias_canonicalized"] 0 0`},
		{`{"persona_entity_key":"mina","persona_entity_name":"Mina","owner_entity_role":"NPC","owner_visibility":"Owner_Private","memory_text":"a","portability":" p ","target_reveal_policy":"user_directed_reveal_only","importance_10":11,"emotional_weight":-1}`, `mina mina Mina Mina npc owner_private a p user_directed_reveal_only null 10 0`},
		{`{"owner_entity_key":"mina","owner_entity_name":"Mina","persona_entity_name":"Other","owner_entity_role":"odd","owner_visibility":"odd","memory_text":"a","importance_10":-1,"emotional_weight":2}`, `mina mina Mina Mina protagonist player_known a portable_persona_recollection requires_explicit_attachment null 0 1`},
	} {
		st := newPersonaBroken()
		body := strings.Replace(test.body, "{", `{"source_chat_session_id":" s ","source_character_name":" c ","source_turn_index":4,"evidence_excerpt":" e ","secret_guard":true,`, 1)
		code, answer := personaCall(t, st, "POST "+memoryRoute, body)
		if code != 201 || answer["status"] != "ok" || !reflect.DeepEqual(answer["policy"], parseJSONMap(jsonText(t, protagonistEntityMemoryPolicy()))) {
			t.Errorf("%s: %d %v", test.body, code, answer)
			continue
		}
		m := st.entityMemories[0]
		if got := fmt.Sprintln(m.OwnerEntityKey, m.PersonaEntityKey, m.OwnerEntityName, m.PersonaEntityName, m.OwnerEntityRole, m.OwnerVisibility, m.MemoryText, m.Portability, m.TargetRevealPolicy, m.TagsJSON, m.Importance10, m.EmotionalWeight); got != test.want+"\n" {
			t.Errorf("%s:\n%swant\n%s", test.body, got, test.want)
		}
		if m.SourceChatSessionID != "s" || m.SourceCharacterName != "c" || m.SourceTurn != 4 || m.EvidenceExcerpt != "e" || !m.SecretGuard {
			t.Errorf("%+v", m)
		}
	}
}

func TestEntityMemoryIsChangedAsAWhole(t *testing.T) {
	for body, want := range map[string]string{
		`"persona_entity_key":" b "`:                                        `b b b protagonist player_known ["subjective_entity_memory","entity_manual_owner_edit","owner_entity_key:b","owner_entity_name:b"]`,
		`"owner_entity_key":"b","owner_entity_name":" B ","tags":["x",""]`:  `b b B protagonist player_known ["x","subjective_entity_memory","entity_manual_owner_edit","owner_entity_key:b","owner_entity_name:B"]`,
		`"owner_entity_key":"b","tags":["x"],"tags_json":" [\"y\", \"y\"]"`: `b b b protagonist player_known ["y","subjective_entity_memory","entity_manual_owner_edit","owner_entity_key:b","owner_entity_name:b"]`,
		`"owner_entity_key":"b","persona_entity_key":"p","owner_entity_name":"B","owner_entity_role":"npc","owner_visibility":"admin_only","tags":["owner_entity_key: a","owner_entity_key:b","owner_entity_key:","owner_entity_name:A","owner_entity_name:B","owner_entity_name: "]`: `b p B npc admin_only ["owner_entity_alias_key:a","owner_entity_alias:A","subjective_entity_memory","entity_manual_owner_edit","owner_entity_key:b","owner_entity_name:B"]`,
	} {
		st := newPersonaBroken(store.ProtagonistEntityMemory{SourceTurn: 3}, store.ProtagonistEntityMemory{MemoryText: "other"})
		code, answer := personaCall(t, st, "PATCH "+memoryRoute+"/1", `{"memory_text":" new ","source_character_name":" c ","evidence_excerpt":" e ","source_chat_session_id":"elsewhere","source_turn_index":9,"importance_10":3,"emotional_weight":0.5,"secret_guard":true,`+body+`}`)
		m := st.entityMemories[0]
		if got := fmt.Sprint(m.OwnerEntityKey, " ", m.PersonaEntityKey, " ", m.OwnerEntityName, " ", m.OwnerEntityRole, " ", m.OwnerVisibility, " ", m.TagsJSON); code != 200 || answer["id"] != 1.0 || got != want {
			t.Errorf("%s: %d\n%s, want\n%s", body, code, got, want)
		}
		if m.MemoryText != "new" || m.SourceCharacterName != "c" || m.EvidenceExcerpt != "e" || m.SourceChatSessionID != "s" || m.SourceTurn != 3 || m.Importance10 != 3 || m.EmotionalWeight != 0.5 || !m.SecretGuard || m.Portability != "portable_persona_recollection" || st.entityMemories[1].MemoryText != "other" {
			t.Errorf("%+v", m)
		}
	}
	st := newPersonaBroken(store.ProtagonistEntityMemory{}, store.ProtagonistEntityMemory{})
	if code, answer := personaCall(t, st, "DELETE "+memoryRoute+"/1", ""); code != 200 || answer["status"] != "ok" || answer["id"] != 1.0 || len(st.entityMemories) != 1 || st.entityMemories[0].ID != 2 {
		t.Errorf("%d %v", code, answer)
	}
}

func TestEntityMemoriesAreListedCompletely(t *testing.T) {
	st := newPersonaBroken(
		store.ProtagonistEntityMemory{OwnerEntityKey: "mina", OwnerEntityName: "Mina"}, store.ProtagonistEntityMemory{OwnerEntityKey: "mina", OwnerEntityName: "Mina"},
		store.ProtagonistEntityMemory{PersonaEntityKey: "mina", PersonaEntityName: "Mina", OwnerEntityRole: "npc"}, store.ProtagonistEntityMemory{OwnerEntityKey: "juno", OwnerEntityName: "Juno"}, store.ProtagonistEntityMemory{OwnerEntityKey: "juno"},
	)
	for query, want := range map[string]string{
		"":                       "[5 4 3 2 1] false all_matching_rows",
		"limit=x":                "[5 4 3 2 1] false all_matching_rows",
		"limit=-1":               "[5 4 3 2 1] false all_matching_rows",
		"limit=4":                "[5 4 3 2] true explicit_limit",
		"limit=5":                "[5 4 3 2 1] false explicit_limit",
		"owner_entity_key=mina":  "[3 2 1] false all_matching_rows",
		"owner_entity_role=npc":  "[3] false all_matching_rows",
		"owner_entity_role=odd":  "[5 4 3 2 1] false all_matching_rows",
		"owner_visibility=odd":   "[5 4 3 2 1] false all_matching_rows",
		"owner_entity_name=JUNO": "[5 4] false all_matching_rows",
		"persona_entity_key=mina&source_chat_session_id=s":       "[1 2 3] false all_matching_rows",
		"owner_entity_key=mina&source_chat_session_id=s&limit=2": "[1 2] true explicit_limit",
		"owner_entity_key=mina&source_chat_session_id=s&limit=1": "[1] true explicit_limit",
		// The limit counts what has the name, not what was looked through.
		"owner_entity_name=juno&limit=1":  "[5] true explicit_limit",
		"owner_entity_name=juno&limit=2":  "[5 4] false explicit_limit",
		fmt.Sprint("limit=", math.MaxInt): "[5 4 3 2 1] false explicit_limit",
	} {
		code, answer := personaCall(t, st, "GET "+memoryRoute+"?"+query, "")
		var ids []any
		for _, item := range sliceFromAny(answer["items"]) {
			ids = append(ids, mapFromAny(item)["id"])
		}
		if got := fmt.Sprint(ids, " ", answer["has_more"], " ", answer["selection_mode"]); code != 200 || got != want || answer["count"] != float64(len(ids)) || answer["complete_result"] == answer["has_more"] {
			t.Errorf("%s: %s, want %s", query, got, want)
		}
	}
}

func TestEntityBundles(t *testing.T) {
	st := newPersonaBroken(
		store.ProtagonistEntityMemory{OwnerEntityKey: "mina", OwnerEntityName: "Mina", SourceTurn: 3, MemoryText: " ", Importance10: 2},
		store.ProtagonistEntityMemory{OwnerEntityKey: "mina", OwnerEntityName: "Mina", SourceTurn: 7, MemoryText: strings.Repeat("a", 200), Importance10: 5, OwnerVisibility: "owner_private"},
		store.ProtagonistEntityMemory{OwnerEntityKey: "mina", OwnerEntityName: "Mina", SourceTurn: 5, MemoryText: "c", Importance10: 1},
		store.ProtagonistEntityMemory{OwnerEntityKey: "???", OwnerEntityName: "???", OwnerEntityRole: "npc"},
		store.ProtagonistEntityMemory{},
		store.ProtagonistEntityMemory{OwnerEntityKey: "juno", OwnerEntityName: "Juno", SourceTurn: 2, MemoryText: " "},
		store.ProtagonistEntityMemory{OwnerEntityKey: "juno", OwnerEntityName: "Juno", SourceTurn: 1, MemoryText: "b"},
	)
	code, answer := personaCall(t, st, "GET "+memoryRoute+"/entities?source_chat_session_id=s", "")
	var got []string
	for _, raw := range sliceFromAny(answer["items"]) {
		item := mapFromAny(raw)
		got = append(got, fmt.Sprint(item["owner_entity_key"], " ", item["owner_entity_name"], " ", item["owner_entity_role"], " ", item["owner_visibility"], " ", item["memory_count"], " ", item["mixed_owner_scope"], " ", item["latest_turn_index"], " ", len(fmt.Sprint(item["latest_memory_text"])), " ", item["max_importance_10"], " ", item["default_prepare_lane"], " ", item["secret_guard_required"]))
	}
	if want := []string{"mina Mina protagonist owner_private 3 true 7 180 5 character_private_recollection true", "juno Juno protagonist player_known 2 false 2 1 0 persona_recollection false", "unknown unknown protagonist player_known 1 false 0 0 0 persona_recollection false", "??? ??? npc player_known 1 false 0 0 0 character_private_recollection true"}; code != 200 || !slices.Equal(got, want) {
		t.Errorf("%d\n%s", code, strings.Join(got, "\n"))
	}
}

func TestCapsuleOfMixedMemoriesKeepsSecrets(t *testing.T) {
	open := store.ProtagonistEntityMemory{OwnerEntityKey: "mina", OwnerEntityName: "Mina", MemoryText: " open ", OwnerEntityRole: "protagonist", OwnerVisibility: "player_known", Portability: "p", TagsJSON: `["x"]`}
	secret, npc, bare, empty := open, open, store.ProtagonistEntityMemory{PersonaEntityKey: "mina", MemoryText: "bare", Portability: "npc_private_x", SecretGuard: true}, open
	secret.OwnerVisibility, npc.OwnerEntityRole, empty.MemoryText = "owner_private", "npc", " "
	for _, test := range []struct {
		name, more string
		memories   []store.ProtagonistEntityMemory
		want       string
	}{
		{"open", "", []store.ProtagonistEntityMemory{open, empty}, "protagonist player_known subjective_entity_recollection p support_only_persona_recollection all_owner_source_memories true [1]"},
		{"a secret among open ones", "", []store.ProtagonistEntityMemory{open, secret}, "protagonist owner_private npc_private_recollection npc_private_recollection support_only_npc_private_recollection all_owner_source_memories true [1 2]"},
		{"of a character", "", []store.ProtagonistEntityMemory{open, npc}, "npc player_known npc_private_recollection npc_private_recollection support_only_npc_private_recollection all_owner_source_memories true [1 2]"},
		{"only the open one", `,"memory_ids":[1,0]`, []store.ProtagonistEntityMemory{open, secret}, "protagonist player_known subjective_entity_recollection p support_only_persona_recollection explicit_memory_ids false [1]"},
		{"asked for open ones", `,"owner_visibility":"player_known","owner_entity_role":"player"`, []store.ProtagonistEntityMemory{open, secret, npc}, "protagonist player_known subjective_entity_recollection p support_only_persona_recollection all_owner_source_memories true [1]"},
		{"without a scope", "", []store.ProtagonistEntityMemory{bare}, "protagonist player_known subjective_entity_recollection npc_private_x support_only_npc_private_recollection all_owner_source_memories true [1]"},
	} {
		st := newPersonaBroken(test.memories...)
		code, answer := personaCall(t, st, "POST "+memoryRoute+"/capsule", `{"owner_entity_key":" mina ","source_chat_session_id":" s "`+test.more+`}`)
		if code != 201 {
			t.Errorf("%s: %d %v", test.name, code, answer)
			continue
		}
		capsule, policy := st.capsules[0], mapFromAny(answer["policy"])
		entry := st.entries[capsule.ID][0]
		if got := fmt.Sprint(policy["owner_entity_role"], " ", policy["owner_visibility"], " ", capsule.Mode, " ", entry.Portability, " ", entry.InjectionPolicy, " ", answer["selection_mode"], " ", answer["complete_owner_scope"], " ", answer["source_memory_ids"]); got != test.want {
			t.Errorf("%s:\n%s, want\n%s", test.name, got, test.want)
		}
		private := strings.Contains(capsule.Mode, "npc_private")
		if policy["narrator_reveal_blocked"] != private || policy["visible_to_player"] == private || strings.Contains(entry.TagsJSON, `"npc_private"`) != private || strings.Contains(entry.TagsJSON, `"secret_guard"`) != test.memories[0].SecretGuard {
			t.Errorf("%s: %v %s", test.name, policy, entry.TagsJSON)
		}
	}
	// Names: the request's, else those of the memories, else the key.
	for _, test := range []struct {
		more   string
		memory store.ProtagonistEntityMemory
		want   string
	}{
		{"", store.ProtagonistEntityMemory{OwnerEntityKey: "mina", PersonaEntityName: "Mina", MemoryText: "a"}, "Mina|Mina private recollection capsule|Mina subjective recollections from s"},
		{"", store.ProtagonistEntityMemory{OwnerEntityKey: "mina", MemoryText: "a"}, "mina|mina private recollection capsule|mina subjective recollections from s"},
		{`,"title":" T ","summary":" S ","source_character_name":" C ","mode":" M "`, open, "C|T|S"},
	} {
		st := newPersonaBroken(test.memory)
		personaCall(t, st, "POST "+memoryRoute+"/capsule", `{"owner_entity_key":"mina","source_chat_session_id":"s"`+test.more+`}`)
		if capsule := st.capsules[0]; capsule.SourceCharacterName+"|"+capsule.Title+"|"+capsule.Summary != test.want || capsule.PersonaKey != "mina" || (test.more != "") != (capsule.Mode == "M") {
			t.Errorf("%+v", capsule)
		}
	}
}

func TestAliasRepairTellsWhatFailed(t *testing.T) {
	proven := `["confirmed_identity_alias_canonicalized"]`
	fill := func() *personaBroken {
		return newPersonaBroken(
			store.ProtagonistEntityMemory{OwnerEntityKey: "old", OwnerEntityName: "Mina", TagsJSON: `["entity_alias_repaired"]`, MemoryText: "a", SourceTurn: 1},
			store.ProtagonistEntityMemory{OwnerEntityKey: "old", OwnerEntityName: "Mina", TagsJSON: proven, EvidenceExcerpt: "e", MemoryText: "a", SourceTurn: 1},
			store.ProtagonistEntityMemory{OwnerEntityKey: "old", OwnerEntityName: "Mina", TagsJSON: proven, MemoryText: "b", SourceTurn: 2},
			store.ProtagonistEntityMemory{OwnerEntityKey: "mina", OwnerEntityName: "Mina", PersonaEntityKey: "mina", PersonaEntityName: "Mina"},
			store.ProtagonistEntityMemory{OwnerEntityKey: "x", OwnerEntityName: "Juno", TagsJSON: `["entity_alias_repaired"]`},
			store.ProtagonistEntityMemory{OwnerEntityKey: "y", OwnerEntityName: "Sora"},
			store.ProtagonistEntityMemory{},
		)
	}
	st := fill()
	code, answer := personaCall(t, st, "POST "+memoryRoute+"/alias-repair?source_chat_session_id=s", "")
	if code != 200 || answer["status"] != "ok" || answer["dry_run_only"] != true || answer["scanned"] != 7.0 || answer["repairable_count"] != 3.0 || answer["review_required_count"] != 2.0 || answer["updated_count"] != 0.0 || answer["error"] != nil || st.entityMemories[0].OwnerEntityKey != "old" {
		t.Errorf("%d %v", code, answer)
	}
	var groups []string
	for _, raw := range sliceFromAny(answer["groups"]) {
		group := mapFromAny(raw)
		groups = append(groups, fmt.Sprint(group["canonical_owner_key"], " ", group["decision"], " ", group["evidence_status"], " ", group["memory_count"], " ", group["candidate_reasons"]))
	}
	if want := []string{"mina mixed partially_confirmed 4 [previous_explicit_user_merge confirmed_same_entity_record_with_grounded_evidence confirmed_identity_tag_without_grounded_evidence]", "juno confirmed_auto_apply confirmed_identity_evidence 1 [previous_explicit_user_merge]"}; !slices.Equal(groups, want) {
		t.Errorf("%s", strings.Join(groups, "\n"))
	}
	alias := mapFromAny(sliceFromAny(mapFromAny(sliceFromAny(answer["groups"])[0])["aliases"])[0])
	if got := jsonText(t, alias); got != `{"count":3,"memory_ids":[1,2,3],"memory_previews":["a","b"],"owner_entity_key":"old","owner_entity_name":"Mina","source_turns":[1,2]}` {
		t.Error(got)
	}
	for _, apply := range []string{"true", "1", " YES "} {
		st = fill()
		if code, answer = personaCall(t, st, "POST "+memoryRoute+"/alias-repair?apply="+strings.ReplaceAll(apply, " ", "+"), `{"source_chat_session_id":" s "}`); code != 200 || answer["status"] != "ok" || answer["updated_count"] != 3.0 || len(sliceFromAny(answer["errors"])) != 0 {
			t.Errorf("%q: %v", apply, answer)
		}
		if first := st.entityMemories[0]; first.OwnerEntityKey != "mina" || first.PersonaEntityName != "Mina" || first.TagsJSON != `["entity_alias_repaired","subjective_entity_memory","owner_entity_key:mina","owner_entity_name:Mina","owner_entity_alias_key:old","raw_owner_entity_key:old"]` || st.entityMemories[2].OwnerEntityKey != "old" {
			t.Errorf("%+v", first)
		}
	}
	st = fill()
	st.fail["owner 2"] = errBroken
	if code, answer = personaCall(t, st, "POST "+memoryRoute+"/alias-repair?apply=no", `{"source_chat_session_id":"s","apply":true}`); code != 200 || answer["status"] != "partial_error" || answer["updated_count"] != 2.0 || answer["error"] != "1 of 3 memories could not be changed: disk full" || fmt.Sprint(answer["errors"]) != "[disk full]" {
		t.Errorf("%d %v", code, answer)
	}
	if got := subjectiveEntityAliasRepairTags(store.ProtagonistEntityMemory{PersonaEntityKey: "k", PersonaEntityName: "N"}, store.ProtagonistEntityMemory{OwnerEntityKey: "k", OwnerEntityName: "M"}); got != `["subjective_entity_memory","entity_alias_repaired","owner_entity_key:k","owner_entity_name:M","owner_entity_alias:N","raw_owner_entity_name:N"]` {
		t.Error(got)
	}
}

func TestForceMergeTellsWhatFailed(t *testing.T) {
	fill := func() *personaBroken {
		return newPersonaBroken(
			store.ProtagonistEntityMemory{OwnerEntityKey: "a", OwnerEntityName: "A", OwnerEntityRole: "npc", OwnerVisibility: "owner_private", TagsJSON: `["x"]`},
			store.ProtagonistEntityMemory{PersonaEntityKey: "a"}, store.ProtagonistEntityMemory{OwnerEntityKey: "b", OwnerEntityName: "B"}, store.ProtagonistEntityMemory{OwnerEntityKey: "c"},
		)
	}
	call := func(st store.Store, more string) (int, map[string]any) {
		return personaCall(t, st, "POST "+memoryRoute+"/force-merge", `{"source_chat_session_id":" s ","target_owner_key":" b ",`+more+`}`)
	}
	st := fill()
	code, answer := call(st, `"source_owner_keys":[" a "],"memory_ids":[4]`)
	if code != 200 || answer["status"] != "ok" || answer["target_owner_name"] != "b" || answer["matched_count"] != 3.0 || answer["updated_count"] != 3.0 || fmt.Sprint(answer["updated_ids"], answer["errors"]) != "[1 2 4] []" {
		t.Errorf("%d %v", code, answer)
	}
	if first, second := st.entityMemories[0], st.entityMemories[1]; first.OwnerEntityKey != "b" || first.PersonaEntityName != "b" || first.OwnerEntityRole != "protagonist" || first.OwnerVisibility != "player_known" ||
		first.TagsJSON != `["x","subjective_entity_memory","entity_force_merged","owner_entity_key:b","owner_entity_name:b","owner_entity_role:protagonist","owner_visibility:player_known","force_merge_source_owner_key:a","force_merge_source_owner_name:A","force_merge_source_owner_role:npc","force_merge_source_visibility:owner_private"]` ||
		second.TagsJSON != `["subjective_entity_memory","entity_force_merged","owner_entity_key:b","owner_entity_name:b","owner_entity_role:protagonist","owner_visibility:player_known","force_merge_source_owner_key:a","force_merge_source_owner_name:a"]` {
		t.Errorf("%+v\n%+v", first, second)
	}
	st = fill()
	st.fail["owner 1"] = errBroken
	if code, answer = call(st, `"source_owner_keys":["a"]`); code != 200 || answer["status"] != "partial_error" || answer["matched_count"] != 2.0 || answer["updated_count"] != 1.0 || fmt.Sprint(answer["updated_ids"], answer["errors"]) != "[2] [disk full]" || answer["error"] != "1 of 2 memories could not be changed: disk full" {
		t.Errorf("%d %v", code, answer)
	}
	if _, answer = call(fill(), `"memory_ids":[9]`); answer["status"] != "ok" || answer["matched_count"] != 0.0 || fmt.Sprint(answer["updated_ids"]) != "[]" {
		t.Errorf("%v", answer)
	}
	// A name of the user's stays unless the character is known by another.
	if _, answer = call(fill(), `"target_owner_name":" B ","memory_ids":[1]`); answer["target_owner_name"] != "B" || answer["target_owner_key"] != "b" {
		t.Errorf("%v", answer)
	}
}

func TestPersonaCapsulesFromStartToEnd(t *testing.T) {
	st := newPersonaBroken()
	code, answer := personaCall(t, st, "POST "+capsuleRoute, `{"persona_key":" p ","source_chat_session_id":" s ","source_character_name":" c ","title":" t ","mode":" Full_Loop_Memory ","summary":" m ","entries":[{"memory_text":" "},{"memory_text":" a ","source_memory_type":" y ","source_memory_id":3,"source_turn_index":4,"emotional_weight":3,"importance_10":12,"portability":" q ","tags":["x"," x"],"evidence_excerpt":" e ","injection_policy":" i "},{"memory_text":"b"}]}`)
	if code != 201 || answer["entries_count"] != 2.0 {
		t.Fatalf("%d %v", code, answer)
	}
	id := st.capsules[0].ID
	if capsule := st.capsules[0]; capsule.PersonaKey != "p" || capsule.SourceChatSessionID != "s" || capsule.SourceCharacterName != "c" || capsule.Title != "t" || capsule.Mode != "Full_Loop_Memory" || capsule.Summary != "m" {
		t.Errorf("%+v", capsule)
	}
	if entry := st.entries[id][0]; entry.SourceMemoryType != "y" || entry.SourceMemoryID != 3 || entry.SourceTurn != 4 || entry.MemoryText != "a" || entry.EmotionalWeight != 1 || entry.Importance10 != 10 || entry.Portability != "q" || entry.EvidenceExcerpt != "e" || entry.InjectionPolicy != "i" || entry.TagsJSON != `["x","secret_guard","protected_secret_kind:full_loop_memory"]` {
		t.Errorf("%+v", entry)
	}
	path := fmt.Sprint(capsuleRoute, "/", id)
	if code, answer = personaCall(t, st, "GET "+path, ""); code != 200 || mapFromAny(answer["capsule"])["id"] != float64(id) || len(sliceFromAny(answer["entries"])) != 2 {
		t.Errorf("%d %v", code, answer)
	}
	for body, enabled := range map[string]bool{`"injection_mode":" i "`: true, `"injection_mode":"i","enabled":false`: false, `"injection_mode":"i","enabled":true`: true} {
		st.attachments = nil
		if code, answer = personaCall(t, st, "POST "+path+"/attach", `{"target_chat_session_id":" t ",`+body+`}`); code != 200 || answer["attached"] != true || answer["capsule_id"] != float64(id) || answer["target_chat_session_id"] != "t" {
			t.Errorf("%d %v", code, answer)
		}
		if got := st.attachments[0]; got.Enabled != enabled || got.InjectionMode != "i" || got.CapsuleID != id {
			t.Errorf("%s: %+v", body, got)
		}
	}
	st.attachments = []store.PersonaCapsuleAttachment{{CapsuleID: id, TargetChatSessionID: "t", Enabled: true}}
	if _, answer = personaCall(t, st, "GET "+capsuleRoute+"/attachments?target_chat_session_id=+t", ""); answer["count"] != 1.0 || len(sliceFromAny(answer["items"])) != 1 {
		t.Errorf("%v", answer)
	}
	for limit, want := range map[string]string{"": "2 false true all_matching_rows", "1": "1 true false explicit_limit", "2": "2 false true explicit_limit"} {
		_, answer = personaCall(t, st, "GET "+capsuleRoute+"/attached-entries?target_chat_session_id=t&limit="+limit, "")
		if got := fmt.Sprint(answer["count"], " ", answer["has_more"], " ", answer["complete_result"], " ", answer["selection_mode"]); got != want {
			t.Errorf("limit %q: %s", limit, got)
		}
	}
	if code, answer = personaCall(t, st, "DELETE "+path+"/attach?target_chat_session_id=t", ""); code != 200 || answer["detached"] != true || len(st.attachments) != 0 {
		t.Errorf("%d %v", code, answer)
	}
	if code, answer = personaCall(t, st, "DELETE "+path, ""); code != 200 || answer["deleted"] != true || len(st.capsules) != 0 {
		t.Errorf("%d %v", code, answer)
	}
	for _, test := range [][3]string{{"full_loop_memory", "", "full_loop_memory"}, {"REGRESSION_recollection", "cross_world", "regression_recollection"}, {"reincarnation_carryover", "", "reincarnation_carryover"}, {" isekai_carryover", "", "isekai_carryover"}, {"other", " Cross_World ", "cross_world"}, {"other", "other", ""}, {"", "", ""}} {
		want := []string{"x"}
		if test[2] != "" {
			want = append(want, "secret_guard", "protected_secret_kind:"+test[2])
		}
		if got := personaCapsuleEntryContractTags(test[0], test[1], []string{" x", "", "x "}); !slices.Equal(got, want) {
			t.Errorf("%q: %q", test, got)
		}
	}
}

func TestPersonaWordsAreKnownOnes(t *testing.T) {
	for raw, want := range map[string][2]string{" NPC ": {"npc", "npc"}, "supporting_character": {"supporting_character", "supporting_character"}, "Unknown": {"unknown", "unknown"}, "player": {"protagonist", "protagonist"}, "persona": {"protagonist", "protagonist"}, "Protagonist": {"protagonist", "protagonist"}, "odd": {"protagonist", ""}, "": {"protagonist", ""}} {
		if got := [2]string{normalizeSubjectiveEntityRole(raw), normalizeSubjectiveEntityRoleFilter(raw)}; got != want {
			t.Errorf("role %q: %q", raw, got)
		}
	}
	for raw, want := range map[string][2]string{" Owner_Private": {"owner_private", "owner_private"}, "narrator_private": {"narrator_private", "narrator_private"}, "admin_only": {"admin_only", "admin_only"}, "player_known ": {"player_known", "player_known"}, "odd": {"player_known", ""}, "": {"player_known", ""}} {
		if got := [2]string{normalizeSubjectiveEntityVisibility(raw), normalizeSubjectiveEntityVisibilityFilter(raw)}; got != want {
			t.Errorf("visibility %q: %q", raw, got)
		}
	}
	for _, known := range []string{"owner_private_until_revealed", "explicit_user_reveal_required", "current_session_confirmation_required", "explicit_reveal_event_required", "user_directed_reveal_only", "requires_explicit_attachment"} {
		if got := normalizeTargetRevealPolicy(" " + strings.ToUpper(known)); got != known {
			t.Errorf("%s: %s", known, got)
		}
	}
	if got := normalizeTargetRevealPolicy("odd"); got != "requires_explicit_attachment" {
		t.Error(got)
	}
}

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

// brokenCharacters is a session s1 whose methods fail as told.
type brokenCharacters struct {
	*characterIdentityMergeFakeStore
	broken map[string]error
}

var errBroken = errors.New("disk full")

func (b brokenCharacters) ListCharacterStates(ctx context.Context, sid string) ([]store.CharacterState, error) {
	if err := b.broken["states"]; err != nil {
		return nil, err
	}
	return b.characterIdentityMergeFakeStore.ListCharacterStates(ctx, sid)
}

func (b brokenCharacters) ListCharacterEvents(ctx context.Context, sid, name string) ([]store.CharacterEvent, error) {
	if err := b.broken["events"]; err != nil {
		return nil, err
	}
	return b.characterIdentityMergeFakeStore.ListCharacterEvents(ctx, sid, name)
}

// ListChatLogs fails for the texts and for the outline apart.
func (b brokenCharacters) ListChatLogs(ctx context.Context, sid string, from, to int) ([]store.ChatLog, error) {
	if err := b.broken["texts"]; err != nil && from > 0 {
		return nil, err
	}
	if err := b.broken["turns"]; err != nil && from == 0 {
		return nil, err
	}
	return b.characterIdentityMergeFakeStore.ListChatLogs(ctx, sid, from, to)
}

func (b brokenCharacters) GetCharacterState(ctx context.Context, sid, name string) (*store.CharacterState, error) {
	if err := b.broken["state"]; err != nil {
		return nil, err
	}
	return b.characterIdentityMergeFakeStore.GetCharacterState(ctx, sid, name)
}

func (b brokenCharacters) SaveCharacterState(ctx context.Context, item *store.CharacterState) error {
	if err := b.broken["save"]; err != nil {
		return err
	}
	return b.characterIdentityMergeFakeStore.SaveCharacterState(ctx, item)
}

func (b brokenCharacters) SaveCharacterEvent(ctx context.Context, item *store.CharacterEvent) error {
	if err := b.broken["save event"]; err != nil {
		return err
	}
	return b.characterIdentityMergeFakeStore.SaveCharacterEvent(ctx, item)
}

func (b brokenCharacters) DeleteCharacterByName(ctx context.Context, sid, name string) error {
	if err := b.broken["delete"]; err != nil {
		return err
	}
	return b.characterIdentityMergeFakeStore.DeleteCharacterByName(ctx, sid, name)
}

func (b brokenCharacters) SaveAuditLog(ctx context.Context, item *store.AuditLog) error {
	if err := b.broken["audit"]; err != nil {
		return err
	}
	return b.characterIdentityMergeFakeStore.SaveAuditLog(ctx, item)
}

func (b brokenCharacters) ListActiveEntityIdentities(ctx context.Context, sid string) ([]store.EntityIdentity, error) {
	if err := b.broken["identities"]; err != nil {
		return nil, err
	}
	return b.characterIdentityMergeFakeStore.ListActiveEntityIdentities(ctx, sid)
}

func (b brokenCharacters) ListActiveEntityIdentitySurfaces(ctx context.Context, sid string) ([]store.EntityIdentitySurface, error) {
	if err := b.broken["surfaces"]; err != nil {
		return nil, err
	}
	return b.characterIdentityMergeFakeStore.ListActiveEntityIdentitySurfaces(ctx, sid)
}

func (b brokenCharacters) ListReviewedEntityIdentityLinks(ctx context.Context, sid string) ([]store.EntityIdentityLink, error) {
	if err := b.broken["links"]; err != nil {
		return nil, err
	}
	return b.characterIdentityMergeFakeStore.ListReviewedEntityIdentityLinks(ctx, sid)
}

func (b brokenCharacters) ResolveReviewedCanonicalEntityID(ctx context.Context, sid, id string) (string, error) {
	if err := b.broken["root "+id]; err != nil {
		if errors.Is(err, errNoRoot) {
			return " ", nil
		}
		return "half read", err
	}
	return b.characterIdentityMergeFakeStore.ResolveReviewedCanonicalEntityID(ctx, sid, id)
}

var errNoRoot = errors.New("an empty root")

func (b brokenCharacters) ListProtagonistEntityMemories(ctx context.Context, filter store.ProtagonistEntityMemoryFilter) ([]store.ProtagonistEntityMemory, error) {
	if err := b.broken["memories"]; err != nil {
		return nil, err
	}
	return b.characterIdentityMergeFakeStore.ListProtagonistEntityMemories(ctx, filter)
}

func charactersOf(names ...string) brokenCharacters {
	st := brokenCharacters{&characterIdentityMergeFakeStore{narrativeFakeStore: &narrativeFakeStore{}}, map[string]error{}}
	for i, name := range names {
		id := fmt.Sprint("id-", strings.ToLower(name))
		st.characterStates = append(st.characterStates, store.CharacterState{ID: int64(i + 1), ChatSessionID: "s1", CharacterName: name, TurnIndex: 1})
		st.identities = append(st.identities, store.EntityIdentity{StableEntityID: id, ChatSessionID: "s1", EntityKind: "character", CanonicalLabel: name})
		st.surfaces = append(st.surfaces, store.EntityIdentitySurface{StableEntityID: id, ChatSessionID: "s1", SurfaceText: name, NormalizedSurface: comparableEntityKey(name)})
	}
	return st
}

func linkOf(source, target string) store.EntityIdentityLink {
	return store.EntityIdentityLink{LinkID: source + ">" + target, ChatSessionID: "s1", SourceEntityID: source, TargetEntityID: target, LinkKind: store.EntityIdentityLinkKindCanonicalEquivalence, LinkState: store.EntityIdentityLinkStateReviewed}
}

func charactersServer(st store.Store) (*Server, func(method, path, body string) (int, fields)) {
	srv := &Server{Cfg: config.Config{StoreMode: config.StoreModeMariaDBAuthority}, Store: st}
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)
	return srv, func(method, path, body string) (int, fields) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/characters/"+path, strings.NewReader(body)))
		answer := fields{}
		if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
			answer["not JSON"] = w.Body.String()
		}
		return w.Code, answer
	}
}

func TestCharacterRoutesTellWhatWentWrong(t *testing.T) {
	for _, tc := range []struct{ request, body, failing string }{
		{"GET s1", "", "states,events,texts,identities,surfaces,links"},
		{"GET s1/Mina", "", "state"},
		{"GET s1/Mina/events", "", "events"},
		{"PATCH s1/Mina", `{"status": {"mood": "calm"}}`, "state,save"},
		{"PATCH s1/Mina/speech", `{"speech_style": {"default_tone": "dry"}}`, "state,save"},
		{"DELETE s1/Mina", "", "state,events,delete"},
	} {
		method, path, _ := strings.Cut(tc.request, " ")
		for _, failing := range strings.Split(tc.failing, ",") {
			for _, off := range []bool{false, true} {
				st := charactersOf("Mina")
				st.characterStates[0].TurnIndex = 5
				st.characterState = &store.CharacterState{ID: 1, ChatSessionID: "s1", CharacterName: "Mina", AppearanceJSON: `{}`}
				st.broken[failing] = errBroken
				if off {
					st.broken[failing] = fmt.Errorf("asked: %w", store.ErrNotEnabled)
				}
				_, call := charactersServer(st)
				code, answer := call(method, path, tc.body)
				want := 500
				if off && method == "GET" || off && failing == "events" {
					want = 200
				} else if off {
					want = 503
				}
				if code != want || want == 500 && answer["error"] != "disk full" {
					t.Errorf("%s while %s fails (not enabled: %v): %d %v", tc.request, failing, off, code, answer)
				}
				if code != 200 && (len(st.savedCharacterStates)+len(st.auditLogs) > 0 || st.deletedCharacterName != "") {
					t.Errorf("%s while %s fails: something was written", tc.request, failing)
				}
			}
		}
	}
	st := charactersOf("Mina")
	st.broken["state"] = store.ErrNotFound
	_, call := charactersServer(st)
	for _, method := range []string{"GET", "PATCH", "DELETE"} {
		if code, answer := call(method, "s1/Mina", `{"status": {}}`); code != 404 || !strings.Contains(jsonText(t, answer), "character not found: Mina") {
			t.Errorf("%s: %d %v", method, code, answer)
		}
	}
	// A character that cannot be written at all.
	for _, bare := range []store.Store{struct{ store.Store }{st}} {
		_, call = charactersServer(bare)
		for _, method := range []string{"PATCH", "DELETE"} {
			if code, answer := call(method, "s1/Mina", `{"status": {}}`); code != 503 {
				t.Errorf("%s: %d %v", method, code, answer)
			}
		}
	}
	srv, call := charactersServer(st)
	srv.Cfg.StoreMode = ""
	if code, _ := call("DELETE", "s1/Mina", ""); code != 503 {
		t.Errorf("%d", code)
	}
}

func TestCharacterHandlersNeedNames(t *testing.T) {
	srv, _ := charactersServer(charactersOf("Mina"))
	for name, handler := range map[string]http.HandlerFunc{"get": srv.handleCharactersGet, "detail": srv.handleCharacterDetail, "events": srv.handleCharacterEvents, "patch": srv.handleCharacterPatch,
		"delete": srv.handleCharacterDelete, "preview": srv.handleCharacterIdentityMergePreview, "merge": srv.handleCharacterIdentityMerge, "unmerge": srv.handleCharacterIdentityUnmerge} {
		w := httptest.NewRecorder()
		if handler(w, httptest.NewRequest("POST", "/", strings.NewReader("{}"))); w.Code != 400 || !strings.Contains(w.Body.String(), "missing_param") {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
		if !slices.Contains([]string{"detail", "events", "patch", "delete"}, name) {
			continue
		}
		for _, only := range []string{"chat_session_id", "character_name"} {
			w, r := httptest.NewRecorder(), httptest.NewRequest("POST", "/", strings.NewReader("{}"))
			r.SetPathValue(only, "x")
			if handler(w, r); w.Code != 400 {
				t.Errorf("%s with only %s: %d", name, only, w.Code)
			}
		}
	}
}

func TestCharactersListNamesAndLinks(t *testing.T) {
	st := charactersOf("Mina", "Min", "Tower")
	st.identities[2].EntityKind = "place"
	st.links = []store.EntityIdentityLink{linkOf("id-min", "id-mina"), linkOf("id-tower", "id-mina"), linkOf("id-mina", "id-tower")}
	st.links[2].LinkState = "revoked"
	_, call := charactersServer(st)
	code, answer := call("GET", "s1", "")
	if want := []any{fields{"link_id": "id-min>id-mina", "source_entity_id": "id-min", "source_label": "Min", "target_entity_id": "id-mina", "target_label": "Mina", "link_state": "reviewed"}}; code != 200 || !reflect.DeepEqual(answer["identity_links"], want) {
		t.Errorf("%d %v", code, answer["identity_links"])
	}
	mina := sliceMapFromAny(answer["characters"])[0]
	if mina["character_name"] != "Mina" || mina["stable_entity_id"] != "id-mina" || !reflect.DeepEqual(mina["aliases"], []any{"Tower", "Min"}) {
		t.Errorf("%v %v %v", mina["character_name"], mina["stable_entity_id"], mina["aliases"])
	}
	st = charactersOf()
	_, call = charactersServer(st)
	if code, answer = call("GET", "s1", ""); code != 200 || jsonText(t, answer) != `{"characters":[],"chat_session_id":"s1","count":0,"identity_links":[],"omitted_count":0,"status":"ok"}` {
		t.Errorf("%d %v", code, answer)
	}
}

// Only a nameless figure nobody speaks of any more is left out.
func TestCharactersThatAreLeftOut(t *testing.T) {
	st := charactersOf("Norman", "Hooded Man", "NPC_3", "Old tall guard", "Voice", "Girl")
	st.characterStates[5].TurnIndex = 9
	st.identities, st.surfaces = nil, nil
	st.chatLogs = []store.ChatLog{{ID: 1, TurnIndex: 1, Content: "npc_3 waves"}, {ID: 2, TurnIndex: 10, Content: "Nothing."}, {ID: 3, TurnIndex: 9, Content: " A voice  calls. "}}
	_, call := charactersServer(st)
	_, answer := call("GET", "s1", "")
	names := []string{}
	for _, item := range sliceMapFromAny(answer["characters"]) {
		names = append(names, stringFromMap(item, "character_name"))
	}
	if want := []string{"Girl", "Norman", "Voice"}; !slices.Equal(names, want) || answer["omitted_count"] != 3.0 {
		t.Errorf("%q, %v left out", names, answer["omitted_count"])
	}
}

func TestTransientCharacterNames(t *testing.T) {
	for name, want := range map[string]bool{"": true, " ": true, "Norman": false, "Manuel": false, "Humanoid X": false, "man": true, "The Man": true, "Woman2": true, "unknown-girl": true, "[NPC]": true, "Anna Maria Lee": true, "Anna Lee": false, "소녀": false} {
		if looksLikeTransientCharacterName(name) != want {
			t.Errorf("%q", name)
		}
	}
	keywords := func(text string) map[string]struct{} { return extractCharacterRecentKeywords(text) }
	for _, tc := range []struct {
		name, text string
		want       bool
	}{
		{"Mina", "then mina left", true}, {"Mina", "nobody", false}, {"The Man", "a woman came", true}, {"The Man", "it rained", false},
		{"Hooded Man", "the man with a hooded cloak", true}, {"Hooded Man", "the man", false}, {"Hooded red Man", "a hooded man", false}, {"Hooded red Man", "a red, hooded man", true}, {"", "a man", true},
	} {
		if got := descriptorRecentlyRementioned(tc.name, tc.text, keywords(tc.text)); got != tc.want {
			t.Errorf("%q in %q: %v", tc.name, tc.text, got)
		}
	}
	if !descriptorRecentlyRementioned("Old Man", "", keywords("an old man")) || descriptorRecentlyRementioned("Old Man", "", nil) {
		t.Error("keywords alone")
	}
	if got := extractCharacterDescriptorKeywords("The red RED go 검은 a 칼 soldier, of(검은)"); !slices.Equal(got, []string{"red", "검은", "soldier"}) {
		t.Errorf("%q", got)
	}
}

func TestCharacterRecentText(t *testing.T) {
	srv, _ := charactersServer(charactersOf())
	silent := charactersOf()
	silent.broken["turns"], silent.broken["texts"] = errBroken, errBroken
	silentServer, _ := charactersServer(silent)
	for _, tc := range []struct {
		srv  *Server
		sid  string
		turn int
	}{{&Server{}, "s1", 5}, {srv, "", 5}, {silentServer, "s1", 0}} {
		if text, words, err := tc.srv.characterRecentMentionSignal(context.Background(), tc.sid, tc.turn); text != "" || words == nil || len(words) > 0 || err != nil {
			t.Errorf("%q %v %v", text, words, err)
		}
	}
	logs := []store.ChatLog{{ID: 1, TurnIndex: 7, Content: "seven"}, {ID: 2, TurnIndex: 8, Content: " eight "}, {ID: 4, TurnIndex: 10, Content: "ten b"}, {ID: 3, TurnIndex: 10, Content: "ten a"}, {ID: 5, TurnIndex: 9, Content: " "}}
	if text, words := characterRecentMentionSignalFromLogs(logs, 10); text != "ten b ten a eight" || len(words) != 2 {
		t.Errorf("%q %v", text, words)
	}
	many := []store.ChatLog{}
	for i := range 9 {
		many = append(many, store.ChatLog{ID: int64(i), TurnIndex: 1, Content: fmt.Sprint(i)})
	}
	if text, _ := characterRecentMentionSignalFromLogs(many, 1); text != "8 7 6 5 4 3 2 1" {
		t.Errorf("%q", text)
	}
	if text, words := characterRecentMentionSignalFromLogs(many, 0); text != "" || words == nil {
		t.Errorf("%q", text)
	}
	st := charactersOf()
	st.chatLogs = logs
	srv.Store = st
	if turn := srv.characterReferenceTurn(context.Background(), "s1", []store.CharacterState{{TurnIndex: 12}, {TurnIndex: 3}}); turn != 12 {
		t.Errorf("turn %d", turn)
	}
	if turn := srv.characterReferenceTurn(context.Background(), "s1", []store.CharacterState{{TurnIndex: 3}}); turn != 10 {
		t.Errorf("turn %d", turn)
	}
	// Only the last three turns are read.
	read := &readFrom{Store: st}
	srv.Store = read
	for turn, want := range map[int]int{10: 8, 2: 0, 1: 0} {
		if _, _, err := srv.characterRecentMentionSignal(context.Background(), "s1", turn); err != nil || read.from != want {
			t.Errorf("turn %d is read from %d, %v", turn, read.from, err)
		}
	}
	srv.Store = st
	st.broken["turns"] = errBroken
	if turn := srv.characterReferenceTurn(context.Background(), "s1", []store.CharacterState{{TurnIndex: 3}}); turn != 3 {
		t.Errorf("turn %d", turn)
	}
}

type readFrom struct {
	store.Store
	from int
}

func (r *readFrom) ListChatLogs(ctx context.Context, sid string, from, to int) ([]store.ChatLog, error) {
	r.from = from
	return r.Store.ListChatLogs(ctx, sid, from, to)
}

func TestLatestCharacterStates(t *testing.T) {
	// Of two that are equally new, the first counts.
	if got := latestCharacterStatesByName([]store.CharacterState{{ID: 5, CharacterName: "A", StatusJSON: "first"}, {ID: 5, CharacterName: "A", StatusJSON: "second"}, {ID: 4, CharacterName: "A"}}); got[0].StatusJSON != "first" {
		t.Errorf("%v", got)
	}
	got := latestCharacterStatesByName([]store.CharacterState{{ID: 1, CharacterName: "B", TurnIndex: 2}, {ID: 2, CharacterName: " "}, {ID: 5, CharacterName: "A", TurnIndex: 1}, {ID: 4, CharacterName: "A", TurnIndex: 1}, {ID: 9, CharacterName: "B", TurnIndex: 1}, {ID: 6, CharacterName: "A", TurnIndex: 1}, {ID: 3, CharacterName: "B", TurnIndex: 3}})
	if len(got) != 2 || got[0].ID != 6 || got[1].ID != 3 {
		t.Errorf("%v", got)
	}
}

func TestCharacterFreshness(t *testing.T) {
	event := func(kinds ...string) (out []store.CharacterEvent) {
		for _, kind := range kinds {
			out = append(out, store.CharacterEvent{EventType: kind})
		}
		return out
	}
	const idle = "transient_descriptor_not_rementioned"
	for _, tc := range []struct {
		name       string
		last, now  int
		looks      string
		events     []store.CharacterEvent
		text, want string
	}{
		{"Hooded Man", 5, 8, "", nil, "", "3 true " + idle + " transient_descriptor [] 0 true " + idle + " false"},
		{"Hooded Man", 5, 7, "", nil, "", "2 false <nil> transient_descriptor [] 0 false <nil> false"},
		{"Hooded Man", 5, 8, "", nil, "a Hooded  man", "3 false <nil> major_recurring [recent_remention] 0 true low_anchor_freshness_gap true"},
		{"Hooded Man", 5, 8, "{}", nil, "", "3 false <nil> major_recurring [appearance] 0 false <nil> true"},
		{"Mina", 5, 8, "", nil, "", "3 false <nil> lightweight_named [] 0 true low_anchor_freshness_gap false"},
		{"Mina", 5, 7, "", nil, "", "2 false <nil> lightweight_named [] 0 false <nil> false"},
		{"Mina", 5, 0, "", nil, "", "<nil> false <nil> lightweight_named [] 0 false <nil> false"},
		{"Mina", 0, 9, "", nil, "", "<nil> false <nil> lightweight_named [] 0 false <nil> false"},
		{"Mina", 9, 5, "", nil, "", "0 false <nil> lightweight_named [] 0 false <nil> false"},
		{"Mina", 1, 9, "", event("other"), "", "8 false <nil> lightweight_named [] 1 true low_anchor_freshness_gap false"},
		{"Mina", 1, 9, "", event("relationship_shift"), "", "8 false <nil> major_recurring [event_anchor] 1 false <nil> true"},
		{"Mina", 1, 9, "", event("other", " personality_change "), "", "8 false <nil> major_recurring [event_anchor recent_event_history] 2 false <nil> true"},
		{"Mina", 1, 9, "", event("a", "b", "c", "d"), "", "8 false <nil> major_recurring [recent_event_history] 3 true low_anchor_freshness_gap false"},
	} {
		got := characterStaleSnapshot(store.CharacterState{CharacterName: tc.name, TurnIndex: tc.last, AppearanceJSON: tc.looks}, tc.events, tc.now, tc.text, nil)
		guard := got["stale_guard"].(map[string]any)
		if text := fmt.Sprint(got["freshness_turn_gap"], " ", got["is_stale"], " ", got["stale_reason"], " ", got["admission_class"], " ", got["admission_basis"], " ", got["recent_event_count"], " ", guard["active"], " ", guard["reason"], " ", guard["allow_weak_input_carry_forward"]); text != tc.want {
			t.Errorf("%s %d at %d %d events %q\n got %s\nwant %s", tc.name, tc.last, tc.now, len(tc.events), tc.text, text, tc.want)
		}
	}
	// A word counts from three letters, a Korean one from two.
	if got := extractCharacterRecentKeywords("ab abc 가 가나 힣힣 a가"); !reflect.DeepEqual(got, map[string]struct{}{"abc": {}, "가나": {}, "힣힣": {}, "a가": {}}) {
		t.Errorf("%v", got)
	}
}

func TestCharacterIsFound(t *testing.T) {
	st := charactersOf("Mina")
	st.characterState = &store.CharacterState{ID: 7, CharacterName: "Mina"}
	_, call := charactersServer(st)
	if code, answer := call("GET", "s1/Mina", ""); code != 200 || answer["found"] != true || answer["character_name"] != "Mina" || answer["character"] == nil {
		t.Errorf("%d %v", code, answer)
	}
	st.broken["state"] = store.ErrNotEnabled
	if code, answer := call("GET", "s1/Mina", ""); code != 200 || answer["found"] != false || answer["character"] != nil {
		t.Errorf("%d %v", code, answer)
	}
}

func TestCharacterEventsPages(t *testing.T) {
	st := charactersOf("Mina")
	for i := range 35 {
		st.characterEvents = append(st.characterEvents, store.CharacterEvent{ID: int64(i), CharacterName: "Mina"})
	}
	_, call := charactersServer(st)
	for query, want := range map[string]string{"": "30 30 0", "?limit=5&offset=33": "2 5 33", "?limit=0&offset=-1": "30 30 0", "?limit=x&offset=x": "30 30 0", "?limit=9223372036854775807&offset=1": "34 9223372036854775807 1", "?offset=99": "0 30 99"} {
		code, answer := call("GET", "s1/Mina/events"+query, "")
		page, isList := answer["events"].([]any)
		if got := fmt.Sprintf("%d %.0f %.0f", len(page), answer["limit"], answer["offset"]); code != 200 || !isList || answer["total"] != 35.0 || !strings.HasPrefix(got, want[:3]) || (len(want) < 12 && got != want) {
			t.Errorf("%s: %d %s", query, code, got)
		}
	}
	st.characterEvents = nil
	if _, answer := call("GET", "s1/Mina/events", ""); answer["events"] == nil {
		t.Error("no events are null")
	}
}

func TestCharacterEdits(t *testing.T) {
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	old := store.CharacterState{ID: 7, ChatSessionID: "s1", CharacterName: "Mina", TurnIndex: 4, AppearanceJSON: `{"hair":"red"}`, StatusJSON: `{"mood":"calm"}`, SpeechStyleJSON: `{"default_tone":"dry"}`, CreatedAt: created}
	edit := func(path, body string) (int, fields, brokenCharacters) {
		st := charactersOf("Mina")
		now := old
		st.characterState = &now
		_, call := charactersServer(st)
		code, answer := call("PATCH", "s1/Mina"+path, body)
		return code, answer, st
	}
	for _, tc := range []struct{ path, body, want string }{
		{"", "{", "invalid JSON body"}, {"", "[]", "invalid JSON body"}, {"", "null", "no supported character fields to update"}, {"", `{"name": "X"}`, "no supported character fields to update"},
		{"", `{"status": "calm"}`, "status_json must contain valid JSON"}, {"", `{"turn_index": -1}`, "turn_index must be a non-negative integer"}, {"", `{"turn_index": 1.5}`, "turn_index must be a non-negative integer"}, {"", `{"turn_index": "3"}`, "turn_index must be a non-negative integer"},
		{"/speech", `{"status": {}, "turn_index": 5}`, "no supported character fields to update"}, {"/speech", `{"speech_style": "dry"}`, "speech_style_json must contain valid JSON"},
		{"/speech", `{"speech_style": "\"dry\""}`, "speech_style_json must be a JSON object"}, {"/speech", `{"speech_style": ["dry"]}`, "speech_style_json must be a JSON object"}, {"/speech", `{"speech_style": 5}`, "speech_style_json must be a JSON object"},
	} {
		if code, answer, st := edit(tc.path, tc.body); code != 400 || answer["error"] != tc.want || len(st.savedCharacterStates) > 0 {
			t.Errorf("%s %s: %d %v", tc.path, tc.body, code, answer)
		}
	}
	// The exact name of a field counts more than the short one, every time.
	for range 20 {
		code, answer, st := edit("", `{"appearance": {"hair": "blue"}, "appearance_json": {"hair": "green"}, "personality": "{\"kind\": true}", "status_json": null, "relationships": {"X": "friend"}, "speech_style": {"a": 1}, "turn_index": 9}`)
		if code != 200 || jsonText(t, answer["updated_fields"]) != `["appearance_json","personality_json","status_json","relationships_json","speech_style_json","turn_index"]` {
			t.Fatalf("%d %v", code, answer)
		}
		got := st.savedCharacterStates[0]
		if got.AppearanceJSON != `{"hair":"green"}` || got.PersonalityJSON != `{"kind":true}` || got.StatusJSON != "" || got.RelationshipsJSON != `{"X":"friend"}` || got.SpeechStyleJSON != `{"a":1}` || got.TurnIndex != 9 || !got.CreatedAt.Equal(created) || got.UpdatedAt.IsZero() || got.ID != 7 {
			t.Fatalf("%+v", got)
		}
		if answer["event_written"] != true {
			t.Fatalf("%v", answer["event_written"])
		}
		event := st.savedCharacterEvents[0]
		if event.EventType != "manual_patch" || event.TurnIndex != 9 || event.CharacterName != "Mina" || !strings.Contains(event.DetailsJSON, `"updated_fields":["appearance_json",`) {
			t.Fatalf("%+v", event)
		}
	}
	if code, _, st := edit("", `{"turn_index": 0}`); code != 200 || st.savedCharacterStates[0].TurnIndex != 0 {
		t.Errorf("%d %+v", code, st.savedCharacterStates)
	}
	old.CreatedAt = time.Time{}
	if code, _, st := edit("/speech", `{"speech_style": {"default_tone": "warm"}}`); code != 200 || st.savedCharacterStates[0].SpeechStyleJSON != `{"default_tone":"warm"}` || st.savedCharacterEvents[0].EventType != "speech_style_patch" || st.savedCharacterStates[0].CreatedAt.IsZero() {
		t.Errorf("%d %+v", code, st.savedCharacterStates)
	}
	// What was compiled from the story stays; only the tone of the user changes.
	old.SpeechStyleJSON = `{"manual_overrides":{"default_tone":"dry","speech_notes":"n"},"principles":[1]}`
	for body, want := range map[string]string{`{"speech_style": {"default_tone": " warm ", "honorific_style": 3, "x": 1}}`: `{"manual_overrides":{"default_tone":"warm","honorific_style":"3"},"principles":[1]}`, `{"speech_style": null}`: `{"manual_overrides":{},"principles":[1]}`} {
		if code, _, st := edit("/speech", body); code != 200 || st.savedCharacterStates[0].SpeechStyleJSON != want {
			t.Errorf("%s: %d %+v", body, code, st.savedCharacterStates)
		}
	}
	if got := preserveTypedVoiceProjectionManualOverrides(old.SpeechStyleJSON, map[string]any{"status_json": "{}"}); len(got) != 1 {
		t.Errorf("%v", got)
	}
	// The edit counts even if its event is lost.
	st := charactersOf("Mina")
	st.characterState = &old
	st.broken["save event"] = errBroken
	_, call := charactersServer(st)
	var said strings.Builder
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&said, nil)))
	defer slog.SetDefault(logger)
	if code, answer := call("PATCH", "s1/Mina", `{"status": {}}`); code != 200 || len(st.savedCharacterStates) != 1 || answer["event_written"] != false || !strings.Contains(said.String(), "disk full") {
		t.Errorf("%d %v %s", code, answer, said.String())
	}
	delete(st.broken, "save event")
	said.Reset()
	if call("PATCH", "s1/Mina", `{"status": {}}`); strings.Contains(said.String(), "event of a character edit") {
		t.Errorf("%s", said.String())
	}
}

func TestCharacterDeleteTellsOfItsAudit(t *testing.T) {
	for _, lost := range []bool{false, true} {
		st := charactersOf("Mina")
		st.characterState = &store.CharacterState{ID: 7, ChatSessionID: "s1", CharacterName: "Mina", StatusJSON: `{"mood":"calm"}`}
		st.characterEvents = []store.CharacterEvent{{ChatSessionID: "s1", CharacterName: "Mina"}}
		if lost {
			st.broken["audit"] = errBroken
		}
		_, call := charactersServer(st)
		code, answer := call("DELETE", "s1/Mina", "")
		if code != 200 || answer["audit_written"] != !lost || answer["character_events_deleted"] != 1.0 || answer["target_id"] != 7.0 || st.deletedCharacterName != "Mina" {
			t.Errorf("%d %v", code, answer)
		}
		if !lost && (len(st.auditLogs) != 1 || !strings.Contains(st.auditLogs[0].DetailsJSON, `"status_json":"{\"mood\":\"calm\"}"`)) {
			t.Errorf("%+v", st.auditLogs)
		}
	}
	if (&Server{}).saveAuditLogBestEffort(context.Background(), &store.AuditLog{}) {
		t.Error("written nowhere")
	}
}

func TestCharacterIdentityMergeTellsEachResult(t *testing.T) {
	for body, want := range map[string]string{"{": "bad_request", `{"target_entity_id": " ", "source_entity_ids": ["a"]}`: "missing_param", `{"target_entity_id": "id-mina", "source_entity_ids": [" "]}`: "missing_param",
		`{"target_entity_id": "ghost", "source_entity_ids": ["id-min"]}`: "invalid"} {
		for _, path := range []string{"", "/preview", "/unmerge"} {
			_, call := charactersServer(charactersOf("Mina", "Min"))
			if code, answer := call("POST", "s1/identity-merge"+path, body); code != 400 || !strings.HasSuffix(fmt.Sprint(answer["code"]), want) {
				t.Errorf("%s %s: %d %v", path, body, code, answer)
			}
		}
	}
	const body = `{"target_entity_id": "id-mina", "source_entity_ids": ["id-min", "id-mi", "ghost", "id-lost", "id-moved", "id-full", "id-same", "id-blank"]}`
	st := charactersOf("Mina", "Min", "Mi", "Lost", "Moved", "Full", "Same", "Blank", "Tower")
	st.identities[8].EntityKind = "place"
	st.links = []store.EntityIdentityLink{linkOf("id-mi", "id-min"), linkOf("id-moved", "id-tower"), linkOf("id-same", "id-mina")}
	st.broken["root id-lost"], st.broken["root id-blank"] = errBroken, errNoRoot
	st.linkErrors = map[string]error{"id-full": errBroken}
	_, call := charactersServer(st)
	code, preview := call("POST", "s1/identity-merge/preview", body)
	told := []string{}
	for _, item := range sliceMapFromAny(preview["source_results"]) {
		told = append(told, strings.TrimSpace(fmt.Sprintln(item["source_entity_id"], item["status"], item["resolved_entity_id"], item["detail"])))
	}
	if want := []string{"id-min ready id-min <nil>", "id-mi ready id-min <nil>", `ghost unavailable <nil> source entity "ghost" is not an active character in this session`, "id-lost unavailable <nil> disk full",
		`id-moved unavailable <nil> resolved source entity "id-tower" is not an active character in this session`, "id-full ready id-full <nil>", "id-same ready id-mina <nil>", "id-blank ready id-blank <nil>"}; code != 200 || !slices.Equal(told, want) {
		t.Errorf("%d %q", code, told)
	}
	if len(sliceFromAny(preview["sources"])) != 7 || len(st.links) != 3 {
		t.Errorf("%v %v", preview["sources"], st.links)
	}
	code, merged := call("POST", "s1/identity-merge", body)
	told = nil
	for _, item := range sliceMapFromAny(merged["results"]) {
		told = append(told, fmt.Sprint(item["source_entity_id"], " ", item["status"]))
	}
	if want := []string{"id-min linked", "id-mi linked", "ghost failed", "id-lost failed", "id-moved failed", "id-full failed", "id-same already_merged", "id-blank linked"}; code != 200 || !slices.Equal(told, want) || merged["linked_count"] != 3.0 {
		t.Errorf("%d %q %v", code, told, merged["linked_count"])
	}
	if saved := st.links[3]; saved.SourceEntityID != "id-min" || saved.TargetEntityID != "id-mina" || saved.LinkState != "reviewed" || saved.LinkID == "" || saved.CreatedAt.IsZero() || !strings.Contains(saved.EvidenceJSON, `"operator_explicit":true`) {
		t.Errorf("%+v", saved)
	}
	if st.auditLogs[0].Summary != "linked 3 character identities to Mina" {
		t.Errorf("%+v", st.auditLogs[0])
	}
	st.links = append(st.links, linkOf("id-full", "id-mina"))
	code, parted := call("POST", "s1/identity-merge/unmerge", `{"target_entity_id": "id-mina", "source_entity_ids": ["id-min", "id-lost", "id-full"]}`)
	told = nil
	for _, item := range sliceMapFromAny(parted["results"]) {
		told = append(told, fmt.Sprint(item["source_entity_id"], " ", item["status"]))
	}
	if want := []string{"id-min unlinked", "id-lost not_linked", "id-full failed"}; code != 200 || !slices.Equal(told, want) || parted["unlinked_count"] != 1.0 || st.links[3].LinkState != "revoked" {
		t.Errorf("%d %q %v", code, told, st.links)
	}
	if code, answer := call("POST", "s1/identity-merge/unmerge", `{"target_entity_id": "id-mina", "source_entity_ids": ["ghost"]}`); code != 400 || answer["error"] != "source entity is not an active character in this session" {
		t.Errorf("%d %v", code, answer)
	}
	st.broken["root id-mina"] = errBroken
	if code, answer := call("POST", "s1/identity-merge", body); code != 400 || answer["error"] != "disk full" {
		t.Errorf("%d %v", code, answer)
	}
	st.broken["identities"] = errBroken
	for _, path := range []string{"", "/preview", "/unmerge"} {
		if code, answer := call("POST", "s1/identity-merge"+path, body); code != 400 || answer["error"] != "disk full" {
			t.Errorf("%d %v", code, answer)
		}
	}
}

// readOnlyIdentities can be read, but not linked.
type readOnlyIdentities struct {
	store.Store
	store.EntityIdentityCatalogReader
}

func TestCharacterIdentitiesThatCannotBeLinked(t *testing.T) {
	st := charactersOf("Mina", "Min")
	_, call := charactersServer(readOnlyIdentities{st, st})
	const body = `{"target_entity_id": "id-mina", "source_entity_ids": ["id-min"]}`
	for _, path := range []string{"", "/unmerge"} {
		if code, answer := call("POST", "s1/identity-merge"+path, body); code != 409 || answer["error"] != "entity identity links are not writable" {
			t.Errorf("%d %v", code, answer)
		}
	}
	code, answer := call("POST", "s1/identity-merge/preview", body)
	if impact := mapFromAny(mapFromAny(answer["impacts"])["subjective_memories"]); code != 200 || impact["status"] != "unavailable" || impact["detail"] != "subjective memory reader is not enabled" {
		t.Errorf("%d %v", code, impact)
	}
	srv, call := charactersServer(struct{ store.Store }{st})
	if code, _ = call("POST", "s1/identity-merge/preview", body); code != 400 {
		t.Errorf("%d", code)
	}
	if got := srv.characterIdentityRoot(context.Background(), "s1", " x "); got != "x" {
		t.Errorf("%q", got)
	}
}

func TestCharacterMergeImpacts(t *testing.T) {
	st := charactersOf("Mina", "Min", "Other")
	st.surfaces = append(st.surfaces, store.EntityIdentitySurface{ChatSessionID: "s1", StableEntityID: "id-min", SurfaceText: "The Girl"})
	st.characterStates[1].CharacterName = "the girl"
	st.characterEvents = []store.CharacterEvent{{CharacterName: "MIN"}, {CharacterName: "Other"}}
	for _, predicate := range []string{"knows", "Equipped", "possesses", "owns", "wears", "장착함", "소유", "착용"} {
		st.kgTriples = append(st.kgTriples, store.KGTriple{Subject: "x", Object: "Mina", Predicate: predicate}, store.KGTriple{Subject: "Other", Object: "x", Predicate: predicate})
	}
	st.subjective = []store.ProtagonistEntityMemory{{SourceChatSessionID: "s1", OwnerEntityName: "Mina"}, {SourceChatSessionID: "s1", SourceCharacterName: "min"}, {SourceChatSessionID: "s1", OwnerEntityKey: "id-min"}, {SourceChatSessionID: "s1", OwnerEntityKey: "id-other"}}
	_, call := charactersServer(st)
	ask := func() string {
		_, answer := call("POST", "s1/identity-merge/preview", `{"target_entity_id": "id-mina", "source_entity_ids": ["id-min"]}`)
		return jsonText(t, answer["impacts"])
	}
	ready := func(name string, n int) string { return fmt.Sprintf(`%q:{"count":%d,"status":"ready"}`, name, n) }
	want := "{" + strings.Join([]string{ready("alias_surfaces", 3), ready("character_events", 1), ready("character_states", 2), ready("items_equipment", 7), ready("relationship_knowledge", 8), ready("subjective_memories", 3)}, ",") + "}"
	if got := ask(); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	st.broken["states"], st.broken["events"], st.broken["memories"], st.kgErr = errBroken, errBroken, errBroken, errBroken
	if got := ask(); strings.Count(got, `{"count":0,"detail":"disk full","status":"unavailable"}`) != 5 {
		t.Errorf("%s", got)
	}
}

func TestCharacterCanonicalNames(t *testing.T) {
	st := charactersOf("Mina", "Min", "Two", "A", "B", "Ghost", "Gone")
	st.identities = st.identities[:6]
	st.identities[5].CanonicalLabel = " " // a label that is lost
	other := linkOf("id-a", "id-mina")
	other.ChatSessionID = "s2"
	st.links = []store.EntityIdentityLink{linkOf("id-min", "id-mina"), linkOf("id-two", "id-mina"), linkOf("id-two", "id-min"), linkOf("id-a", "id-b"), linkOf("id-b", "id-a"), linkOf("id-gone", "id-mina"), linkOf("id-mina", "id-gone"), other}
	st.surfaces = append(st.surfaces, store.EntityIdentitySurface{ChatSessionID: "s1", StableEntityID: "id-min", SurfaceText: "girl"}, store.EntityIdentitySurface{ChatSessionID: "s1", StableEntityID: "id-mina", SurfaceText: "Girl"},
		store.EntityIdentitySurface{ChatSessionID: "s1", StableEntityID: "id-mina", SurfaceText: " "}, store.EntityIdentitySurface{ChatSessionID: "s2", StableEntityID: "id-mina", SurfaceText: "far"})
	srv, _ := charactersServer(st)
	ctx := context.Background()
	catalog := characterIdentityCatalog{Identities: map[string]store.EntityIdentity{}, Surfaces: st.surfaces, Links: st.links}
	for _, identity := range st.identities {
		catalog.Identities[identity.StableEntityID] = identity
	}
	want := map[string]string{"mina": "Mina", "min": "Mina", "girl": "Mina"}
	for range 20 {
		if got := srv.characterCanonicalSurfaceMapForRead(ctx, " s1 ", catalog); !reflect.DeepEqual(got, want) {
			t.Fatalf("%v", got)
		}
	}
	if got := srv.characterCanonicalSurfaceMapForRead(ctx, "s1"); !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
	// Links of another session, of another kind or not reviewed name nobody.
	for name, change := range map[string]func(*store.EntityIdentityLink){"session": func(l *store.EntityIdentityLink) { l.ChatSessionID = "s2" }, "kind": func(l *store.EntityIdentityLink) { l.LinkKind = "x" }, "state": func(l *store.EntityIdentityLink) { l.LinkState = "x" }} {
		link := linkOf("id-min", "id-mina")
		change(&link)
		catalog := characterIdentityCatalog{Identities: map[string]store.EntityIdentity{}, Links: []store.EntityIdentityLink{link}}
		for _, identity := range st.identities[:2] {
			catalog.Identities[identity.StableEntityID] = identity
		}
		if got := srv.characterCanonicalSurfaceMapForRead(ctx, "s1", catalog); got["min"] != "Min" || got["mina"] != "Mina" {
			t.Errorf("%s: %v", name, got)
		}
	}
	strangers := characterIdentityCatalog{Identities: map[string]store.EntityIdentity{"x": {ChatSessionID: "s2", EntityKind: "character", CanonicalLabel: "X"}, "y": {ChatSessionID: "s1", EntityKind: "place", CanonicalLabel: "Y"}, "": {EntityKind: "character", CanonicalLabel: "Z"}}}
	for _, sid := range []string{"s1", ""} {
		if got := srv.characterCanonicalSurfaceMapForRead(ctx, sid, strangers); len(got) > 0 {
			t.Errorf("%q: %v", sid, got)
		}
	}
	triples := []store.KGTriple{{Subject: "Min", Object: "GIRL"}, {Subject: "two", Object: "Min", ChatSessionID: "s2"}}
	if got := srv.canonicalizeCharacterKGTriplesForRead(ctx, "s1", triples); got[0].Subject != "Mina" || got[0].Object != "Mina" || !reflect.DeepEqual(got[1], triples[1]) || triples[0].Subject != "Min" {
		t.Errorf("%v %v", got, triples)
	}
	st.broken["identities"] = errBroken
	for _, got := range []map[string]string{srv.characterCanonicalSurfaceMapForRead(ctx, "s1"), srv.characterCanonicalSurfaceMapForRead(ctx, " "), (&Server{}).characterCanonicalSurfaceMapForRead(ctx, "s1")} {
		if got == nil || len(got) > 0 {
			t.Errorf("%v", got)
		}
	}
}

func TestCharacterProjectionNamesItsOwner(t *testing.T) {
	for raw, want := range map[string]string{" ": " ", "text": "text", `{"contract_version": "v2"}`: `{"contract_version": "v2"}`, `{"contract_version": "v1", "a": 1}`: `{"a":1,"contract_version":"v1","subject_entity_id":"id","subject_label":"Mina"}`} {
		if got := canonicalCharacterTypedProjectionForRead(raw, "v1", " id ", " Mina "); got != want {
			t.Errorf("%s: %s", raw, got)
		}
	}
	if got := canonicalCharacterTypedProjectionForRead(`{"contract_version": "v1"}`, "v1", "id", " "); got != `{"contract_version": "v1"}` {
		t.Errorf("%s", got)
	}
}

func TestCharacterRelationshipLanes(t *testing.T) {
	lane := func(raw string) map[string]any {
		return buildCharacterRelationshipLane(store.CharacterState{RelationshipsJSON: raw})
	}
	told := func(lane map[string]any) string {
		targets := []string{}
		for _, item := range mapAnySlice(lane["items"]) {
			targets = append(targets, fmt.Sprint(item["target"], "=", item["summary_text"]))
		}
		return fmt.Sprint(lane["status"], " ", lane["count"], " ", lane["primary_target"], " ", lane["summary_text"], " ", strings.Join(targets, "|"), " ", len(lane["other_relations"].([]any)))
	}
	for raw, want := range map[string]string{
		"":                    "empty 0 <nil> <nil>  0",
		"{}":                  "summary_only 0 <nil> {}  0",
		`"friends with all"`:  "summary_only 0 <nil> friends with all  0",
		"not JSON":            "summary_only 0 <nil> not JSON  0",
		"{broken":             "summary_only 0 <nil> {broken  0",
		`["a friend", null]`:  `summary_only 0 <nil> ["a friend",null]  0`,
		`{"B": "", " ": "x"}`: `summary_only 0 <nil> {" ":"x","B":""}  0`,
		`{"B": "rival", "User": {"summary": "close", "trust": "high"}, "A": {"target": "Ann", "trust": 5}}`:                                                           "ready 3 {{user}} close; trust: high {{user}}=close; trust: high|Ann=trust: 5|B=rival 2",
		`[{"name": "B", "note": "rival"}, {"title": "b", "note": "Rival"}, {"note": "nobody"}, {"target": "player", "state": "x"}, {"target": "user", "state": "y"}]`: "ready 3 {{user}} state: x {{user}}=state: x|{{user}}=state: y|B=rival 2",
		`{"a": 1, "b": 2, "c": 3, "d": 4, "e": 5, "f": 6, "g": 7}`:                                                                                                    "ready 7 a 1 a=1|b=2|c=3|d=4|e=5|f=6 5",
	} {
		if got := told(lane(raw)); got != want {
			t.Errorf("%s\n got %s\nwant %s", raw, got, want)
		}
	}
	first := mapAnySlice(lane(`[{"target": "B", "trust": "low", "bond": "weak", "tension": "high", "stance": "cold", "between": ["user", {"owner": "Player", "from": " ", "n": 1}]}]`)["items"])[0]
	if want := []string{"trust: low", "tension: high", "bond: weak"}; !reflect.DeepEqual(first["descriptor_bands"], want) || jsonText(t, first["state_snapshot"]) != `{"between":["{{user}}",{"from":" ","n":1,"owner":"{{user}}"}],"bond":"weak","stance":"cold","target":"B","tension":"high","trust":"low"}` {
		t.Errorf("%v", first)
	}
}

func TestCharacterDigests(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	item := store.CharacterState{ID: 1, CharacterName: "Mina", TurnIndex: 5, RelationshipsJSON: `"liked by all"`, StatusJSON: `{"mood":"calm","location":"gate","x":1}`,
		AppearanceJSON: `{"hair":"red","Rain Coat":"wet","inner feeling":"sad"}`, SpeechStyleJSON: `"dry"`}
	events := []store.CharacterEvent{{ID: 1, CharacterName: "Mina", TurnIndex: 1, EventType: "relationship_shift", DetailsJSON: `{"note":"met"}`}, {ID: 2, CharacterName: "Mina", TurnIndex: 5, EventType: "other", CreatedAt: at}, {ID: 3, CharacterName: "Mina", TurnIndex: 5, EventType: "other", DetailsJSON: `{"note":"later"}`, CreatedAt: at.Add(1)},
		{ID: 5, CharacterName: "Mina", TurnIndex: 2, EventType: "status_change"}, {ID: 4, CharacterName: "Mina", TurnIndex: 2, EventType: "appearance_change"}, {ID: 6, CharacterName: "Mina", TurnIndex: 2, EventType: "personality_change"}, {ID: 7, CharacterName: "Mina", TurnIndex: 1}, {ID: 8, CharacterName: "Mina", TurnIndex: 1}, {ID: 9, CharacterName: "Mina", TurnIndex: 1}, {ID: 10, CharacterName: "Else", TurnIndex: 9}}
	got := characterResponseItems([]store.CharacterState{item}, events, 7, "", nil)[0]
	digest := got["dynamic_continuity_digest"].(map[string]any)
	milestones := []string{}
	for _, raw := range digest["milestone_ledger"].([]any) {
		one := raw.(map[string]any)
		milestones = append(milestones, fmt.Sprint(one["turn_index"], " ", one["summary_text"]))
		if len(one) != 5 {
			t.Errorf("%v", one)
		}
	}
	if want := []string{"5 later", "2 personality_change", "2 appearance_change"}; !slices.Equal(milestones, want) {
		t.Errorf("%q", milestones)
	}
	if got := fmt.Sprint(digest["status"], digest["filled_axes"], digest["current_status_summary"], digest["relationship_summary_text"], digest["recent_change_summary"], digest["digest_budget"].(map[string]any)["milestones_used"], jsonText(t, digest["current_snapshot"])); got !=
		`ready[current_status relationship_surface latest_interaction_anchor]location: gate; mood: calmliked by alllater3{"appearance":{"Rain Coat":"wet"},"status":{"location":"gate","mood":"calm","x":1}}` {
		t.Errorf("%s", got)
	}
	sheet := got["stable_character_sheet"].(map[string]any)
	if got := jsonText(t, []any{sheet["status"], sheet["filled_axes"], sheet["appearance_observable"], sheet["appearance_non_observable"], sheet["appearance_snapshot_keys"], sheet["sparse_policy"].(map[string]any)["empty_axes"], sheet["speech_style"]}); got !=
		`["partial",["appearance","speech_style"],{"hair":"red"},{"inner feeling":"sad"},["Rain Coat"],["personality"],"dry"]` {
		t.Errorf("%s", got)
	}
	if got["latest_interaction_anchor"].(map[string]any)["created_at"] != "2026-01-02 03:04:05" || got["freshness_turn_gap"] != 2 || got["admission_class"] != "major_recurring" || got["created_at"] != nil {
		t.Errorf("%v", got)
	}
	empty := characterResponseItem(store.CharacterState{CharacterName: "Mina"}, characterStaleSnapshot(store.CharacterState{CharacterName: "Mina", TurnIndex: 9}, nil, 7, "", nil), nil, nil)
	digest = empty["dynamic_continuity_digest"].(map[string]any)
	if digest["status"] != "empty" || jsonText(t, digest["milestone_ledger"]) != "[]" || digest["recent_change_summary"] != nil || empty["latest_interaction_anchor"] != nil || empty["freshness_turn_gap"] != 0 || empty["status_json"] != nil {
		t.Errorf("%v", empty)
	}
	friend := characterResponseItem(store.CharacterState{RelationshipsJSON: `{"B":{"trust":"low"}}`}, map[string]any{}, nil, nil)["dynamic_continuity_digest"].(map[string]any)
	if got := jsonText(t, []any{friend["current_snapshot"], friend["relationship_descriptor_lane"]}); got != `[{"relationship_focus":{"descriptor_bands":["trust: low"],"summary_text":"trust: low","target":"B"}},[{"descriptor_bands":["trust: low"],"summary_text":"trust: low","target":"B"}]]` {
		t.Errorf("%s", got)
	}
	if ledger := characterMilestoneLedger([]store.CharacterEvent{{TurnIndex: 1, EventType: "x"}, {}, {TurnIndex: 1, EventType: "x"}}); len(ledger) != 1 {
		t.Errorf("the same milestone twice: %v", ledger)
	}
}

func TestCharacterValues(t *testing.T) {
	number := 5
	for name, tc := range map[string]struct {
		value any
		want  bool
	}{"nil": {nil, false}, "blank": {" ", false}, "text": {"a", true}, "no list": {[]any{}, false}, "list": {[]any{nil}, true}, "no map": {map[string]any{}, false}, "map": {map[string]any{"a": nil}, true}, "strings": {[]string{"a"}, true},
		"no strings": {[]string(nil), false}, "array": {[0]int{}, false}, "zero": {0, true}, "false": {false, true}, "pointer": {&number, true}} {
		if hasSurfaceValue(tc.value) != tc.want {
			t.Errorf("%s", name)
		}
	}
	for want, value := range map[string]any{"": nil, "a b": " a \n b ", "5": 5.0, "true": true, `{"a":"b c"}`: map[string]any{"a": "b  c"}, "가나": "가나다", `["x"]`: []string{"x"}} {
		limit := 20
		if want == "가나" {
			limit = 2
		}
		if got := cleanShadowText(value, limit); got != want {
			t.Errorf("%v: %q", value, got)
		}
	}
	for _, key := range []string{"target", "name", "character_name", "owner", "subject", "object", "from", "to"} {
		// Only a name is tidied up; the player is hidden everywhere.
		if got := projectRelationPayload(map[string]any{key: "Mina  Park", "x": "Mina  Park", "y": "Player"}); !reflect.DeepEqual(got, map[string]any{key: "Mina Park", "x": "Mina  Park", "y": "{{user}}"}) {
			t.Errorf("%s: %v", key, got)
		}
	}
	for _, key := range []string{"last Thought", "emotions", "feeling", "Internal state"} {
		if seen, hidden := splitObservableAppearancePayload(map[string]any{key: "a", "hair": "b"}); !reflect.DeepEqual(seen, map[string]any{"hair": "b"}) || !reflect.DeepEqual(hidden, map[string]any{key: "a"}) {
			t.Errorf("%s: %v %v", key, seen, hidden)
		}
	}
	if core, worn := splitAppearancePayload(map[string]any{"coat": "red"}); jsonText(t, []any{core, worn}) != `[{"coat":"red"},{"coat":"red"}]` {
		t.Errorf("%v %v", core, worn)
	}
	if seen, hidden := splitObservableAppearancePayload("tall"); seen != "tall" || hidden == nil {
		t.Errorf("%v %v", seen, hidden)
	}
	if got := preferredSummaryText(map[string]any{"a": "1", "note": "2", "c": " ", "d": "4", "e": "5"}, 50, "a", "c", "note", "d", "e"); got != "a: 1; 2; d: 4" {
		t.Errorf("%q", got)
	}
	if firstNonEmptyString([]string{" ", " a ", "b"}) != "a" || firstNonEmptyString(nil) != "" {
		t.Error("first text")
	}
	if got := mapAnySlice([]any{map[string]any{"a": 1}, 5}); len(got) != 1 || mapAnySlice("x") == nil {
		t.Errorf("%v", got)
	}
	if got := recentCharacterEvents([]store.CharacterEvent{{ID: 1}, {ID: 3}, {ID: 2}}, "", 2); len(got) != 2 || got[0].ID != 3 || got[1].ID != 2 {
		t.Errorf("%v", got)
	}
}

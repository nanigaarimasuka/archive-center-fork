package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

// statusStore can fail at every read and write.
type statusStore struct {
	statusSchemaHTTPStore
	broken map[string]error
	asked  []string
	// nothing answers lists with nil.
	nothing bool
}

func (f *statusStore) ask(name string, about ...any) error {
	f.asked = append(f.asked, strings.TrimSpace(name+" "+strings.Join(strings.Fields(fmt.Sprintf(strings.Repeat("%v|", len(about)), about...)), "")))
	return f.broken[name]
}

func (f *statusStore) ListStatusSchemaProposals(ctx context.Context, sid, state string, limit int) ([]store.StatusSchemaProposal, error) {
	if err := f.ask("proposals", sid, state, limit); err != nil || f.nothing {
		return nil, err
	}
	return f.statusSchemaHTTPStore.ListStatusSchemaProposals(ctx, sid, state, limit)
}

func (f *statusStore) GetStatusSchemaProposal(ctx context.Context, id int64) (store.StatusSchemaProposal, error) {
	if err := f.ask("proposal", id); err != nil {
		return store.StatusSchemaProposal{}, err
	}
	return f.statusSchemaHTTPStore.GetStatusSchemaProposal(ctx, id)
}

func (f *statusStore) SaveStatusSchemaProposal(ctx context.Context, proposal store.StatusSchemaProposal) (store.StatusSchemaProposal, error) {
	if err := f.ask("save proposal"); err != nil {
		return store.StatusSchemaProposal{}, err
	}
	return f.statusSchemaHTTPStore.SaveStatusSchemaProposal(ctx, proposal)
}

func (f *statusStore) UpdateStatusSchemaProposalReview(ctx context.Context, id int64, state, note, reviewer string) error {
	if err := f.ask("review", id, state, note, reviewer); err != nil {
		return err
	}
	return f.statusSchemaHTTPStore.UpdateStatusSchemaProposalReview(ctx, id, state, note, reviewer)
}

func (f *statusStore) ListStatusSchemaDefinitions(ctx context.Context, sid, state string, limit int) ([]store.StatusSchemaDefinition, error) {
	if err := f.ask("definitions", sid, state, limit); err != nil || f.nothing {
		return nil, err
	}
	return f.statusSchemaHTTPStore.ListStatusSchemaDefinitions(ctx, sid, state, limit)
}

func (f *statusStore) SaveStatusSchemaDefinitions(ctx context.Context, definitions []store.StatusSchemaDefinition) ([]store.StatusSchemaDefinition, error) {
	if err := f.ask("save definitions"); err != nil {
		return nil, err
	}
	return f.statusSchemaHTTPStore.SaveStatusSchemaDefinitions(ctx, definitions)
}

func (f *statusStore) GetStatusSchemaDefinitionByKey(ctx context.Context, sid, key, scope string) (store.StatusSchemaDefinition, error) {
	if err := f.ask("definition", sid, key, scope); err != nil {
		return store.StatusSchemaDefinition{}, err
	}
	return f.statusSchemaHTTPStore.GetStatusSchemaDefinitionByKey(ctx, sid, key, scope)
}

func (f *statusStore) ListStatusCurrentValues(ctx context.Context, sid, scope, owner, key string, limit int) ([]store.StatusCurrentValue, error) {
	if err := f.ask("values", sid, scope, owner, key, limit); err != nil || f.nothing {
		return nil, err
	}
	return f.statusSchemaHTTPStore.ListStatusCurrentValues(ctx, sid, scope, owner, key, limit)
}

func (f *statusStore) SaveStatusCurrentValue(ctx context.Context, value store.StatusCurrentValue) (store.StatusCurrentValue, error) {
	if err := f.ask("save value"); err != nil {
		return store.StatusCurrentValue{}, err
	}
	return f.statusSchemaHTTPStore.SaveStatusCurrentValue(ctx, value)
}

func (f *statusStore) ListStatusChangeEvents(ctx context.Context, sid, scope, owner, key string, limit int) ([]store.StatusChangeEvent, error) {
	if err := f.ask("events", sid, scope, owner, key, limit); err != nil || f.nothing {
		return nil, err
	}
	return f.statusSchemaHTTPStore.ListStatusChangeEvents(ctx, sid, scope, owner, key, limit)
}

func (f *statusStore) SaveStatusChangeEvent(ctx context.Context, event store.StatusChangeEvent) (store.StatusChangeEvent, error) {
	if err := f.ask("save event"); err != nil {
		return store.StatusChangeEvent{}, err
	}
	return f.statusSchemaHTTPStore.SaveStatusChangeEvent(ctx, event)
}

func (f *statusStore) ListStatusEffects(ctx context.Context, sid, scope, owner, state string, limit int) ([]store.StatusEffect, error) {
	if err := f.ask("effects", sid, scope, owner, state, limit); err != nil || f.nothing {
		return nil, err
	}
	return f.statusSchemaHTTPStore.ListStatusEffects(ctx, sid, scope, owner, state, limit)
}

func (f *statusStore) SaveStatusEffect(ctx context.Context, effect store.StatusEffect) (store.StatusEffect, error) {
	if err := f.ask("save effect"); err != nil {
		return store.StatusEffect{}, err
	}
	return f.statusSchemaHTTPStore.SaveStatusEffect(ctx, effect)
}

func (f *statusStore) UpdateStatusEffectState(ctx context.Context, id int64, state, evidence string, turn int) error {
	if err := f.ask("effect state", id, state, evidence, turn); err != nil {
		return err
	}
	return f.statusSchemaHTTPStore.UpdateStatusEffectState(ctx, id, state, evidence, turn)
}

// bareStore has none of the status stores.
var bareStore store.Store = struct{ store.Store }{store.NewNoopStore()}

const statusBody = `"chat_session_id": " s1 ", "status_key": " hp ", "owner_scope": "Character", "owner_id": " mina ", "evidence_json": {"turn": 3}`

func statusDefinition(id int64, key, scope, kind, options string) store.StatusSchemaDefinition {
	return store.StatusSchemaDefinition{ID: id, ChatSessionID: "s1", StatusKey: key, Label: strings.ToUpper(key), OwnerScope: scope, ValueKind: kind, OptionsJSON: options, RegistryState: "active"}
}

func newStatusStore() *statusStore {
	return &statusStore{broken: map[string]error{}, statusSchemaHTTPStore: statusSchemaHTTPStore{
		proposals: []store.StatusSchemaProposal{{ID: 7, ChatSessionID: "s1", ProposalState: "approved", SchemaName: "core", RulesetLabel: "r1", SchemaJSON: `{"stats": [{"key": "hp", "scope": "character", "kind": "number"}]}`}},
		definitions: []store.StatusSchemaDefinition{
			statusDefinition(1, "hp", "character", "resource", ""),
			statusDefinition(2, "speed", "character", "derived", ""),
		},
		effects: []store.StatusEffect{{ID: 9, ChatSessionID: "s1", StatusKey: "hp", OwnerScope: "character", OwnerID: "mina", EffectState: "active"}},
	}}
}

func statusServer(st store.Store) (*Server, func(request, body string) (int, fields)) {
	srv := &Server{Cfg: config.Config{StoreMode: config.StoreModeMariaDBAuthority}, Store: st}
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)
	return srv, func(request, body string) (int, fields) {
		method, path, _ := strings.Cut(request, " ")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/status-schema/"+path, strings.NewReader(body)))
		answer := fields{}
		if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
			answer["not JSON"] = w.Body.String()
		}
		return w.Code, answer
	}
}

// refusal is the status, code and message of an answer that is no success.
func refusal(code int, answer fields) string {
	return strings.TrimSpace(strings.Join([]string{strconv.Itoa(code), stringFromMap(answer, "code"), stringFromMap(answer, "error")}, " "))
}

var statusWrites = []struct{ request, body, reads, saves, what string }{
	{"POST proposals", `{"chat_session_id": "s1", "schema_name": "core", "schema_json": {"a": 1}}`, "", "save proposal", "status schema proposal store"},
	{"PATCH proposals/7/review", `{"state": "rejected"}`, "", "review", "status schema proposal store"},
	{"POST registry/from-proposal/7", ``, "proposal", "save definitions", "status schema registry store"},
	{"POST values", `{` + statusBody + `, "value_json": 5}`, "definition", "save value", "status current value store"},
	{"POST events", `{` + statusBody + `, "event_kind": "clear"}`, "definition", "save event", "status lifecycle store"},
	{"POST effects", `{` + statusBody + `, "effect_kind": "buff", "start_clock_json": {"day": 1}, "duration_json": {"hours": 2}}`, "definition", "save effect", "status lifecycle store"},
	{"PATCH effects/9/state", `{"effect_state": "active"}`, "", "effect state", "status lifecycle store"},
}

func TestStatusWritesTellWhatWentWrong(t *testing.T) {
	for _, tc := range statusWrites {
		_, call := statusServer(bareStore)
		if code, answer := call(tc.request, tc.body); code != 503 || !strings.HasSuffix(refusal(code, answer), " store is not available") {
			t.Errorf("%s without the store: %s", tc.request, refusal(code, answer))
		}
		st := newStatusStore()
		_, call = statusServer(st)
		if code, answer := call(tc.request, tc.body); code != 200 && code != 201 || answer["status"] != "ok" {
			t.Errorf("%s: %d %v", tc.request, code, answer)
		}
		if tc.request != "POST registry/from-proposal/7" {
			if code, answer := call(tc.request, `{"chat`); refusal(code, answer) != "400 invalid_json unexpected EOF" {
				t.Errorf("%s with half a body: %s", tc.request, refusal(code, answer))
			}
		}
		st.broken[tc.saves] = store.ErrNotEnabled
		if code, answer := call(tc.request, tc.body); refusal(code, answer) != "503 store_unavailable "+tc.what+" is not enabled" {
			t.Errorf("%s not enabled: %s", tc.request, refusal(code, answer))
		}
		st.broken[tc.saves] = errBroken
		if code, answer := call(tc.request, tc.body); refusal(code, answer) != "500 store_error disk full" {
			t.Errorf("%s with a broken store: %s", tc.request, refusal(code, answer))
		}
		if tc.reads == "" {
			continue
		}
		st.broken = map[string]error{tc.reads: errBroken}
		st.asked = nil
		if code, answer := call(tc.request, tc.body); refusal(code, answer) != "500 store_error disk full" || len(st.asked) != 1 {
			t.Errorf("%s with an unreadable %s: %s %v", tc.request, tc.reads, refusal(code, answer), st.asked)
		}
		st.broken[tc.reads] = store.ErrNotEnabled
		if code, _ := call(tc.request, tc.body); code != 503 {
			t.Errorf("%s with %s not enabled: %d", tc.request, tc.reads, code)
		}
		st.broken[tc.reads] = store.ErrNotFound
		want := "400 status_schema_not_found active status schema definition not found"
		if tc.reads == "proposal" {
			want = "404 not_found status schema proposal not found"
		}
		if code, answer := call(tc.request, tc.body); refusal(code, answer) != want {
			t.Errorf("%s without %s: %s", tc.request, tc.reads, refusal(code, answer))
		}
	}
	_, query := statusServer(newStatusStore())
	if code, answer := query("POST query", `{"chat`); refusal(code, answer) != "400 invalid_json unexpected EOF" {
		t.Errorf("query with half a body: %s", refusal(code, answer))
	}
	for request, want := range map[string]string{"PATCH proposals/7/review": "status schema proposal", "PATCH effects/9/state": "status effect"} {
		st := newStatusStore()
		st.broken["review"], st.broken["effect state"] = store.ErrNotFound, store.ErrNotFound
		_, call := statusServer(st)
		if code, answer := call(request, `{"state": "rejected", "effect_state": "active"}`); refusal(code, answer) != "404 not_found "+want+" not found" {
			t.Errorf("%s of a missing row: %s", request, refusal(code, answer))
		}
	}
	// Each of a pair of stores is needed.
	for what, st := range map[string]store.Store{
		"status schema registry store": struct {
			store.Store
			store.StatusSchemaProposalStore
		}{bareStore, newStatusStore()},
		"status current value store status lifecycle store": struct {
			store.Store
			store.StatusSchemaRegistryStore
		}{bareStore, newStatusStore()},
	} {
		_, call := statusServer(st)
		requests := []string{"POST values", "POST events", "POST effects"}
		if strings.Contains(what, "registry") {
			requests = []string{"POST registry/from-proposal/7"}
		}
		for _, request := range requests {
			code, answer := call(request, `{}`)
			if name := strings.TrimSuffix(stringFromMap(answer, "error"), " is not available"); code != 503 || !strings.Contains(what, name) {
				t.Errorf("%s without %s: %s", request, what, refusal(code, answer))
			}
		}
	}
}

func TestStatusRequestsThatMakeNoSense(t *testing.T) {
	const (
		value  = `POST values {%s, "value_json": 5}`
		event  = `POST events {%s, "event_kind": "set", "new_value_json": 4}`
		effect = `POST effects {%s, "effect_kind": "buff", "start_clock_json": {"day": 1}, "duration_json": {"hours": 2}}`
	)
	eventKinds := "set, change, reaffirm, reversal, recovery, correction, reveal, resolve, uncertain, clear, event_observed, increase, decrease, effect_applied, effect_expired, effect_cleared"
	refused := map[string]string{
		`POST proposals {}`:                                                                                          "chat_session_id is required",
		`POST proposals {"chat_session_id": "s1"}`:                                                                   "schema_name is required",
		`POST proposals {"chat_session_id": "s1", "input_channel": "mail"}`:                                          "input_channel must be one of bootstrap, direct_json, portable_import",
		`POST proposals {"chat_session_id": "s1", "schema_name": "a"}`:                                               "schema_json is required",
		`POST proposals {"chat_session_id": "s1", "schema_name": "a", "schema_json": []}`:                            "schema_json must be a JSON object",
		`POST proposals {"chat_session_id": "s1", "schema_name": "a", "schema_json": {}, "provenance_json": 1}`:      "provenance_json must be a JSON object",
		`POST proposals {"chat_session_id": "s1", "schema_name": "a", "schema_json": {}, "input_channel": "import"}`: "provenance_json is required for portable_import",
		`PATCH proposals/x/review {}`:                                                                                "valid id is required",
		`PATCH proposals/0/review {}`:                                                                                "valid id is required",
		`PATCH proposals/7/review {}`:                                                                                "proposal_state must be one of approved, rejected, needs_revision",
		`PATCH proposals/7/review {"state": "pending"}`:                                                              "proposal_state must be one of approved, rejected, needs_revision",
		`PATCH proposals/7/review {"state": "later"}`:                                                                "proposal_state must be one of pending_review, approved, rejected, needs_revision",
		`POST registry/from-proposal/-1 {}`:                                                                          "valid id is required",
		`PATCH effects/x/state {}`:                                                                                   "valid id is required",
		`PATCH effects/9/state {"effect_state": "gone"}`:                                                             "effect_state must be one of pending, active, expired, cleared",
		`PATCH effects/9/state {"effect_state": "expired"}`:                                                          "cleared_evidence_json is required for expired or cleared effect_state",
		`PATCH effects/9/state {"effect_state": "cleared", "cleared_evidence_json": null}`:                           "cleared_evidence_json is required for expired or cleared effect_state",
		`GET proposals/%20 `:                                                                                         "chat_session_id is required",
		`GET registry/%20 `:                                                                                          "chat_session_id is required",
		`GET values/%20 `:                                                                                            "chat_session_id is required",
		`GET events/%20 `:                                                                                            "chat_session_id is required",
		`GET effects/%20 `:                                                                                           "chat_session_id is required",
		`GET projection/%20 `:                                                                                        "chat_session_id is required",
		`GET proposals/s1?state=odd `:                                                                                "proposal_state must be one of pending_review, approved, rejected, needs_revision",
		`GET registry/s1?registry_state=odd `:                                                                        "registry_state must be one of active, deprecated, disabled",
		`GET values/s1?owner_scope=odd `:                                                                             "owner_scope is invalid",
		`GET values/s1?status_key=a%20b `:                                                                            "status_key is invalid",
		`GET events/s1?owner_scope=odd `:                                                                             "owner_scope is invalid",
		`GET effects/s1?effect_state=odd `:                                                                           "effect_state must be one of pending, active, expired, cleared",
		`GET projection/s1?density=thick `:                                                                           "projection_density must be one of auto, full, light",
		`GET projection/s1?authority_mode=me `:                                                                       "authority_mode must be one of auto, archive_canonical, external_runtime",
		`POST query {}`:                                                                                              "chat_session_id is required",
		`POST query {"chat_session_id": "s1", "owner_scope": "odd"}`:                                                 "owner_scope is invalid",
		`POST query {"chat_session_id": "s1", "status_key": "a b"}`:                                                  "status_key is invalid",
		`POST query {"chat_session_id": "s1", "authority_mode": "me"}`:                                               "authority_mode must be one of auto, archive_canonical, external_runtime",
		`POST query {"chat_session_id": "s1", "projection_density": "thick"}`:                                        "projection_density must be one of auto, full, light",
		strings.Replace(value, "%s", statusBody, 1) + "#speed":                                                       "derived status values are projection-only and cannot be written directly",
		strings.Replace(event, "%s", statusBody, 1) + "#speed":                                                       "derived status events are projection-only",
		strings.Replace(effect, "%s", statusBody, 1) + "#speed":                                                      "derived status effects are projection-only",
	}
	for _, write := range []string{value, event, effect} {
		for part, want := range map[string]string{
			`" s1 "#" "`:        "chat_session_id is required",
			`" hp "#"h p"`:      "status_key is invalid",
			`" hp "#""`:         "status_key is invalid",
			`"Character"#"odd"`: "owner_scope is invalid",
			`" mina "#" "`:      "owner_id is required",
			`{"turn": 3}#null`:  "evidence_json is required",
		} {
			old, new, _ := strings.Cut(part, "#")
			refused[strings.Replace(write, "%s", strings.Replace(statusBody, old, new, 1), 1)] = want
		}
	}
	for part, want := range map[string]string{
		value + `# 5#null`:                                      "value_json is required",
		event + `#"set"#"explode"`:                              "event_kind must be one of " + eventKinds,
		event + `#4#null`:                                       "new_value_json is required for this event_kind",
		effect + `#"buff"#"curse"`:                              "effect_kind must be one of temporary_effect, buff, debuff, injury, cooldown",
		effect + `#"buff"#"buff", "effect_state": "odd"`:        "effect_state must be one of pending, active, expired, cleared",
		effect + `#{"day": 1}#[1]`:                              "start_clock_json must be a JSON object",
		effect + `#{"hours": 2}#2`:                              "duration_json must be a JSON object",
		effect + `#{"hours": 2}#null`:                           "duration_json or expires_at_clock_json is required",
		effect + `#{"hours": 2}#{}, "expires_at_clock_json": 2`: "expires_at_clock_json must be a JSON object",
	} {
		parts := strings.Split(part, "#")
		refused[strings.Replace(strings.Replace(parts[0], parts[1], parts[2], 1), "%s", statusBody, 1)] = want
	}
	for request, want := range refused {
		st := newStatusStore()
		_, call := statusServer(st)
		request, key, other := strings.Cut(request, "#")
		if other {
			request = strings.Replace(request, " hp ", key, 1)
		}
		method, rest, _ := strings.Cut(request, " ")
		path, body, _ := strings.Cut(rest, " ")
		code, answer := call(method+" "+path, body)
		if refusal(code, answer) != "400 missing_param "+want {
			t.Errorf("%s: %s", request, refusal(code, answer))
		}
		if len(st.asked) > 0 && !other {
			t.Errorf("%s asked the store: %v", request, st.asked)
		}
		if other && !reflect.DeepEqual(st.asked, []string{"definition s1|speed|character|"}) {
			t.Errorf("%s asked %v", request, st.asked)
		}
	}
	// JSON inside a request that is none can only come from inside.
	bad := json.RawMessage(`{"a"`)
	st := newStatusStore()
	const sid, key, scope, owner = "s1", "hp", "character", "mina"
	good := json.RawMessage(`{ "a" : 1 }`)
	for want, run := range map[string]func() error{
		"value_json must be valid JSON": func() error {
			_, _, err := statusCurrentValueFromWriteRequest(context.Background(), st, statusCurrentValueWriteRequest{ChatSessionID: sid, StatusKey: key, OwnerScope: scope, OwnerID: owner, ValueJSON: bad})
			return err
		},
		"previous_value_json must be valid JSON": func() error {
			_, _, err := statusChangeEventFromWriteRequest(context.Background(), st, statusChangeEventWriteRequest{ChatSessionID: sid, StatusKey: key, OwnerScope: scope, OwnerID: owner, EventKind: "set", EvidenceJSON: good, PreviousValueJSON: bad})
			return err
		},
		"new_value_json must be valid JSON": func() error {
			_, _, err := statusChangeEventFromWriteRequest(context.Background(), st, statusChangeEventWriteRequest{ChatSessionID: sid, StatusKey: key, OwnerScope: scope, OwnerID: owner, EventKind: "set", EvidenceJSON: good, NewValueJSON: bad})
			return err
		},
		"story_clock_json must be valid JSON": func() error {
			_, _, err := statusChangeEventFromWriteRequest(context.Background(), st, statusChangeEventWriteRequest{ChatSessionID: sid, StatusKey: key, OwnerScope: scope, OwnerID: owner, EventKind: "set", EvidenceJSON: good, NewValueJSON: good, StoryClockJSON: bad})
			return err
		},
		"effect_payload_json must be valid JSON": func() error {
			_, _, err := statusEffectFromWriteRequest(context.Background(), st, statusEffectWriteRequest{ChatSessionID: sid, StatusKey: key, OwnerScope: scope, OwnerID: owner, EffectKind: "buff", EvidenceJSON: good, StartClockJSON: good, DurationJSON: good, EffectPayloadJSON: bad})
			return err
		},
		"cleared_evidence_json must be valid JSON": func() error {
			_, _, err := statusEffectStateUpdateFromRequest(statusEffectStateRequest{EffectState: "cleared", ClearedEvidenceJSON: bad})
			return err
		},
	} {
		if err := run(); errorString(err) != want {
			t.Errorf("%v instead of %s", err, want)
		}
	}
	if len(st.asked) > 0 {
		t.Errorf("asked %v", st.asked)
	}
}

func TestStatusListsAreNarrowedAndTellFailures(t *testing.T) {
	const query = "?owner_scope=Party&owner_id=%20o1&status_key=hp"
	for _, tc := range []struct{ request, reads, rows, asked, what string }{
		{"GET proposals/s1?state=approved", "proposals", "proposals", "s1|approved|100|", "status schema proposal store"},
		{"GET proposals/s1?state=approved&proposal_state=pending", "proposals", "proposals", "s1|pending_review|100|", "status schema proposal store"},
		{"GET registry/s1?registry_state=Disabled&limit=0", "definitions", "definitions", "s1|disabled|1|", "status schema registry store"},
		{"GET values/s1" + query + "&limit=1001", "values", "values", "s1|party|o1|hp|1000|", "status current value store"},
		{"GET events/s1" + query + "&limit=1000", "events", "events", "s1|party|o1|hp|1000|", "status lifecycle store"},
		{"GET effects/s1" + query + "&limit=x&effect_state=Expired", "effects", "effects", "s1|party|o1|expired|100|", "status lifecycle store"},
		{"GET projection/s1" + query + "&limit=1", "definitions", "projection", "s1|active|1000|", "status schema registry store"},
	} {
		empty := func(name string, st store.Store) {
			t.Helper()
			_, call := statusServer(st)
			code, answer := call(tc.request, "")
			rows, ok := answer[tc.rows].([]any)
			if code != 200 || answer["status"] != "ok" || answer["chat_session_id"] != "s1" || !ok || len(rows) != 0 || !reflect.DeepEqual(mapFromAny(answer["counts"])["total"], 0.0) {
				t.Errorf("%s %s: %d %v", tc.request, name, code, answer)
			}
		}
		empty("without the store", bareStore)
		st := newStatusStore()
		st.nothing = true
		empty("of nothing", st)
		if st.asked[0] != tc.reads+" "+tc.asked {
			t.Errorf("%s asked %v", tc.request, st.asked)
		}
		st.broken[tc.reads] = store.ErrNotEnabled
		empty("not enabled", st)
		st.broken[tc.reads] = errBroken
		_, call := statusServer(st)
		if code, answer := call(tc.request, ""); refusal(code, answer) != "500 store_error disk full" {
			t.Errorf("%s broken: %s", tc.request, refusal(code, answer))
		}
	}
	for limit, want := range map[string]int{"": 5, " 7 ": 7, "x": 5, "1": 2, "2": 2, "9": 9, "10": 9, "-4": 2} {
		if got := statusSchemaBoundedLimit(limit, 5, 2, 9); got != want {
			t.Errorf("limit %q: %d", limit, got)
		}
	}
}

func TestStatusCounts(t *testing.T) {
	st := newStatusStore()
	st.proposals = nil
	for _, state := range []string{"pending_review", "approved", "approved", "rejected", "rejected", "rejected", "needs_revision", "needs_revision", "needs_revision", "needs_revision", "odd"} {
		st.proposals = append(st.proposals, store.StatusSchemaProposal{ChatSessionID: "s1", ProposalState: state})
	}
	_, call := statusServer(st)
	if _, answer := call("GET proposals/s1", ""); jsonText(t, answer["counts"]) != `{"approved":2,"needs_revision":4,"pending_review":1,"rejected":3,"total":11}` {
		t.Errorf("proposals: %v", answer["counts"])
	}
	for name, tc := range map[string]struct {
		got  map[string]int
		want map[string]int
	}{
		"definitions": {statusSchemaRegistryCounts([]store.StatusSchemaDefinition{{RegistryState: " "}, {RegistryState: "active"}, {RegistryState: "disabled"}}), map[string]int{"total": 3, "active": 2, "disabled": 1}},
		"values":      {statusCurrentValueCounts([]store.StatusCurrentValue{{OwnerScope: ""}, {OwnerScope: "party"}, {OwnerScope: "party"}}), map[string]int{"total": 3, "owner_scope:unknown": 1, "owner_scope:party": 2}},
		"events":      {statusChangeEventCounts([]store.StatusChangeEvent{{EventKind: ""}, {EventKind: "set"}, {EventKind: "set"}}), map[string]int{"total": 3, "event_kind:unknown": 1, "event_kind:set": 2}},
		"effects":     {statusEffectCounts([]store.StatusEffect{{EffectState: ""}, {EffectState: "active"}, {EffectState: "expired"}}), map[string]int{"total": 3, "active": 2, "expired": 1}},
	} {
		if !reflect.DeepEqual(tc.got, tc.want) {
			t.Errorf("%s: %v", name, tc.got)
		}
	}
}

func TestStatusWordsHaveOneMeaning(t *testing.T) {
	plain := func(f func(string) (string, error)) func(string) string {
		return func(raw string) string {
			got, err := f(raw)
			if err != nil {
				return "refused"
			}
			return got
		}
	}
	for name, tc := range map[string]struct {
		read  func(string) string
		words string
	}{
		"owner scope":  {statusSchemaNormalizeOwnerScope, " Character=character PARTY=party faction=faction world=world entity=entity session=session odd= ="},
		"value kind":   {statusSchemaNormalizeValueKind, "Scalar=scalar number=scalar numeric=scalar resource=resource enum=enum choice=enum boolean=boolean bool=boolean clock=clock time=clock tags=tags tag_list=tags note=note text=note derived=derived odd= ="},
		"event kind":   {statusNormalizeEventKind, "SET=set change=change reaffirm=reaffirm reversal=reversal recovery=recovery correction=correction reveal=reveal resolve=resolve uncertain=uncertain clear=clear event_observed=event_observed increase=increase decrease=decrease effect_applied=effect_applied effect_expired=effect_expired effect_cleared=effect_cleared odd= ="},
		"effect kind":  {statusNormalizeEffectKind, "Temporary=temporary_effect temporary_effect=temporary_effect BUFF=buff debuff=debuff injury=injury cooldown=cooldown odd= ="},
		"effect state": {plain(statusNormalizeOptionalEffectState), "Pending=pending active=active expired=expired cleared=cleared odd=refused ="},
		"authority":    {plain(statusNormalizeAuthorityMode), "=auto Auto=auto archive=archive_canonical canonical=archive_canonical archive_canonical=archive_canonical archive-current=archive_canonical archive_current=archive_canonical external=external_runtime external_runtime=external_runtime runtime=external_runtime Lua=external_runtime lua_runtime=external_runtime odd=refused"},
		"density":      {plain(statusNormalizeProjectionDensity), "=auto AUTO=auto Full=full light=light tag=light odd=refused"},
		"channel":      {statusSchemaNormalizeInputChannel, "=bootstrap Bootstrap=bootstrap schema_bootstrap=bootstrap direct=direct_json direct_json=direct_json settings=direct_json settings_json=direct_json import=portable_import portable_import=portable_import schema_import=portable_import odd="},
		"registry":     {plain(statusSchemaNormalizeOptionalRegistryState), "= Active=active deprecated=deprecated disabled=disabled odd=refused"},
		"proposal":     {plain(statusSchemaNormalizeOptionalProposalState), "= pending=pending_review pending_review=pending_review approved=approved rejected=rejected needs_revision=needs_revision odd=refused"},
	} {
		for _, pair := range strings.Split(tc.words, " ") {
			word, want, _ := strings.Cut(pair, "=")
			if got := tc.read(" " + word + " "); got != want {
				t.Errorf("%s %q: %q instead of %q", name, word, got, want)
			}
		}
	}
	for key, want := range map[string]bool{"": false, "hp": true, "h_p-2": true, "체력": true, "h p": false, "h.p": false, "hp!": false} {
		if statusSchemaValidKey(key) != want {
			t.Errorf("key %q", key)
		}
	}
	for tc, want := range map[string]bool{
		"boolean true": true, "boolean 1": false, `tags ["a"]`: true, `tags "a"`: false, `note "a"`: true, "note 1": false,
		`enum "a"`: true, "enum 1": false, "derived 1": false, "scalar 1": true, "scalar {": false, `resource {"now":1}`: true, "clock null": true,
	} {
		kind, value, _ := strings.Cut(tc, " ")
		if err := statusCurrentValueMatchesKind(value, kind); (err == nil) != want {
			t.Errorf("%s: %v", tc, err)
		}
	}
}

func TestStatusValuesAreSavedAsSent(t *testing.T) {
	st := newStatusStore()
	_, call := statusServer(st)
	for _, tc := range []struct{ request, body, field, want string }{
		{"POST values", `, "owner_label": " Mina ", "source_turn": 4, "value_json": { "now" : 5 }}`, "value",
			`{"id":200,"chat_session_id":"s1","registry_id":1,"status_key":"hp","owner_scope":"character","owner_id":"mina","owner_label":"Mina","value_kind":"resource","value_json":"{\"now\":5}","evidence_json":"{\"turn\":3}","source_turn":4,"write_state":"current","created_at":"2026-06-28T13:00:00Z","updated_at":"2026-06-28T13:00:00Z"}`},
		{"POST events", `, "status_value_id": 200, "event_kind": " Increase ", "source_turn": 4, "previous_value_json": 4, "new_value_json": 5, "story_clock_json": { "day" : 1 }}`, "event",
			`{"id":300,"chat_session_id":"s1","registry_id":1,"status_value_id":200,"status_key":"hp","owner_scope":"character","owner_id":"mina","event_kind":"increase","previous_value_json":"4","new_value_json":"5","evidence_json":"{\"turn\":3}","source_turn":4,"story_clock_json":"{\"day\":1}","event_state":"recorded","created_at":"2026-06-28T14:00:00Z"}`},
		{"POST effects", `, "effect_kind": "temporary", "effect_label": " glow ", "effect_payload_json": [ 1 ], "source_turn": 4, "start_clock_json": { "day" : 1 }, "duration_json": { "hours" : 2 }, "expires_at_clock_json": { "day" : 2 }, "effect_state": "Pending"}`, "effect",
			`{"id":401,"chat_session_id":"s1","registry_id":1,"status_key":"hp","owner_scope":"character","owner_id":"mina","effect_kind":"temporary_effect","effect_label":"glow","effect_payload_json":"[1]","evidence_json":"{\"turn\":3}","source_turn":4,"start_clock_json":"{\"day\":1}","duration_json":"{\"hours\":2}","expires_at_clock_json":"{\"day\":2}","effect_state":"pending","created_at":"2026-06-28T14:10:00Z","updated_at":"2026-06-28T14:10:00Z"}`},
	} {
		code, answer := call(tc.request, "{"+statusBody+tc.body)
		if code != 201 || jsonText(t, answer[tc.field]) != jsonText(t, jsonValue(t, tc.want)) || mapFromAny(answer["definition"])["id"] != 1.0 {
			t.Errorf("%s: %d %s", tc.request, code, jsonText(t, answer))
		}
	}
	// A cleared value needs no new one, an effect may only have an end.
	for _, kind := range []string{"clear", "effect_expired", "effect_cleared"} {
		if code, answer := call("POST events", `{`+statusBody+`, "event_kind": "`+kind+`"}`); code != 201 || mapFromAny(answer["event"])["new_value_json"] != nil {
			t.Errorf("%s: %d %v", kind, code, answer)
		}
	}
	code, answer := call("POST effects", `{`+statusBody+`, "effect_kind": "buff", "start_clock_json": {}, "expires_at_clock_json": {"day": 2}}`)
	if effect := mapFromAny(answer["effect"]); code != 201 || effect["effect_state"] != "active" || effect["duration_json"] != nil || effect["expires_at_clock_json"] != `{"day":2}` {
		t.Errorf("effect with an end: %d %v", code, answer)
	}
	if code, answer := call("PATCH effects/9/state", `{"effect_state": "Cleared", "cleared_evidence_json": { "t" : 1 }, "cleared_turn": 6}`); code != 200 || answer["effect_state"] != "cleared" || answer["id"] != 9.0 || st.asked[len(st.asked)-1] != `effect state 9|cleared|{"t":1}|6|` {
		t.Errorf("effect state: %d %v %v", code, answer, st.asked)
	}
	st.definitions[0].ValueKind = "odd"
	if code, answer := call("POST values", `{`+statusBody+`, "value_json": 5}`); refusal(code, answer) != "400 missing_param registered value_kind is invalid" {
		t.Errorf("odd kind: %s", refusal(code, answer))
	}
}

func jsonValue(t *testing.T, text string) (value any) {
	t.Helper()
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestStatusReviewKeepsItsSavedAnswer(t *testing.T) {
	st := newStatusStore()
	_, call := statusServer(st)
	review := func() fields {
		t.Helper()
		code, answer := call("PATCH proposals/7/review", `{"proposal_state": "approved", "state": "rejected", "review_note": "fine", "reviewer": "me"}`)
		if code != 200 || answer["proposal_state"] != "approved" || answer["id"] != 7.0 {
			t.Errorf("review: %d %v", code, answer)
		}
		return mapFromAny(answer["vector_index"])
	}
	if index := review(); index["reason"] != "vector_not_configured" || index["document_id"] != "status_schema_proposal:s1:7" || st.asked[0] != "review 7|approved|fine|me|" {
		t.Errorf("reviewed: %v %v", index, st.asked)
	}
	for err, want := range map[error]string{store.ErrNotFound: "proposal_not_found_after_review", errBroken: "proposal_reload_error: disk full"} {
		st.broken["proposal"] = err
		if index := review(); jsonText(t, index) != jsonText(t, fields{"attempted": false, "reason": want, "status": "skipped"}) {
			t.Errorf("%v: %v", err, index)
		}
	}
	if code, answer := call("POST registry/from-proposal/7", `{"client_meta": 1}`); code != 400 || answer["code"] != "invalid_json" {
		t.Errorf("odd import: %s", refusal(code, answer))
	}
}

func TestStatusDefinitionsOfAProposal(t *testing.T) {
	read := func(schema string) (string, error) {
		definitions, err := statusSchemaDefinitionsFromApprovedProposal(store.StatusSchemaProposal{ID: 7, ChatSessionID: "s1", ProposalState: " approved ", SchemaName: "core", RulesetLabel: "r1", SchemaJSON: schema})
		return jsonText(t, definitions), err
	}
	got, err := read(`{"stats": [], "status_definitions": [
		{"status_key": " hp ", "key": "no", "label": " Health ", "owner_scope": "character", "scope": "party", "value_kind": "resource", "kind": "note", "bounds": {"max": 9}, "options": {"critical": true}, "default_value": 0, "default": 3},
		{"key": "mood", "scope": "party", "type": "text", "bounds": {}, "options": [], "default": "calm"}]}`)
	want := []store.StatusSchemaDefinition{
		{ChatSessionID: "s1", SourceProposalID: 7, SchemaName: "core", RulesetLabel: "r1", StatusKey: "hp", Label: "Health", OwnerScope: "character", ValueKind: "resource", BoundsJSON: `{"max":9}`, OptionsJSON: `{"critical":true}`, DefaultValueJSON: "0", RegistryState: "active"},
		{ChatSessionID: "s1", SourceProposalID: 7, SchemaName: "core", RulesetLabel: "r1", StatusKey: "mood", Label: "mood", OwnerScope: "party", ValueKind: "note", DefaultValueJSON: `"calm"`, RegistryState: "active"},
	}
	if err != nil || got != jsonText(t, want) {
		t.Errorf("definitions: %s %v", got, err)
	}
	const fine = `{"key": "hp", "scope": "party", "kind": "note"}`
	for schema, want := range map[string]string{
		``:                             "schema_json must be a JSON object",
		`null`:                         "schema_json must be a JSON object",
		`[]`:                           "schema_json must be a JSON object",
		`{}`:                           "schema_json must include non-empty stats or status_definitions array",
		`{"stats": "hp"}`:              "schema_json must include non-empty stats or status_definitions array",
		`{"stats": [` + fine + `, 5]}`: "status definition at index 1 must be an object",
		`{"stats": [` + fine + `, {"formula": "1"}]}`:    "status definition 1 uses formula/script/code fields that are not enabled",
		`{"stats": [` + fine + `, {"script": "1"}]}`:     "status definition 1 uses formula/script/code fields that are not enabled",
		`{"stats": [` + fine + `, {"code": "1"}]}`:       "status definition 1 uses formula/script/code fields that are not enabled",
		`{"stats": [` + fine + `, {"expression": "1"}]}`: "status definition 1 uses formula/script/code fields that are not enabled",
		`{"stats": [` + fine + `, {"key": "a b"}]}`:      "status definition 1 has invalid status_key",
		`{"stats": [` + fine + `, ` + fine + `]}`:        "duplicate status_key hp",
		`{"stats": [{"key": "hp"}]}`:                     "status definition hp requires owner_scope",
		`{"stats": [{"key": "hp", "scope": "party"}]}`:   "status definition hp requires value_kind",
	} {
		if got, err := read(schema); errorString(err) != want || got != "null" {
			t.Errorf("%s: %s %v", schema, got, err)
		}
	}
}

func TestStatusQueryAsksForAProposalOfUnknownStatus(t *testing.T) {
	gate := func(st store.Store, body string) string {
		t.Helper()
		_, call := statusServer(st)
		code, answer := call("POST query", body)
		if code != 200 || answer["result_state"] != "proposal_required" || jsonText(t, answer["definitions"]) != "[]" || jsonText(t, answer["projection"]) != "[]" {
			t.Errorf("%s: %d %v", body, code, answer)
		}
		gate := mapFromAny(answer["proposal_gate"])
		text := fmt.Sprint(gate["reason"], " ", gate["suggested_status_key"])
		if template := mapFromAny(gate["proposal_template"]); len(template) > 0 {
			stat := mapFromAny(sliceFromAny(mapFromAny(template["schema_json"])["stats"])[0])
			text += fmt.Sprint(" ", stat["status_key"], " ", stat["label"], " ", stat["owner_scope"])
		}
		return text
	}
	broken := newStatusStore()
	broken.broken["definitions"] = store.ErrNotEnabled
	for _, tc := range []struct {
		st         store.Store
		body, want string
	}{
		{bareStore, `{"chat_session_id": "s1", "status_key": " mp ", "owner_scope": "PARTY"}`, "registry_unavailable mp mp mp party"},
		{broken, `{"chat_session_id": "s1", "candidate_status_keys": ["a b", " luck ", "mp"]}`, "registry_unavailable luck luck luck <review_required>"},
		{newStatusStore(), `{"chat_session_id": "s1"}`, "status_schema_not_registered <nil>"},
		{newStatusStore(), `{"chat_session_id": "s1", "status_key": "hp", "owner_scope": "party"}`, "status_schema_not_registered hp hp hp party"},
	} {
		if got := gate(tc.st, tc.body); got != tc.want {
			t.Errorf("%s: %s", tc.body, got)
		}
	}
	for _, failing := range []string{"definitions", "values", "effects"} {
		st := newStatusStore()
		st.broken[failing] = errBroken
		_, call := statusServer(st)
		for request, body := range map[string]string{"POST query": `{"chat_session_id": "s1", "status_key": "hp"}`, "GET projection/s1": ""} {
			if code, answer := call(request, body); refusal(code, answer) != "500 store_error disk full" {
				t.Errorf("%s with broken %s: %s", request, failing, refusal(code, answer))
			}
		}
	}
	definitions := []store.StatusSchemaDefinition{{StatusKey: "HP", Label: "Health", OwnerScope: "party"}, {StatusKey: "mp", OwnerScope: "party"}, {StatusKey: "hp", Label: "Life", OwnerScope: "world"}, {OwnerScope: "party"}}
	for _, tc := range []struct{ key, candidates, text, scope, want string }{
		{"hp", "mp", "mp", "", "2"},
		{"", "hp", "", "", "0 2"},
		{"", "hp", "", "world", "2"},
		{"", "", "what is their HEALTH?", "", "0"},
		{"", "", "Mp?", "party", "1"},
		{"", "a b", "nothing", "", ""},
		{"", "mp", "life", "", "1 2"},
		{"", "", " ", "", ""},
	} {
		want := []store.StatusSchemaDefinition{}
		for _, index := range strings.Fields(tc.want) {
			want = append(want, definitions[index[0]-'0'])
		}
		if got := statusMatchDefinitions(definitions, tc.key, []string{tc.candidates}, tc.text, tc.scope); !reflect.DeepEqual(got, want) {
			t.Errorf("%+v: %v", tc, got)
		}
	}
}

func TestStatusProjectionShowsWhatIsKnown(t *testing.T) {
	st := newStatusStore()
	st.definitions = []store.StatusSchemaDefinition{
		statusDefinition(1, "hp", "character", "resource", ""),
		statusDefinition(2, "mp", "character", "resource", `{"critical": "Yes"}`),
		statusDefinition(3, "lua", "character", "note", `{"external_runtime_authority": true}`),
		statusDefinition(4, "none", "character", "note", ""),
	}
	st.definitions[0].Label = " "
	value := func(key, owner, value string) store.StatusCurrentValue {
		return store.StatusCurrentValue{ChatSessionID: "s1", StatusKey: key, OwnerScope: "character", OwnerID: owner, ValueJSON: value, WriteState: "current"}
	}
	st.currentValues = []store.StatusCurrentValue{value("hp", "mina", "5"), value("hp", "ann", "6"), value("mp", "mina", "7")}
	st.effects = append(st.effects,
		store.StatusEffect{ChatSessionID: "s1", StatusKey: "hp", OwnerScope: "character", OwnerID: "mina", EffectState: "active"},
		store.StatusEffect{ChatSessionID: "s1", StatusKey: "hp", OwnerScope: "character", OwnerID: "mina", EffectState: "expired"},
		store.StatusEffect{ChatSessionID: "s1", StatusKey: "mp", OwnerScope: "party", OwnerID: "mina", EffectState: "active"},
		store.StatusEffect{ChatSessionID: "s1", StatusKey: "mp", OwnerScope: "character", OwnerID: "ann", EffectState: "active"})
	_, call := statusServer(st)
	show := func(request, body string) (string, fields) {
		t.Helper()
		code, answer := call(request, body)
		if code != 200 {
			t.Errorf("%s: %d %v", request, code, answer)
		}
		var lines []string
		for _, raw := range sliceFromAny(answer["projection"]) {
			item := mapFromAny(raw)
			line := fmt.Sprint(item["authority_mode"], " ", item["value_source"], " ", item["density"], " ", item["projection_text"])
			if item["value"] != nil {
				line += fmt.Sprint(" +", mapFromAny(item["value"])["owner_id"], len(sliceFromAny(item["effects"])))
			}
			if item["external_runtime"] != nil {
				line += " +" + jsonText(t, item["external_runtime"])
			}
			lines = append(lines, line)
		}
		return strings.Join(lines, "\n"), answer
	}
	got, answer := show("GET projection/s1", "")
	if want := `archive_canonical archive_current light hp: current value available; active_effects=2
archive_canonical archive_current light hp: current value available; active_effects=0
archive_canonical archive_current full MP: 7; active_effects=0 +mina0`; got != want {
		t.Errorf("projection:\n%s", got)
	}
	if counts := jsonText(t, answer["counts"]); counts != `{"authority:archive_canonical":3,"density:full":1,"density:light":2,"source:archive_current":3,"total":3}` || answer["density"] != "auto" {
		t.Errorf("projection: %v %s", answer["density"], counts)
	}
	const ask = `{"chat_session_id": "s1", "candidate_status_keys": ["hp", "mp", "lua", "none"], "owner_id": " mina "`
	got, answer = show("POST query", ask+`}`)
	if want := `archive_canonical archive_current full hp: 5; active_effects=2 +mina2
archive_canonical archive_current full MP: 7; active_effects=0 +mina0
external_runtime external_value_required full LUA: delegated to external runtime; value not supplied
archive_canonical archive_value_missing full NONE: registered but no archive current value`; got != want || answer["result_state"] != "answered" {
		t.Errorf("query %v:\n%s", answer["result_state"], got)
	}
	external := `, "external_values": [
		{"status_key": " lua ", "owner_scope": "Character", "owner_id": " mina ", "value_json": { "a" : 1 }, "evidence_json": [ 2 ], "runtime_name": " r ", "updated_at": " now "},
		{"status_key": "lua", "owner_scope": "character", "owner_id": "ann", "value_json": 2},
		{"status_key": "lua", "owner_scope": "party", "owner_id": "mina", "value_json": 3},
		{"status_key": "l a", "owner_scope": "character", "owner_id": "mina", "value_json": 4},
		{"status_key": "lua", "owner_scope": "odd", "owner_id": "mina", "value_json": 5},
		{"status_key": "lua", "owner_scope": "character", "owner_id": " ", "value_json": 6},
		{"status_key": "lua", "owner_scope": "character", "owner_id": "mina"}]`
	got, answer = show("POST query", strings.Replace(ask, `"hp", "mp", "lua", "none"`, `"lua"`, 1)+external+`}`)
	if want := `external_runtime external_runtime full LUA: {"a":1} (external_runtime) +{"evidence_json":"[2]","owner_id":"mina","owner_scope":"character","runtime_name":"r","status_key":"lua","updated_at":"now","value_json":"{\"a\":1}"}`; got != want || answer["result_state"] != "answered" {
		t.Errorf("external %v:\n%s", answer["result_state"], got)
	}
	got, _ = show("POST query", `{"chat_session_id": "s1", "status_key": "lua", "projection_density": "light"`+external+`}`)
	if want := strings.TrimSpace(strings.Repeat("external_runtime external_runtime light LUA: external runtime value available\n", 2)); got != want {
		t.Errorf("light external:\n%s", got)
	}
	got, answer = show("POST query", `{"chat_session_id": "s1", "status_key": "hp", "authority_mode": "lua"}`)
	if got != "external_runtime external_value_required full hp: delegated to external runtime; value not supplied" || answer["result_state"] != "external_value_required" {
		t.Errorf("delegated %v:\n%s", answer["result_state"], got)
	}
	got, answer = show("POST query", `{"chat_session_id": "s1", "status_key": "lua", "authority_mode": "archive"}`)
	if got != "archive_canonical archive_value_missing full LUA: registered but no archive current value" || answer["result_state"] != "archive_value_missing" {
		t.Errorf("missing %v:\n%s", answer["result_state"], got)
	}
	for options, want := range map[string]string{
		``: "archive_canonical light", `{`: "archive_canonical light", `{"external_runtime_authority": "TRUE"}`: "external_runtime light",
		`{"external_runtime_authority": 1, "critical": "no"}`: "archive_canonical light",
		`{"authority_mode": " External_Runtime "}`:            "external_runtime light", `{"value_authority": "lua"}`: "external_runtime light", `{"runtime_authority": "lua_runtime"}`: "external_runtime light",
		`{"authority_mode": "archive", "projection_density": " Full "}`: "archive_canonical full", `{"projection_density": "light", "critical": true}`: "archive_canonical light",
		`{"scene_blocking": true}`: "archive_canonical full", `{"projection_density": 5, "critical": true}`: "archive_canonical full",
	} {
		definition := store.StatusSchemaDefinition{OptionsJSON: options}
		if got := statusDefinitionAuthorityMode(definition, "auto") + " " + statusDefinitionProjectionDensity(definition, "auto", false); got != want {
			t.Errorf("%s: %s", options, got)
		}
	}
	if got := statusDefinitionProjectionDensity(store.StatusSchemaDefinition{}, "auto", true); got != "full" {
		t.Errorf("focused: %s", got)
	}
}

func TestStatusDocumentsAreIndexed(t *testing.T) {
	const embedder = `"embedding": {"provider": "openai", "endpoint": "https://e.example/v1", "api_key": "k", "model": "m-1", "timeout_ms": 5000}`
	index := func(body string, prepare func(*Server, *statusSchemaVectorStore), answers ...string) (fields, *statusSchemaVectorStore) {
		t.Helper()
		answerWith(t, answers...)
		srv, call := statusServer(newStatusStore())
		vectors := &statusSchemaVectorStore{}
		srv.Vector, srv.Cfg.ChromaEndpoint = vectors, "http://chroma"
		if prepare != nil {
			prepare(srv, vectors)
		}
		code, answer := call("POST registry/from-proposal/7", body)
		if code != 201 || len(sliceFromAny(answer["vector_indexes"])) != 1 {
			t.Fatalf("%s: %d %v", body, code, answer)
		}
		return mapFromAny(sliceFromAny(answer["vector_indexes"])[0]), vectors
	}
	const text = "Archive Center status schema definition\nschema_name: core\nruleset_label: r1\nstatus_key: hp\nlabel: hp\nowner_scope: character\nvalue_kind: scalar\nregistry_state: active"
	for _, tc := range []struct {
		body, answer, want string
		vector             []float32
	}{
		{`{"vector_embedding": [1, 2], "client_meta": {"status_registry_vector": [3]}}`, "", "ok true  request_vector ", []float32{1, 2}},
		{`{"client_meta": {"status_registry_vector": [3], "status_schema_vector": [4]}}`, "", "ok true  client_meta:status_registry_vector ", []float32{3}},
		{`{"client_meta": {"status_registry_vector": [], "status_schema_vector": [4]}}`, "", "ok true  client_meta:status_schema_vector ", []float32{4}},
		{`{"client_meta": {"schema_embedding": [5]}}`, "", "ok true  client_meta:schema_embedding ", []float32{5}},
		{`{}`, "", "skipped false missing_embedding_config  ", nil},
		{`{"client_meta": {` + embedder + `}}`, `200 {"model": "m-2", "data": [{"embedding": [6, 7]}]}`, "ok true  backend_embedding m-2", []float32{6, 7}},
		{`{"client_meta": {` + embedder + `}}`, "lost", "failed true embedding_error  ", nil},
		{`{"client_meta": {` + embedder + `}}`, `200 {"model": "m-2", "data": [{"embedding": ["x"]}]}`, "skipped false empty_embedding backend_embedding m-2", nil},
	} {
		var answers []string
		if tc.answer != "" {
			answers = []string{tc.answer}
		}
		got, vectors := index(tc.body, nil, answers...)
		reason, _, _ := strings.Cut(stringFromMap(got, "reason"), ":")
		if line := fmt.Sprint(got["status"], " ", got["attempted"], " ", reason, " ", stringFromMap(got, "embedding_mode"), " ", stringFromMap(got, "embedding_model")); line != tc.want {
			t.Errorf("%s: %s (%v)", tc.body, line, got["reason"])
		}
		if got["document_id"] != "status_schema_definition:s1:100" || got["document_chars"] != float64(len(text)) || got["tier"] != "status_schema_definition" || got["source_table"] != "status_schema_registry" || got["source_row_id"] != "100" {
			t.Errorf("%s: %v", tc.body, got)
		}
		if tc.vector == nil {
			if vectors.upsertDocs != nil {
				t.Errorf("%s saved %v", tc.body, vectors.upsertDocs)
			}
			continue
		}
		if len(vectors.upsertDocs) != 1 || vectors.upsertSessionID != "s1" {
			t.Errorf("%s saved %v", tc.body, vectors.upsertDocs)
			continue
		}
		doc := vectors.upsertDocs[0]
		if !reflect.DeepEqual(doc.Embedding, tc.vector) || doc.DocumentText != text || doc.ID != got["document_id"] || doc.SchemaVersion != "status_schema_registry.v1" || doc.ChatSessionID != "s1" || doc.Tier != got["tier"] || doc.SourceTable != got["source_table"] || doc.SourceRowID != "100" {
			t.Errorf("%s saved %+v", tc.body, doc)
		}
	}
	for want, prepare := range map[string]func(*Server, *statusSchemaVectorStore){
		"skipped vector_not_configured":              func(srv *Server, _ *statusSchemaVectorStore) { srv.Vector = nil },
		"skipped chroma_endpoint_not_configured":     func(srv *Server, _ *statusSchemaVectorStore) { srv.Cfg.ChromaEndpoint = " " },
		"failed vector_upsert_error: no such folder": func(_ *Server, v *statusSchemaVectorStore) { v.upsertErr = errors.New("no such folder") },
	} {
		if got, _ := index(`{"vector_embedding": [1]}`, prepare); fmt.Sprint(got["status"], " ", got["reason"]) != want {
			t.Errorf("%v instead of %s", got, want)
		}
	}
	srv, _ := statusServer(newStatusStore())
	for _, got := range []statusSchemaVectorIndex{
		srv.indexStatusSchemaProposal(context.Background(), store.StatusSchemaProposal{ID: 0, ChatSessionID: "s1"}, nil, nil),
		srv.indexStatusSchemaProposal(context.Background(), store.StatusSchemaProposal{ID: 1, ChatSessionID: " "}, nil, nil),
	} {
		if got.Status != "skipped" || got.Reason != "proposal_row_not_persisted" || got.Attempted {
			t.Errorf("proposal not saved: %+v", got)
		}
	}
	if got := srv.indexStatusSchemaDefinition(context.Background(), store.StatusSchemaDefinition{ChatSessionID: "s1"}, nil, nil); got.Reason != "registry_row_not_persisted" || got.DocumentID != "" {
		t.Errorf("definition not saved: %+v", got)
	}
	if got := statusSchemaVectorDocumentText(store.StatusSchemaProposal{SchemaName: " core ", RulesetLabel: " r ", InputChannel: " direct_json ", ProposalState: " approved ", SchemaJSON: " {} ", ProvenanceJSON: " {1} ", ReviewNote: " fine ", Reviewer: " me "}); got != "Archive Center status schema proposal\nschema_name: core\nruleset_label: r\ninput_channel: direct_json\nproposal_state: approved\nschema_json:\n{}\nprovenance_json:\n{1}\nreview_note:\nfine\nreviewer: me" {
		t.Errorf("proposal text: %s", got)
	}
	if got := statusSchemaDefinitionVectorDocumentText(store.StatusSchemaDefinition{BoundsJSON: "b", OptionsJSON: "o", DefaultValueJSON: "d"}); !strings.HasSuffix(got, "registry_state: \nbounds_json:\nb\noptions_json:\no\ndefault_value_json:\nd") {
		t.Errorf("definition text: %s", got)
	}
}

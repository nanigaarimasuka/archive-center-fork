package store

import (
	"context"
	"database/sql"

	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestSupersessionResolutionFromAudit(t *testing.T) {
	now := time.Unix(1, 0).UTC()
	audit := AuditLog{ID: 1, CreatedAt: now, ChatSessionID: "s", TargetType: "old", TargetID: 5, Source: "user"}
	plain := SupersessionResolutionRecord{ID: 1, CreatedAt: now, ChatSessionID: "s", TargetType: "old", TargetID: 5, Source: "user"}
	with := func(details string, change func(*SupersessionResolutionRecord)) SupersessionResolutionRecord {
		out := plain
		out.DetailsJSON = details
		if change != nil {
			change(&out)
		}
		return out
	}
	for _, want := range []SupersessionResolutionRecord{
		with("", nil), with("null", nil), with("{", nil), with("[]", nil), with(`{"target":7,"new_target":"x"}`, nil),
		with(`{"target":{"type":" ","id":0}}`, nil),
		with(`{"resolution_class":" replaced ","source_turn":"12","relationship_key":1234567,"reason":true,"target":{"type":"memory","id":9007199254740993},"new_target":{"type":"kg","id":"8"}}`, func(r *SupersessionResolutionRecord) {
			r.ResolutionClass, r.SourceTurn, r.RelationshipKey, r.Reason = "replaced", 12, "1234567", "true"
			r.TargetType, r.TargetID, r.NewTargetType, r.NewTargetID = "memory", 9007199254740993, "kg", 8
		}),
	} {
		audit.DetailsJSON = want.DetailsJSON
		if got := mariaSupersessionResolutionRecordFromAudit(audit); !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\ngot  %+v\nwant %+v", want.DetailsJSON, got, want)
		}
	}
	for _, test := range []struct {
		value  any
		number int64
		text   string
	}{{nil, 0, ""}, {7, 7, "7"}, {int64(8), 8, "8"}, {9.9, 9, "9.9"}, {json.Number("9007199254740993"), 9007199254740993, "9007199254740993"}, {json.Number("1.5"), 1, "1.5"},
		{" 12 ", 12, "12"}, {"x", 0, "x"}, {true, 0, "true"}, {time.Second, 0, "1s"}, {1234567.0, 1234567, "1234567"}} {
		if number, text := int64FromAny(test.value), stringFromAny(test.value); number != test.number || text != test.text || intFromAny(test.value) != int(test.number) {
			t.Errorf("%#v: %d, %q, want %d, %q", test.value, number, text, test.number, test.text)
		}
	}
	if mapFromAny(nil) != nil || mapFromAny("x") != nil || len(mapFromAny(map[string]any{"a": 1})) != 1 {
		t.Error("mapFromAny")
	}
}

func TestSavesRefuseEmptyRecords(t *testing.T) {
	m := &mariadbStore{db: new(sql.DB)} // Asking it would panic.
	ctx := context.Background()
	for name, err := range map[string]error{
		"chat log":    m.SaveChatLog(ctx, &ChatLog{ChatSessionID: " "}),
		"input":       m.SaveEffectiveInput(ctx, &EffectiveInput{}),
		"memory":      m.SaveMemory(ctx, &Memory{}),
		"evidence":    m.SaveEvidence(ctx, &DirectEvidence{}),
		"relation":    m.SaveKGTriple(ctx, &KGTriple{}),
		"audit":       m.SaveAuditLog(ctx, nil),
		"storyline":   m.SaveStoryline(ctx, &Storyline{}),
		"world rule":  m.SaveWorldRule(ctx, &WorldRule{}),
		"identity":    m.SaveEntityIdentity(ctx, &EntityIdentity{}),
		"surface":     m.SaveEntityIdentitySurface(ctx, &EntityIdentitySurface{}),
		"binding":     m.SaveEntityIdentityArtifactBinding(ctx, &EntityIdentityArtifactBinding{}),
		"attribution": m.SaveSpeakerAttribution(ctx, &SpeakerAttribution{}),
	} {
		if !errors.Is(err, ErrInvalidRecord) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := m.DeleteCharacterByName(ctx, "s", " "); !errors.Is(err, ErrNotFound) {
		t.Errorf("a character without a name: %v", err)
	}
}

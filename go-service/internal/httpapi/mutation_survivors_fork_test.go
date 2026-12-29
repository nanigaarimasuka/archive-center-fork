package httpapi

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func TestHowADiscoveryEnds(t *testing.T) {
	found, seen := []map[string]any{{"id": 1}}, []any{"a"}
	for _, test := range []struct {
		d                                 sourceDiscovery
		conflicts, uncertainties, missing int
		want                              string
	}{
		{sourceDiscovery{saturated: true, candidates: found, observations: seen}, 0, 3, 0, "ready_for_admission coverage_saturation"},
		{sourceDiscovery{saturated: true, observations: seen}, 0, 0, 0, "insufficient_source_coverage insufficient_source_coverage"},
		{sourceDiscovery{saturated: true, candidates: found, observations: seen}, 0, 0, 1, "insufficient_source_coverage insufficient_source_coverage"},
		{sourceDiscovery{saturated: true, candidates: found, observations: seen}, 1, 0, 0, "awaiting_exception_review exception_review_required"},
		{sourceDiscovery{observations: seen}, 0, 1, 0, "awaiting_exception_review exception_review_required"},
		{sourceDiscovery{observations: seen, extractionCutOff: true, timedOut: true}, 1, 1, 0, "insufficient_source_coverage analysis_backlog_remaining"},
		{sourceDiscovery{observations: seen, timedOut: true}, 1, 1, 0, "insufficient_source_coverage operational_limit_reached"},
		{sourceDiscovery{}, 1, 1, 0, "insufficient_source_coverage search_provider_required"},
		{sourceDiscovery{input: store.SourceDiscoveryInput{Sources: make([]store.SourceDiscoverySource, 1)}}, 1, 1, 0, "blocked_by_access_policy all_sources_blocked_or_failed"},
	} {
		if state, reason := test.d.state(test.conflicts, test.uncertainties, test.missing); state+" "+reason != test.want {
			t.Errorf("%d conflicts, %d uncertainties, %d missing: %s %s, want %s", test.conflicts, test.uncertainties, test.missing, state, reason, test.want)
		}
	}
}

func TestExternalStatusValuesNeedAnOwner(t *testing.T) {
	value := func(key, scope, id string) statusExternalRuntimeValue {
		return statusExternalRuntimeValue{StatusKey: key, OwnerScope: scope, OwnerID: id, ValueJSON: json.RawMessage("1")}
	}
	got := statusNormalizeExternalValues([]statusExternalRuntimeValue{value("hp", "character", ""), value("hp", "", "mina"), value("", "character", "mina"), value(" hp ", "character", " mina ")})
	if len(got) != 1 || got[0].StatusKey != "hp" || got[0].OwnerID != "mina" {
		t.Errorf("%+v", got)
	}
}

func TestWhatIsSaidAboutACopiedSession(t *testing.T) {
	for status, want := range map[string]string{"copied": "copy_phase_only", "resumed": "resume_current_state_revalidated"} {
		warnings := (&Server{}).finishSessionMigration(store.SessionMigrationCompleteRequest{}, &store.SessionMigrationResumeContext{}, &store.SessionMigrationCompleteResult{Status: status})
		if !strings.HasPrefix(warnings[0], want) || (status != "copied") != (len(warnings) == 1) {
			t.Errorf("%s: %q", status, warnings)
		}
	}
}

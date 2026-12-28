package httpapi

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/dto"
)

// The plugin leaves out the text of older messages
// (forkActiveChatTextStart, forkRecentConversationTail). Every reader of the
// chat must answer as it does with all texts.
func TestPrepareTurnReadsTheSameWithoutOlderTexts(t *testing.T) {
	const messages, withText = 201, 20
	full := &dto.PrepareTurnHostObservationsV1{}
	trimmed := &dto.PrepareTurnHostObservationsV1{}
	fullRecent, recentTail := []map[string]any{}, []map[string]any{}
	for i := range messages {
		index, role, text := i, "user", fmt.Sprintf("text %d", i)
		if i%2 == 1 {
			role = "assistant"
		}
		item := dto.PrepareTurnMessageObservationV1{
			ObservationRef: fmt.Sprintf("active_chat:%d", i), SourceKind: "active_chat",
			MessageIndex: &index, Role: &role, RawContent: &text, EvidenceState: "observed",
		}
		full.ActiveChat = append(full.ActiveChat, item)
		if i < messages-withText {
			item.RawContent, item.EvidenceState = nil, "text_omitted"
		}
		trimmed.ActiveChat = append(trimmed.ActiveChat, item)
		message := map[string]any{"role": role, "content": text}
		fullRecent = append(fullRecent, message)
		if i >= messages-11 { // five completed conversations and the input
			recentTail = append(recentTail, message)
		}
	}

	last := messages - 1
	ref := full.ActiveChat[last].ObservationRef
	decision := dto.PrepareTurnCurrentInputDecisionV1{
		SelectedObservationRef: &ref,
		Envelope:               &dto.PrepareTurnMessageSourceEnvelopeV1{},
	}
	decision.Envelope.Identity.MessageIndex = &last
	read := func(host *dto.PrepareTurnHostObservationsV1) []any {
		request := dto.PrepareTurnContractRequest{HostObservations: host}
		logs, source := prepareTurnInputContextChatLogs(request, decision, nil)
		group, ordinal := prepareTurnObservedInputGroup(host, ref)
		selected, reason := selectPrepareTurnCurrentInput(host)
		turn, known := prepareTurnWorkflowHostOrdinal(request, decision)
		return []any{logs, source, group, ordinal, selected, reason, turn, known}
	}
	want, got := read(full), read(trimmed)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("trimmed chat reads differently:\n got %#v\nwant %#v", got, want)
	}
	if want[3] != 101 || want[6] != 101 {
		t.Fatalf("turn = %v and %v, want 101", want[3], want[6])
	}

	queries := func(messages []map[string]any) []prepareTurnRetrievalQuery {
		return prepareTurnRetrievalQueries(dto.PrepareTurnRequest{Messages: messages}, 5)
	}
	if got, want := queries(recentTail), queries(fullRecent); len(want) != 6 || !reflect.DeepEqual(got, want) {
		t.Fatalf("queries = %v, want %v", got, want)
	}
	if got, want := multiAgentRecentReading(dto.PrepareTurnRequest{Messages: recentTail}, nil, nil),
		multiAgentRecentReading(dto.PrepareTurnRequest{Messages: fullRecent}, nil, nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("reading = %v, want %v", got, want)
	}
}

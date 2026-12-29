package store

import (
	"testing"
)

func TestPendingThreadFieldsFromMetadata(t *testing.T) {
	const metadata = `{"thread_type":" promise ","title":"T","owner":"o","target":"g","resolution_note":"r","details_json":"{}","last_seen_turn":12,"confidence":0.25}`
	for _, test := range []struct{ item, want PendingThread }{
		{PendingThread{HookMetadataJSON: metadata}, PendingThread{HookMetadataJSON: metadata, ThreadType: "promise", Title: "T", Owner: "o", Target: "g", ResolutionNote: "r", DetailsJSON: "{}", LastSeenTurn: 12, Confidence: 0.25}},
		// What the row itself says comes first.
		{PendingThread{HookMetadataJSON: metadata, ThreadType: "a", Title: "b", Owner: "c", Target: "d", ResolutionNote: "e", DetailsJSON: "f", LastSeenTurn: 1, Confidence: 1},
			PendingThread{HookMetadataJSON: metadata, ThreadType: "a", Title: "b", Owner: "c", Target: "d", ResolutionNote: "e", DetailsJSON: "f", LastSeenTurn: 1, Confidence: 1}},
		{PendingThread{HookType: "h", Description: "d", ThreadKey: "k"}, PendingThread{HookType: "h", Description: "d", ThreadKey: "k", ThreadType: "h", Title: "d"}},
		{PendingThread{ThreadKey: "k", HookMetadataJSON: "{"}, PendingThread{ThreadKey: "k", HookMetadataJSON: "{", Title: "k"}},
		{PendingThread{HookMetadataJSON: `{"title":7,"last_seen_turn":"x","confidence":[]}`}, PendingThread{HookMetadataJSON: `{"title":7,"last_seen_turn":"x","confidence":[]}`}},
		{PendingThread{HookMetadataJSON: `{"last_seen_turn":3.0,"confidence":1}`}, PendingThread{HookMetadataJSON: `{"last_seen_turn":3.0,"confidence":1}`, LastSeenTurn: 3, Confidence: 1}},
	} {
		hydratePendingThreadDerivedFields(&test.item)
		if test.item != test.want {
			t.Errorf("got %+v, want %+v", test.item, test.want)
		}
	}
}

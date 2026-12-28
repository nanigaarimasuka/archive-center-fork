package httpapi

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// uniqueSceneSourcesByKey is the plain form: every text is normalized.
func uniqueSceneSourcesByKey(values []referenceCoverageSceneSource) []referenceCoverageSceneSource {
	out := []referenceCoverageSceneSource{}
	seen := map[string]bool{}
	for _, value := range values {
		text := strings.TrimSpace(value.Text)
		key := value.Location + "|" + referenceCoverageNormalize(text)
		if text == "" || seen[key] {
			continue
		}
		seen[key] = true
		value.Text = text
		out = append(out, value)
	}
	return out
}

func TestReferenceCoverageUniqueSceneSourcesMatchesPlainForm(t *testing.T) {
	random := rand.New(rand.NewSource(1))
	texts := []string{"", " ", "Old Gate", "old gate!", "성문", " 성문. ", "...", "?!", "숲"}
	for i := 0; i < 2000; i++ {
		values := make([]referenceCoverageSceneSource, random.Intn(12))
		for n := range values {
			values[n] = referenceCoverageSceneSource{Location: fmt.Sprint(random.Intn(4)), Text: texts[random.Intn(len(texts))], TurnIndex: n}
		}
		if got, want := referenceCoverageUniqueSceneSources(values), uniqueSceneSourcesByKey(values); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func BenchmarkReferenceCoverageSceneContext(b *testing.B) {
	logs := make([]store.ChatLog, 3600)
	for i := range logs {
		logs[i] = store.ChatLog{ID: int64(i + 1), TurnIndex: i/2 + 1, Role: []string{"user", "assistant"}[i%2], Content: strings.Repeat("그 사람은 성문 앞에서 기다렸다. ", 100)}
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		buildReferenceCoverageSceneContext(logs, nil, nil, nil, 0)
	}
}

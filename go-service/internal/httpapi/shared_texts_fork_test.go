package httpapi

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// joinSharedTexts puts the shared texts back, as the plugin does.
func joinSharedTexts(value any, texts []string) any {
	switch typed := value.(type) {
	case map[string]any:
		if i, ok := typed[sharedTextRefKey].(float64); ok && len(typed) == 1 {
			return texts[int(i)]
		}
		for key, item := range typed {
			typed[key] = joinSharedTexts(item, texts)
		}
	case []any:
		for i, item := range typed {
			typed[i] = joinSharedTexts(item, texts)
		}
	}
	return value
}

func joinedSharedAnswer(t *testing.T, answer map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	decoded := map[string]any{}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	texts := []string{}
	for _, entry := range sliceFromAny(decoded[sharedTextsKey]) {
		if text, ok := entry.(string); ok {
			texts = append(texts, text)
			continue
		}
		text := ""
		for _, piece := range entry.([]any) {
			if i, ok := piece.(float64); ok {
				text += texts[int(i)]
			} else {
				text += piece.(string)
			}
		}
		texts = append(texts, text)
	}
	delete(decoded, sharedTextsKey)
	return joinSharedTexts(decoded, texts).(map[string]any)
}

func TestSharedTextsSendEveryLongTextOnce(t *testing.T) {
	first, second := strings.Repeat("첫째 기억. ", 200), strings.Repeat("둘째 기억. ", 300)
	whole := "[제목]\n" + first + "\n\n" + second
	answer := map[string]any{
		"plan": map[string]any{
			"final_text": whole, "main_text": whole, "short": "짧은 글",
			"classes": []map[string]any{{"key": "a", "text": first}, {"key": "b", "text": second}},
		},
		"lanes": []any{map[string]any{"text": first}, map[string]any{"text": "짧은 글"}, nil, 3},
		"alone": strings.Repeat("혼자 있는 글. ", 200),
	}
	before, _ := json.Marshal(answer)
	shared := withSharedTexts(answer)
	if after, _ := json.Marshal(answer); string(after) != string(before) {
		t.Fatal("the answer itself was modified")
	}
	raw, _ := json.Marshal(shared)
	for _, text := range []string{first, second} {
		encoded, _ := json.Marshal(text)
		if n := strings.Count(string(raw), strings.Trim(string(encoded), `"`)); n != 1 {
			t.Fatalf("a shared text is sent %d times", n)
		}
	}
	want := map[string]any{}
	if err := json.Unmarshal(before, &want); err != nil {
		t.Fatal(err)
	}
	if got := joinedSharedAnswer(t, shared); !reflect.DeepEqual(got, want) {
		t.Fatalf("the joined answer differs: %v", got)
	}
}

func TestSharedTextsLeaveShortAnswersAlone(t *testing.T) {
	answer := map[string]any{"a": "짧은 글", "b": "짧은 글"}
	if got := withSharedTexts(answer); !reflect.DeepEqual(got, answer) {
		t.Fatalf("a short answer changed: %v", got)
	}
}

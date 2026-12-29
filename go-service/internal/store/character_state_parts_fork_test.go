package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func observationList(count int) string {
	items := make([]string, count)
	for i := range items {
		items[i] = fmt.Sprintf(`{"trait_key":"trait %d","quote":"%s"}`, i, strings.Repeat("가\\\"[{,", 40))
	}
	return `{"dynamic":{"observations":[` + strings.Join(items, ",") + `]}}`
}

func TestCharacterStatesShareTheirParts(t *testing.T) {
	parts := map[string]string{}
	keep := func(hash, content string) { parts[hash] = content }
	stored := takeOutCharacterParts(observationList(100), keep)
	if len(stored) > len(observationList(100))/50 {
		t.Fatalf("stored %d bytes of %d", len(stored), len(observationList(100)))
	}
	before := len(parts)
	takeOutCharacterParts(observationList(101), keep)
	if len(parts) != before+1 {
		t.Fatalf("one more observation added %d parts", len(parts)-before)
	}
}

func TestCharacterPartsAreReadBackUnchanged(t *testing.T) {
	random := rand.New(rand.NewSource(1))
	var value func(depth int) any
	value = func(depth int) any {
		switch random.Intn(5) {
		case 0:
			return strings.Repeat("가\"\\{[,", random.Intn(60))
		case 1:
			return random.Intn(9)
		case 2:
			list := make([]any, random.Intn([]int{40, 30, 5, 3, 1}[depth]))
			for i := range list {
				list[i] = value(depth + 1)
			}
			return list
		default:
			object := map[string]any{}
			for range random.Intn(5 - depth) {
				object[fmt.Sprint("key ", random.Intn(20))] = value(depth + 1)
			}
			return object
		}
	}
	marked := 0
	for range 2000 {
		encoded, _ := json.Marshal(map[string]any{"first": value(0), "second": value(0)})
		text := string(encoded)
		if random.Intn(20) == 0 {
			text = text[:random.Intn(len(text))] // broken JSON stays as it is
		}
		parts := newCharacterStateParts(nil, "session")
		stored := takeOutCharacterParts(text, func(hash, content string) { parts.known[hash] = content })
		if stored != text {
			marked++
		}
		if err := parts.putBack(context.Background(), &stored); err != nil || stored != text {
			t.Fatalf("read back differently (%v): %.300q", err, text)
		}
	}
	if marked < 500 {
		t.Fatalf("only %d texts had parts", marked)
	}
}

func TestManualVoiceEditsStayReadableToSQL(t *testing.T) {
	text := `{"manual_overrides":{"principles":[{"text":"` + strings.Repeat("a", 400) + `"}]},"observed":{"notes":[{"text":"` + strings.Repeat("b", 400) + `"}]}}`
	stored := takeOutCharacterParts(text, func(string, string) {})
	if !strings.Contains(stored, strings.Repeat("a", 400)) || strings.Contains(stored, strings.Repeat("b", 400)) {
		t.Fatalf("stored = %s", stored)
	}
}

func TestMissingCharacterPartIsAnError(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	hash := characterPartHash("gone")
	mock.ExpectQuery("SELECT part_hash, content FROM character_state_parts").WithArgs("session", hash).
		WillReturnRows(sqlmock.NewRows([]string{"part_hash", "content"}))
	text := `{"a":[` + characterPartMarkStart + hash + characterPartMarkEnd + `]}`
	if err := newCharacterStateParts(db, "session").putBack(context.Background(), &text); err == nil {
		t.Fatal("a state with a missing part was read as if it were whole")
	}
}

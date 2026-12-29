package httpapi

import (
	"encoding/json"
	"testing"
	"time"
)

func TestExtractionStringFromAny(t *testing.T) {
	for _, test := range []struct {
		value any
		want  string
	}{
		{nil, ""}, {" a ", " a "}, {true, "true"}, {7, "7"}, {int64(9007199254740993), "9007199254740993"}, {json.Number("1.50"), "1.50"},
		{0.0, "0"}, {-1.5, "-1.5"}, {999999.0, "999999"}, {1000000.0, "1000000"}, {1234567.0, "1234567"}, {0.000001, "0.000001"},
		{2 * time.Second, "2s"}, {[]any{"a", 1}, "[a 1]"},
	} {
		if got := extractionStringFromAny(test.value); got != test.want {
			t.Errorf("%#v: %q, want %q", test.value, got, test.want)
		}
	}
}

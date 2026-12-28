package httpapi

import (
	"bufio"
	"encoding/json"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
)

// writeLargeJSON answers with the same bytes as writeJSON, but encodes the
// objects and lists in it part by part. writeJSON builds the whole answer in
// memory first, which for a session export is over 150 MB, and for a
// prepare-turn in debug mode took gigabytes.
func writeLargeJSON(w http.ResponseWriter, status int, object map[string]any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	out := bufio.NewWriterSize(w, 64<<10)
	if err := streamJSONObject(out, object); err != nil {
		// Part of the answer is sent, so it is left cut off, which no reader
		// takes for a complete export.
		slog.Error("http JSON response stream failed", "status", status, "error", err)
		return
	}
	out.WriteByte('\n')
	if err := out.Flush(); err != nil {
		slog.Warn("http JSON response not delivered", "status", status, "error", err)
	}
}

func streamJSONObject(out *bufio.Writer, object map[string]any) error {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	slices.Sort(keys) // the order encoding/json writes a map in
	separator := byte('{')
	for _, key := range keys {
		out.WriteByte(separator)
		separator = ','
		if err := writeJSONValue(out, key); err != nil {
			return err
		}
		out.WriteByte(':')
		if err := streamJSONValue(out, object[key]); err != nil {
			return err
		}
	}
	if len(keys) == 0 {
		out.WriteByte('{')
	}
	return out.WriteByte('}')
}

// streamJSONValue writes an object key by key, a list of structs, maps or
// mixed values item by item, and any other value at once.
func streamJSONValue(out *bufio.Writer, value any) error {
	if object, ok := value.(map[string]any); ok && object != nil {
		return streamJSONObject(out, object)
	}
	list := reflect.ValueOf(value)
	if list.Kind() != reflect.Slice || list.Len() == 0 || !streamsByItem(list.Type()) {
		return writeJSONValue(out, value)
	}
	separator := byte('[')
	for i := range list.Len() {
		out.WriteByte(separator)
		separator = ','
		if err := streamJSONValue(out, list.Index(i).Interface()); err != nil {
			return err
		}
	}
	return out.WriteByte(']')
}

func streamsByItem(list reflect.Type) bool {
	if list.Implements(reflect.TypeFor[json.Marshaler]()) {
		return false
	}
	kind := list.Elem().Kind()
	return kind == reflect.Struct || kind == reflect.Map || kind == reflect.Interface
}

func writeJSONValue(out *bufio.Writer, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = out.Write(encoded)
	return err
}

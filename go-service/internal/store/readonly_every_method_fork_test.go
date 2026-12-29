package store

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// Every read of a read-only store is the answer of the store behind it, and no
// write reaches that store.
func TestReadOnlyStoreForEveryMethod(t *testing.T) {
	broken := errors.New("broken")
	storeType := reflect.TypeFor[*readOnlyStore]()
	reads, writes := 0, 0
	for i := range storeType.NumMethod() {
		name := storeType.Method(i).Name
		if name == "Ping" || name == "Close" || name == "CountAuditLogs" {
			continue
		}
		read := false
		for _, prefix := range []string{"List", "Get", "Stats", "Latest", "Resolve", "Read"} {
			read = read || strings.HasPrefix(name, prefix)
		}
		if read {
			reads++
		} else {
			writes++
		}
		_, basic := reflect.TypeFor[Store]().MethodByName(name)
		ctx := context.WithValue(context.Background(), contextKey{}, name)
		for _, tc := range []struct {
			has  bool
			fail error
		}{{true, nil}, {true, broken}, {false, nil}} {
			if basic && !tc.has {
				continue // every store has it
			}
			calls := []everyCall{}
			var behind Store = &everyStore{name: "behind", err: tc.fail, calls: &calls}
			if !tc.has {
				behind = struct{ Store }{behind}
			}
			method := reflect.ValueOf(NewReadOnlyStore(behind)).MethodByName(name)
			in, sent := []reflect.Value{}, []any{}
			for i := range method.Type().NumIn() {
				arg := filled(method.Type().In(i), "sent")
				if i == 0 {
					arg = reflect.ValueOf(ctx)
				}
				in, sent = append(in, arg), append(sent, arg.Interface())
			}
			out := method.Call(in)
			err, _ := out[len(out)-1].Interface().(error)

			want, wantCalls := ErrNotEnabled, []everyCall{}
			if read && tc.has {
				want, wantCalls = tc.fail, []everyCall{{"behind", name, sent}}
			}
			if !errors.Is(err, want) || (want == nil) != (err == nil) {
				t.Errorf("%s %+v: error %v, want %v", name, tc, err, want)
			}
			if !reflect.DeepEqual(calls, wantCalls) {
				t.Errorf("%s %+v: calls %+v, want %+v", name, tc, calls, wantCalls)
			}
			if read && len(out) == 2 {
				value := reflect.Zero(out[0].Type())
				if want == nil {
					value = filled(out[0].Type(), "behind")
				}
				if !reflect.DeepEqual(out[0].Interface(), value.Interface()) {
					t.Errorf("%s %+v: result %+v", name, tc, out[0])
				}
			}
		}
	}
	if reads < 50 || writes < 60 {
		t.Fatalf("only %d reads and %d writes", reads, writes)
	}
}

func TestReadOnlyStoreCountsAuditLogs(t *testing.T) {
	broken := errors.New("broken")
	calls := []everyCall{}
	counting, failing := &everyStore{name: "behind", calls: &calls}, &everyStore{err: broken, calls: &calls}
	for _, tc := range []struct {
		behind Store
		want   int
		err    error
		asked  string
	}{
		{counting, len("behind"), nil, "CountAuditLogs"}, {failing, 0, broken, "CountAuditLogs"},
		{struct{ Store }{counting}, 1, nil, "ListAuditLogs"}, {struct{ Store }{failing}, 0, broken, "ListAuditLogs"},
	} {
		calls = nil
		got, err := NewReadOnlyStore(tc.behind).(AuditLogCounter).CountAuditLogs(context.Background(), "s", "kind")
		if got != tc.want || !errors.Is(err, tc.err) || len(calls) != 1 || calls[0].method != tc.asked {
			t.Errorf("%T: %d %v %+v", tc.behind, got, err, calls)
		}
	}
}

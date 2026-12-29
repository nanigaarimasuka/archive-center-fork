package store

import (
	"context"
	"reflect"
	"testing"
)

// Without a database every call of the store says so, or that its arguments are
// not enough; none crashes.
func TestMariaDBStoreWithoutDatabase(t *testing.T) {
	for _, st := range []*mariadbStore{nil, {}} {
		value := reflect.ValueOf(st)
		for i := range value.NumMethod() {
			name := value.Type().Method(i).Name
			method := value.Method(i)
			for _, argument := range []func(reflect.Type) reflect.Value{
				reflect.Zero, func(t reflect.Type) reflect.Value { return filled(t, "sent") },
			} {
				in := []reflect.Value{}
				for i := range method.Type().NumIn() {
					if method.Type().In(i) == reflect.TypeFor[context.Context]() {
						in = append(in, reflect.ValueOf(context.Background()))
					} else {
						in = append(in, argument(method.Type().In(i)))
					}
				}
				func() {
					defer func() {
						if panicked := recover(); panicked != nil {
							t.Errorf("%s: panic: %v", name, panicked)
						}
					}()
					do := method.Call
					if method.Type().IsVariadic() {
						do = method.CallSlice
					}
					out := do(in)
					if len(out) == 0 {
						return
					}
					last := out[len(out)-1]
					if last.Type() == reflect.TypeFor[error]() && last.IsNil() && name != "Close" && name != "Ping" {
						t.Errorf("%s says it worked", name)
					}
				}()
			}
		}
	}
}

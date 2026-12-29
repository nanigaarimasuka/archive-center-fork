package parallel

import (
	"errors"
	"io"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func explode(cause any) { panic(cause) }

func TestCatch(t *testing.T) {
	ran := false
	if caught := Catch(func() { ran = true }); caught != nil || !ran {
		t.Errorf("caught %v, ran %v", caught, ran)
	}
	caught := Catch(func() { explode("broken") })
	if caught == nil || caught.Cause != "broken" || caught.Error() != "panic: broken" || caught.Unwrap() != nil || !strings.Contains(caught.Stack, "parallel.explode") {
		t.Errorf("caught %+v", caught)
	}
	if again := Catch(func() { panic(caught) }); again != caught {
		t.Errorf("raised again: %+v", again)
	}
	if caught := Catch(func() { explode(io.EOF) }); !errors.Is(caught, io.EOF) {
		t.Errorf("an error: %v", caught)
	}
	var none []int
	var outside runtime.Error
	if caught := Catch(func() { none[len(none)]++ }); !errors.As(caught, &outside) {
		t.Errorf("outside a list: %v", caught)
	}
	if caught := Catch(func() { panic(nil) }); caught == nil {
		t.Error("panic(nil) went by unseen")
	}
}

func TestGroup(t *testing.T) {
	var group Group
	group.Wait() // Nothing to wait for.
	var done atomic.Int64
	for range 100 {
		group.Go(func() { done.Add(1) })
	}
	if group.Wait(); done.Load() != 100 {
		t.Errorf("%d of 100 were done", done.Load())
	}

	// The others are still waited for, and the panic arrives at the waiter.
	var broken Group
	release := make(chan struct{})
	for i := range 10 {
		broken.Go(func() {
			if i == 3 {
				defer close(release)
				explode("broken")
			}
			<-release
			done.Add(1)
		})
	}
	caught := Catch(broken.Wait)
	if caught == nil || caught.Cause != "broken" || !strings.Contains(caught.Stack, "parallel.explode") || done.Load() != 109 {
		t.Errorf("caught %+v after %d", caught, done.Load())
	}
	if again := Catch(broken.Wait); again != caught {
		t.Errorf("waiting again: %v", again)
	}
}

// Package parallel runs work on goroutines of its own without letting a panic
// there end the whole program, as Go does when nothing in that goroutine
// recovers it.
package parallel

import (
	"fmt"
	"runtime/debug"
	"sync"
)

// Panic is a panic that was caught in a goroutine, with the place it came from.
type Panic struct {
	Cause any
	Stack string
}

func (p *Panic) Error() string { return fmt.Sprintf("panic: %v", p.Cause) }

// Unwrap returns the cause if it is an error.
func (p *Panic) Unwrap() error {
	err, _ := p.Cause.(error)
	return err
}

// Catch runs work and returns its panic, or nil. Use it where nobody waits for
// the goroutine: the caller has to report the panic.
func Catch(work func()) (caught *Panic) {
	defer func() {
		switch cause := recover().(type) {
		case nil:
		case *Panic: // Raised again by Wait; the first place is the useful one.
			caught = cause
		default:
			caught = &Panic{Cause: cause, Stack: string(debug.Stack())}
		}
	}()
	work()
	return nil
}

// Group runs functions beside each other. The zero value is ready for use.
type Group struct {
	running sync.WaitGroup
	mu      sync.Mutex
	first   *Panic
}

// Go runs work on a goroutine.
func (g *Group) Go(work func()) {
	g.running.Go(func() {
		if caught := Catch(work); caught != nil {
			g.mu.Lock()
			defer g.mu.Unlock()
			if g.first == nil {
				g.first = caught
			}
		}
	})
}

// Wait waits for all functions. If one of them panicked, Wait panics in its
// place: within a request, the HTTP server then ends only that request.
func (g *Group) Wait() {
	g.running.Wait()
	g.mu.Lock()
	first := g.first
	g.mu.Unlock()
	if first != nil {
		panic(first)
	}
}

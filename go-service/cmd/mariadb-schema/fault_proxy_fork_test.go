package main

import (
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
)

// faultProxy stands between a store and the database server. It can make one
// chosen statement fail, as a server error, or a COMMIT, as a lost connection.
type faultProxy struct {
	server   string
	listener net.Listener

	mu     sync.Mutex
	failAt int // The number of the statement to fail, 0 for none.
	seen   []string
	failed string // The statement that failed.
}

func newFaultProxy(t *testing.T, server string) *faultProxy {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &faultProxy{server: server, listener: listener}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go p.serve(client)
		}
	}()
	return p
}

// arm starts counting anew and fails the statement with this number.
func (p *faultProxy) arm(failAt int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.failAt, p.seen, p.failed = failAt, nil, ""
}

func (p *faultProxy) result() (seen []string, failed string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.seen), p.failed
}

func (p *faultProxy) fails(statement string) bool {
	// The driver's own, and what cleans up after a failure.
	for _, prefix := range []string{"SELECT @@", "SET ", "ROLLBACK"} {
		if strings.HasPrefix(statement, prefix) {
			return false
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seen = append(p.seen, statement)
	if len(p.seen) != p.failAt {
		return false
	}
	p.failed = statement
	return true
}

func (p *faultProxy) serve(client net.Conn) {
	defer client.Close()
	server, err := net.Dial("tcp", p.server)
	if err != nil {
		return
	}
	defer server.Close()
	go func() {
		_, _ = io.Copy(client, server)
		client.Close()
	}()
	header := make([]byte, 4)
	for {
		if _, err := io.ReadFull(client, header); err != nil {
			return
		}
		body := make([]byte, int(header[0])|int(header[1])<<8|int(header[2])<<16)
		if _, err := io.ReadFull(client, body); err != nil {
			return
		}
		const query = 3
		if header[3] == 0 && len(body) > 0 && body[0] == query && p.fails(strings.TrimSpace(string(body[1:]))) {
			if strings.HasPrefix(string(body[1:]), "COMMIT") {
				return // The server undoes the transaction.
			}
			message := "#HY000injected fault"
			answer := append([]byte{byte(3 + len(message)), 0, 0, 1, 0xff, 0x51, 0x04}, message...)
			if _, err := client.Write(answer); err != nil {
				return
			}
			continue
		}
		if _, err := server.Write(append(header, body...)); err != nil {
			return
		}
		header = make([]byte, 4)
	}
}

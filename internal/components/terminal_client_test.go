package components

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

// terminalPageFixture serves a session's socket the way serveTerminalWS does.
func terminalPageFixture(t *testing.T) (*TerminalSession, func() *websocket.Conn) {
	t.Helper()
	s := &TerminalSession{ID: "app", clients: make(map[*terminalClient]bool)}
	server := httptest.NewServer(websocket.Handler(func(conn *websocket.Conn) {
		client := newTerminalClient(conn)
		s.addClient(client)
		defer client.stop()
		defer s.removeClient(client)
		var message []byte
		for websocket.Message.Receive(conn, &message) == nil {
		}
	}))
	t.Cleanup(server.Close)
	dial := func() *websocket.Conn {
		conn, err := websocket.Dial("ws"+strings.TrimPrefix(server.URL, "http"), "", server.URL)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		deadline := time.Now().Add(5 * time.Second)
		for {
			s.mu.Lock()
			count := len(s.clients)
			s.mu.Unlock()
			if count > 0 || time.Now().After(deadline) {
				return conn
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	return s, dial
}

func clientCount(s *TerminalSession) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.clients)
}

// A page that stops reading is dropped; the terminal's output goes on.
func TestSlowTerminalPageIsDropped(t *testing.T) {
	s, dial := terminalPageFixture(t)
	dial() // never reads
	chunk := strings.Repeat("x", terminalOutputMaxBatch)
	started := time.Now()
	for range 2 * terminalClientQueue {
		s.broadcastOutput([]byte(chunk))
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("output waited %v for a page that does not read", elapsed)
	}
	if clientCount(s) != 0 {
		t.Fatal("a page that fell behind is still attached")
	}
}

// The exit message reaches the page before its socket closes.
func TestTerminalExitReachesPage(t *testing.T) {
	s, dial := terminalPageFixture(t)
	conn := dial()
	s.broadcast(terminalWSMessage{Type: "exit", Code: 3})
	s.close(false)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		var frame []byte
		if err := websocket.Message.Receive(conn, &frame); err != nil {
			t.Fatalf("socket closed before the exit message: %v", err)
		}
		var message terminalWSMessage
		if json.Unmarshal(frame, &message) == nil && message.Type == "exit" {
			if message.Code != 3 {
				t.Fatalf("exit code %d", message.Code)
			}
			return
		}
	}
}

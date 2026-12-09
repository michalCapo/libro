//go:build !windows

package components

import (
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

// A desktop window and a phone show one terminal; the one used last sets its size.
func TestTerminalSizeFollowsLastUsedClient(t *testing.T) {
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skip("no pty:", err)
	}
	t.Cleanup(func() { _ = ptmx.Close(); _ = tty.Close() })
	desktop, phone := &terminalClient{}, &terminalClient{}
	s := &TerminalSession{ptyFile: ptmx, Writable: true, clients: map[*terminalClient]bool{desktop: true, phone: true}}
	expect := func(step string, cols, rows int) {
		t.Helper()
		gotRows, gotCols, err := pty.Getsize(ptmx)
		if err != nil || gotCols != cols || gotRows != rows {
			t.Fatalf("%s: size %dx%d (%v), want %dx%d", step, gotCols, gotRows, err, cols, rows)
		}
	}
	s.handleMessage(desktop, terminalWSMessage{Type: "resize", Cols: 120, Rows: 40})
	expect("desktop opens", 120, 40)
	s.handleMessage(phone, terminalWSMessage{Type: "resize", Cols: 45, Rows: 30})
	expect("phone opens", 45, 30)
	s.handleInputBytes(desktop, []byte("x"))
	expect("desktop types", 120, 40)
	s.handleMessage(phone, terminalWSMessage{Type: "input", Data: "y"})
	expect("phone types", 45, 30)
	s.handleInputBytes(desktop, []byte("\x1b[12;1R"))
	expect("desktop answers a cursor query", 45, 30)
	if s.acceptInput(desktop, []byte("\x1b[?1;2c")) || !s.acceptInput(phone, []byte("\x1b]11;rgb:0000/0000/0000\x1b\\")) {
		t.Fatal("only the size owner's terminal replies may reach the process")
	}
	s.removeClient(phone)
	expect("phone leaves", 120, 40)
}

// A page that opens a terminal running a full-screen program makes it draw
// again, even when the page has the terminal's size already.
func TestNewPageRedrawsFullScreenProgram(t *testing.T) {
	tm := NewTerminalManager()
	t.Cleanup(tm.StopAll)
	s, err := tm.StartWithEnvironment("screen", `sh -c "printf '\033[?1049h'; trap 'printf redraw' WINCH; while :; do sleep 0.1; done"`, t.TempDir(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	waitFor := func(step string, done func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !done() {
			if time.Now().After(deadline) {
				output, _ := tm.Logs("screen", 0)
				t.Fatalf("%s; output %q", step, output)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	waitFor("program did not enter the full screen", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.altScreen
	})
	redraws := func(want int) {
		t.Helper()
		waitFor("program did not draw again", func() bool {
			output, _ := tm.Logs("screen", 0)
			return strings.Count(output, "redraw") >= want
		})
	}
	open := func() {
		// Messages to the page wait in its queue; nothing reads them.
		page := &terminalClient{frames: make(chan any, 1<<16)}
		s.mu.Lock()
		s.clients[page] = true
		s.mu.Unlock()
		t.Cleanup(func() { s.removeClient(page) })
		s.useClientSize(page, 100, 30)
	}
	open()
	redraws(1)
	// The second page has the size the terminal has already.
	open()
	redraws(2)
}

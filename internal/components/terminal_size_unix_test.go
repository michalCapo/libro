//go:build !windows

package components

import (
	"testing"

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

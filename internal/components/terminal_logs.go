package components

import "sync"

const terminalLogLimit = 4 * 1024 * 1024

// terminalReplayLimit bounds the output a reconnecting browser receives at once.
const terminalReplayLimit = 512 * 1024

// terminalLog keeps the newest terminalLogLimit bytes. Once full, data is a ring
// whose oldest byte is at start, so new output never shifts the whole log.
type terminalLog struct {
	managed   *managedTerminal
	mu        sync.Mutex
	data      []byte
	start     int
	truncated bool
	urls      terminalURLs
}

func (l *terminalLog) append(data []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.appendLocked(data)
}

func (l *terminalLog) appendLocked(data []byte) {
	l.urls.append(data)
	if len(data) >= terminalLogLimit {
		l.truncated = l.truncated || len(l.data)+len(data) > terminalLogLimit
		l.data = append(l.data[:0], data[len(data)-terminalLogLimit:]...)
		l.start = 0
		return
	}
	if room := terminalLogLimit - len(l.data); room > 0 {
		n := min(room, len(data))
		l.data = append(l.data, data[:n]...)
		data = data[n:]
	}
	if len(data) > 0 {
		l.truncated = true
	}
	for len(data) > 0 {
		n := copy(l.data[l.start:], data)
		l.start = (l.start + n) % len(l.data)
		data = data[n:]
	}
}

// tailLocked returns the newest limit bytes in order, or all of them when limit is 0.
func (l *terminalLog) tailLocked(limit int) []byte {
	if limit <= 0 || limit > len(l.data) {
		limit = len(l.data)
	}
	out := make([]byte, 0, limit)
	older, newer := l.data[l.start:], l.data[:l.start]
	skip := len(l.data) - limit
	if skip < len(older) {
		out = append(out, older[skip:]...)
		return append(out, newer...)
	}
	return append(out, newer[skip-len(older):]...)
}

// Logs returns recent combined PTY output, retained until Stop or a new launch.
// MaxBytes keeps only the newest bytes when positive; truncated reports dropped output.
func (tm *TerminalManager) Logs(id string, maxBytes int) (string, bool) {
	tm.mu.Lock()
	log := tm.logs[id]
	tm.mu.Unlock()
	if log == nil {
		return "", false
	}
	log.mu.Lock()
	defer log.mu.Unlock()
	output := log.tailLocked(maxBytes)
	return string(output), log.truncated || len(output) < len(log.data)
}

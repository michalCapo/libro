package libro

import (
	"time"

	"libro/internal/components"
)

// terminalManager is the terminal API the server uses. The holder process runs
// the real manager (components.TerminalManager) and the server reaches it over
// holderTerminals, so terminals keep running while the server is replaced.
// logsTail is how much recent output a logs request returns.
const logsTail = 64 << 10

type terminalManager interface {
	Generation() uint64
	StartWithEnvironment(appID, command, cwd string, writable bool, environment []string) (*components.TerminalSession, error)
	StartWithSessionReporter(generation uint64, appID, command, cwd string, writable bool, environment []string, reportSession func(string)) (*components.TerminalSession, error)
	StartManaged(generation uint64, id, command, cwd, logPath string, environment []string, sensitive ...string) (*components.TerminalSession, error)
	Stop(appID string)
	StopSession(s *components.TerminalSession)
	StopAll()
	Resume()
	IsRunning(id string) bool
	Running() []string
	AgentSession(id string) (string, bool)
	AgentStatus(id string) string
	// Statuses maps every running terminal to its agent status in one call.
	Statuses() map[string]string
	// Logs returns at most maxBytes of the newest output; truncated reports dropped output.
	Logs(id string, maxBytes int) (string, bool)
	ManagedStatus(id string, stall time.Duration) (components.ManagedStatus, bool)
	InterruptManaged(id string)
	LocalURLs(id string) []string
	AgentStatusSignal() <-chan struct{}
	AgentTitleSignal() <-chan struct{}
	TakeAgentTitles() []components.AgentTitle
}

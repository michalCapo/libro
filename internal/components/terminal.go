package components

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/creack/pty"
	r "github.com/michalCapo/g-sui/ui"
	"golang.org/x/net/websocket"
)

// WatchGnomeTheme starts a background goroutine that calls onChange every
// time GNOME's color-scheme setting flips between light and dark variants.
// No-op if gsettings is unavailable (non-GNOME desktops). Stop ends the
// gsettings process and waits for it, so a replaced server leaves none behind.
func WatchGnomeTheme(onChange func()) (stop func()) {
	stop = func() {}
	if _, err := exec.LookPath("gsettings"); err != nil {
		return stop
	}
	cmd := exec.Command("gsettings", "monitor", "org.gnome.desktop.interface", "color-scheme")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		log.Printf("terminal theme watcher: stdout pipe failed: %v", err)
		return stop
	}
	if err := cmd.Start(); err != nil {
		log.Printf("terminal theme watcher: start failed: %v", err)
		return stop
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			n, err := stdout.Read(buf)
			if n > 0 {
				onChange()
			}
			if err != nil {
				return
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = cmd.Process.Kill()
			<-done
			_ = cmd.Wait()
		})
	}
}

// userShell returns the user's $SHELL if set and available, otherwise "bash".
func userShell() string {
	if sh := os.Getenv("SHELL"); sh != "" {
		if _, err := exec.LookPath(sh); err == nil {
			return sh
		}
	}
	return "bash"
}

// ShellCommand runs command once in the user's login shell, without a terminal.
// It is not interactive, so rc-file banners do not end up in its output.
func ShellCommand(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, userShell(), "-lc", command)
}

// ShellPath returns PATH as set by the interactive login shell that terminals
// start. Rc files such as ~/.bashrc often add folders (~/bin) that Libro lacks
// when started from the desktop. It is empty when the shell fails.
func ShellPath() string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, userShell(), "-lic", "env")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	path := ""
	for line := range strings.Lines(string(out)) {
		if value, ok := strings.CutPrefix(strings.TrimRight(line, "\r\n"), "PATH="); ok {
			path = value
		}
	}
	return path
}

// UserShellBase returns the basename of the user's shell (e.g. "zsh", "fish").
func UserShellBase() string {
	return filepath.Base(userShell())
}

// ShellQuote escapes a string for safe use as a single shell argument.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

// CommandWithFile appends a local path as one shell argument.
func CommandWithFile(command, path string) string {
	return command + " " + ShellQuote(path)
}

// ErrTerminalsStopped is returned for launches between StopAll and Resume,
// and for launches asked for before the last StopAll.
var ErrTerminalsStopped = errors.New("terminals are stopped")

// TerminalManager manages native PTY-backed terminal sessions.
type TerminalManager struct {
	mu           sync.Mutex
	sessions     map[string]*TerminalSession
	logs         map[string]*terminalLog
	replayOutput bool       // replay recent output when a browser reconnects
	launchMu     sync.Mutex // serializes launches with StopAll
	stopped      bool       // set by StopAll, guarded by launchMu
	stops        uint64     // StopAll count, guarded by launchMu
	runs         uint64     // launches, guarded by launchMu
	titleMu      sync.Mutex
	titles       []AgentTitle // waiting for TakeAgentTitles, in order
	titleSignal  chan struct{}
	statusSignal chan struct{}
}

// AgentTitle is a description an agent gave its terminal. An empty Title
// clears the description; Fallback marks a first prompt.
type AgentTitle struct {
	AppID    string
	Title    string
	Fallback bool
}

// TerminalSession is one PTY process plus its connected browser clients.
type TerminalSession struct {
	ID       string
	AppID    string
	Command  string
	Cwd      string
	Writable bool
	// Run identifies this launch; a later launch with the same ID has another.
	Run uint64

	cmd         *exec.Cmd
	ptyFile     *os.File
	outputDone  chan struct{}
	processDone chan struct{}

	mu                 sync.Mutex
	clients            map[*terminalClient]bool
	closed             bool
	log                *terminalLog
	pendingOutput      []byte // startup output retained until the first client connects
	replayOutput       bool
	connected          bool
	cols               uint16
	rows               uint16
	sizeOwner          *terminalClient // the client whose size the PTY has
	sizeUses           uint64          // counts size claims, to find the client used last
	activity           *agentActivity
	agentStatus        string
	agentSessionID     string
	codexSessionPrefix string
	agentTitle         string
	agentPrompts       []string
	promptLog          promptLog
	titlePriority      int
	titleCleared       bool // replay the clear to clients that missed it
	reportSession      func(string)
	queueTitle         func(AgentTitle)
	statusChanged      func()
	agentWorked        bool
	agentEnded         bool
	codexReported      string // last Codex title state, before waiting for spawned agents
	codexWaiting       bool
	agentMu            sync.Mutex
	processStatus      string
	managed            *managedTerminal
	altScreen          bool   // a full-screen program shows; guarded by mu
	screenTail         []byte // end of the last read, for split sequences; readLoop only
}

// terminalWriteTimeout drops a page that stops reading, such as a phone whose
// connection hangs, so it does not hold up output to the other pages.
const terminalWriteTimeout = 10 * time.Second

type terminalClient struct {
	conn   *websocket.Conn
	frames chan any // text (string) and binary ([]byte) messages, in order
	done   chan struct{}
	mu     sync.Mutex
	closed bool        // frames is closed; guarded by mu
	abort  atomic.Bool // the page fell behind; queued messages are dropped
	// cols, rows and used (the session's sizeUses when it last set the size)
	// are guarded by the session's mu.
	cols, rows uint16
	used       uint64
}

// terminalClientQueue bounds the messages waiting for one page. A page that
// falls this far behind is dropped and reconnects, so it never holds up the
// terminal's process or the other pages.
const terminalClientQueue = 256

// terminalRedrawDelay separates the two size changes that make a full-screen
// program draw again.
const terminalRedrawDelay = 50 * time.Millisecond

func newTerminalClient(conn *websocket.Conn) *terminalClient {
	c := &terminalClient{conn: conn, frames: make(chan any, terminalClientQueue), done: make(chan struct{})}
	go c.writeLoop()
	return c
}

func (c *terminalClient) writeLoop() {
	defer close(c.done)
	for frame := range c.frames {
		if c.abort.Load() {
			break
		}
		_ = c.conn.SetWriteDeadline(time.Now().Add(terminalWriteTimeout))
		if err := websocket.Message.Send(c.conn, frame); err != nil {
			break
		}
	}
	_ = c.conn.Close()
	for range c.frames {
	}
}

var errTerminalClientGone = errors.New("terminal page is gone or fell behind")

// queue never waits for the page.
func (c *terminalClient) queue(frame any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errTerminalClientGone
	}
	select {
	case c.frames <- frame:
		return nil
	default:
		// Closing the socket would wait for a write in progress; an expired
		// deadline ends that write, and the writer closes the socket.
		c.abort.Store(true)
		c.closed = true
		close(c.frames)
		_ = c.conn.SetWriteDeadline(time.Now())
		return errTerminalClientGone
	}
}

// finish lets the writer send what is queued, such as the exit message, and
// close the socket; a page that does not take it in time is cut off.
func (c *terminalClient) finish() {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		close(c.frames)
	}
	c.mu.Unlock()
	go func() {
		select {
		case <-c.done:
		case <-time.After(terminalWriteTimeout):
			c.abort.Store(true)
			_ = c.conn.SetWriteDeadline(time.Now())
		}
	}()
}

// stop ends the writer once the page has left.
func (c *terminalClient) stop() {
	c.finish()
	<-c.done
}

type terminalWSMessage struct {
	Type    string `json:"type"`
	Data    string `json:"data,omitempty"`
	Cols    uint16 `json:"cols,omitempty"`
	Rows    uint16 `json:"rows,omitempty"`
	Code    int    `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	// Fallback marks a first-prompt title that must not replace a saved name.
	Fallback bool `json:"fallback,omitempty"`
	// Prompts lists the user's prompts in the agent's current session.
	Prompts []string `json:"prompts,omitempty"`
}

// terminalBinaryDataFrame prefixes binary WebSocket payloads that carry raw
// terminal bytes. Control messages stay JSON text, but PTY input/output use
// this fast path to avoid JSON marshal/parse on every keystroke and echo.
const terminalBinaryDataFrame byte = 0

const (
	// Coalesce PTY bursts into fewer WebSocket frames. A tiny delay keeps
	// keystroke echo responsive while avoiding thousands of sends during
	// full-screen TUI redraws, grep output, or large pastes.
	terminalOutputFlushDelay       = time.Millisecond
	terminalOutputExitFlushTimeout = 75 * time.Millisecond
	terminalOutputMaxBatch         = 64 * 1024
	terminalOutputQueueSize        = 128
)

// NewTerminalManager creates a PTY terminal manager.
func NewTerminalManager() *TerminalManager {
	return &TerminalManager{sessions: make(map[string]*TerminalSession), logs: make(map[string]*terminalLog), titleSignal: make(chan struct{}, 1), statusSignal: make(chan struct{}, 1)}
}

// AgentStatusSignal receives after an agent's status changed or its terminal
// ended; AgentStatus has the new state. Changes in a row arrive as one signal.
func (tm *TerminalManager) AgentStatusSignal() <-chan struct{} {
	return tm.statusSignal
}

func (tm *TerminalManager) agentStatusChanged() {
	select {
	case tm.statusSignal <- struct{}{}:
	default:
	}
}

// AgentTitleSignal receives when TakeAgentTitles has titles, also from
// terminals no browser shows.
func (tm *TerminalManager) AgentTitleSignal() <-chan struct{} {
	return tm.titleSignal
}

// TakeAgentTitles returns the titles agents gave their terminals since the
// last call, in order. A browser connecting to a terminal repeats its title.
func (tm *TerminalManager) TakeAgentTitles() []AgentTitle {
	tm.titleMu.Lock()
	defer tm.titleMu.Unlock()
	titles := tm.titles
	tm.titles = nil
	return titles
}

// queueAgentTitle never waits for the reader, which takes the workspace lock
// while terminal callers hold their own locks.
func (tm *TerminalManager) queueAgentTitle(title AgentTitle) {
	tm.titleMu.Lock()
	tm.titles = append(tm.titles, title)
	tm.titleMu.Unlock()
	select {
	case tm.titleSignal <- struct{}{}:
	default:
	}
}

// SetReplayOutput enables bounded recent output replay for frontend reconnects.
func (tm *TerminalManager) SetReplayOutput(enabled bool) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	tm.replayOutput = enabled
	for _, session := range tm.sessions {
		session.mu.Lock()
		session.replayOutput = enabled
		session.mu.Unlock()
	}
}

// StartWithEnvironment launches a PTY session with additional environment
// variables. Entries override variables inherited from Libro.
func (tm *TerminalManager) StartWithEnvironment(appID, command, cwd string, writable bool, environment []string) (*TerminalSession, error) {
	return tm.startTerminal(tm.Generation(), appID, command, cwd, writable, environment, nil, nil)
}

// StartWithSessionReporter reports agent session IDs before the terminal closes.
// It fails when StopAll ran after Generation returned generation.
func (tm *TerminalManager) StartWithSessionReporter(generation uint64, appID, command, cwd string, writable bool, environment []string, reportSession func(string)) (*TerminalSession, error) {
	return tm.startTerminal(generation, appID, command, cwd, writable, environment, reportSession, nil)
}

// Generation changes on every StopAll. Capture it before slow launch work.
func (tm *TerminalManager) Generation() uint64 {
	tm.launchMu.Lock()
	defer tm.launchMu.Unlock()
	return tm.stops
}

func (tm *TerminalManager) startTerminal(generation uint64, appID, command, cwd string, writable bool, environment []string, reportSession func(string), managed *managedTerminal) (*TerminalSession, error) {
	tm.launchMu.Lock()
	defer tm.launchMu.Unlock()
	if tm.stopped || generation != tm.stops {
		return nil, ErrTerminalsStopped
	}
	if appID == "" {
		return nil, fmt.Errorf("empty terminal id")
	}
	// Never fall back to the home folder: agents there can read everything.
	if cwd == "" {
		cwd = "/"
	}
	if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs
	}

	tm.mu.Lock()
	if existing := tm.sessions[appID]; existing != nil && !existing.isClosed() {
		tm.mu.Unlock()
		return existing, nil
	}
	tm.mu.Unlock()

	tm.runs++
	shell := userShell()
	launchCommand, activity, err := prepareAgentActivity(command)
	if err != nil {
		return nil, fmt.Errorf("prepare agent activity: %w", err)
	}
	cmd := terminalCommand(launchCommand, shell)
	if managed != nil {
		// Lifecycle integrations end with an OSC marker; retain the agent's exit code.
		launchCommand = strings.TrimSuffix(launchCommand, agentExitMarker)
		cmd = exec.Command("bash", "--noprofile", "--norc", "-c", launchCommand)
		environment = append(environment, "BASH_ENV=", "ENV=")
	}
	cmd.Dir = cwd
	// LIBRO_PANEL_ID lets tools such as libro open act beside this panel.
	environment = append(environment, "TERM=xterm-256color", "COLORTERM=truecolor", "LIBRO_PANEL_ID="+appID)
	if executable, err := os.Executable(); err == nil {
		environment = append(environment, "LIBRO_BIN="+executable)
	}
	cmd.Env = mergeEnvironment(os.Environ(), environment)
	if activity != nil {
		cmd.Env = append(cmd.Env, activity.env...)
		for _, value := range cmd.Env {
			if home, ok := strings.CutPrefix(value, "CODEX_HOME="); ok {
				activity.codexHome = home
			}
		}
	}

	ptyFile, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 100, Rows: 30})
	if err != nil {
		activity.cleanup()
		return nil, fmt.Errorf("failed to start PTY: %w", err)
	}

	s := &TerminalSession{
		ID:            appID,
		AppID:         appID,
		Run:           tm.runs,
		queueTitle:    tm.queueAgentTitle,
		statusChanged: tm.agentStatusChanged,
		Command:       command,
		Cwd:           cwd,
		Writable:      writable,
		cmd:           cmd,
		ptyFile:       ptyFile,
		outputDone:    make(chan struct{}),
		processDone:   make(chan struct{}),
		clients:       make(map[*terminalClient]bool),
		cols:          100,
		rows:          30,
		activity:      activity,
		agentStatus:   "idle",
		reportSession: reportSession,
		managed:       managed,
	}

	tm.mu.Lock()
	s.replayOutput = tm.replayOutput
	s.log = &terminalLog{managed: managed}
	tm.logs[appID] = s.log
	tm.sessions[appID] = s
	tm.mu.Unlock()

	if managed == nil {
		log.Printf("terminal started for app %s (writable=%v): %s", appID, writable, command)
	}
	go tm.readLoop(s)
	go tm.waitLoop(s)
	go s.watchAgentActivity()
	go s.watchProcessActivity()
	return s, nil
}

func mergeEnvironment(base, overrides []string) []string {
	lastOverride := make(map[string]int, len(overrides))
	for i, entry := range overrides {
		if name, _, ok := strings.Cut(entry, "="); ok {
			lastOverride[name] = i
		}
	}
	result := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		name, _, ok := strings.Cut(entry, "=")
		if !ok {
			result = append(result, entry)
			continue
		}
		if _, replaced := lastOverride[name]; !replaced {
			result = append(result, entry)
		}
	}
	for i, entry := range overrides {
		name, _, ok := strings.Cut(entry, "=")
		if !ok || lastOverride[name] == i {
			result = append(result, entry)
		}
	}
	return result
}

// The shell stays alive after commands finish, so session existence is not activity.
func (s *TerminalSession) watchProcessActivity() {
	ticker := time.NewTicker(processActivityInterval())
	defer ticker.Stop()
	for {
		status := "idle"
		if terminalHasChildren(s.cmd.Process.Pid) {
			status = "running"
		}
		s.mu.Lock()
		changed := s.processStatus != status
		s.processStatus = status
		s.mu.Unlock()
		if changed {
			s.broadcast(terminalWSMessage{Type: "process-status", Data: status})
		}
		select {
		case <-s.processDone:
			return
		case <-ticker.C:
		}
	}
}

func terminalCommand(command, shell string) *exec.Cmd {
	if strings.TrimSpace(command) == "" {
		return exec.Command(shell)
	}
	// Interactive, like a shell where the user types the command, so rc files
	// that stop early for non-interactive shells still export provider keys.
	return exec.Command(shell, "-lic", terminalShellScript(command, shell))
}

// BundledToolsDir holds tools shipped with Libro. Terminal commands append it
// to PATH after login files run, because some (Debian's /etc/profile) reset PATH.
var BundledToolsDir string

func terminalShellScript(command, shell string) string {
	script := command + "; exec " + ShellQuote(shell)
	if BundledToolsDir == "" {
		return script
	}
	switch filepath.Base(shell) {
	case "bash", "zsh", "sh", "dash", "ksh", "mksh":
		return `PATH="$PATH":` + ShellQuote(BundledToolsDir) + "; " + script
	case "fish":
		return "set -gx PATH $PATH " + ShellQuote(BundledToolsDir) + "; " + script
	}
	return script
}

func (tm *TerminalManager) readLoop(s *TerminalSession) {
	chunks := make(chan []byte, terminalOutputQueueSize)
	go func() {
		s.outputLoop(chunks)
		close(s.outputDone)
	}()
	defer close(chunks)

	buf := make([]byte, 32*1024)
	for {
		n, err := s.ptyFile.Read(buf)
		if n > 0 {
			s.trackScreen(buf[:n])
			s.activity.output(buf[:n], s.setAgentStatus)
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			if s.managed != nil {
				s.managed.touch()
				chunk = s.managed.redactor.feed(chunk, false)
			}
			chunks <- chunk
		}
		if err != nil {
			if s.managed != nil {
				chunks <- s.managed.redactor.feed(nil, true)
			}
			if err != io.EOF && !s.isClosed() {
				log.Printf("terminal read failed for app %s: %v", s.ID, err)
			}
			return
		}
	}
}

var (
	altScreenEnter = [][]byte{[]byte("\x1b[?1049h"), []byte("\x1b[?1047h"), []byte("\x1b[?47h")}
	altScreenLeave = [][]byte{[]byte("\x1b[?1049l"), []byte("\x1b[?1047l"), []byte("\x1b[?47l")}
)

// trackScreen notes whether a full-screen program (vim, top) shows: such a
// program draws its screen once, so a newly opened page needs a redraw.
func (s *TerminalSession) trackScreen(data []byte) {
	text := data
	if len(s.screenTail) > 0 {
		text = append(s.screenTail, data...)
	}
	last := func(sequences [][]byte) int {
		at := -1
		for _, sequence := range sequences {
			at = max(at, bytes.LastIndex(text, sequence))
		}
		return at
	}
	if enter, leave := last(altScreenEnter), last(altScreenLeave); enter >= 0 || leave >= 0 {
		s.mu.Lock()
		s.altScreen = enter > leave
		s.mu.Unlock()
	}
	s.screenTail = append(s.screenTail[:0], text[max(0, len(text)-7):]...)
}

func (s *TerminalSession) outputLoop(chunks <-chan []byte) {
	var batch []byte
	var timer *time.Timer
	var timerC <-chan time.Time

	stopTimer := func() {
		if timer == nil {
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer = nil
		timerC = nil
	}
	startTimer := func() {
		if timer != nil {
			return
		}
		timer = time.NewTimer(terminalOutputFlushDelay)
		timerC = timer.C
	}
	flush := func() {
		if len(batch) == 0 {
			return
		}
		if s.managed != nil {
			s.managed.write(batch)
		}
		s.broadcastOutput(batch)
		batch = batch[:0]
	}
	defer stopTimer()

	for {
		select {
		case chunk, ok := <-chunks:
			if !ok {
				flush()
				return
			}
			if len(chunk) == 0 {
				continue
			}
			if len(batch) == 0 {
				startTimer()
			}
			batch = append(batch, chunk...)
			if len(batch) >= terminalOutputMaxBatch {
				stopTimer()
				flush()
			}
		case <-timerC:
			timer = nil
			timerC = nil
			flush()
		}
	}
}

func (s *TerminalSession) waitForOutputFlush(timeout time.Duration) {
	if s.outputDone == nil {
		return
	}
	select {
	case <-s.outputDone:
	case <-time.After(timeout):
	}
}

func (tm *TerminalManager) waitLoop(s *TerminalSession) {
	defer close(s.processDone)
	err := s.cmd.Wait()
	code := 0
	if err != nil {
		code = 1
	}
	if s.cmd.ProcessState != nil {
		code = s.cmd.ProcessState.ExitCode()
	}
	s.waitForOutputFlush(terminalOutputExitFlushTimeout)
	if s.managed != nil {
		s.managed.finish(code)
	}
	s.broadcast(terminalWSMessage{Type: "exit", Code: code})
	tm.removeSession(s.ID, s)
	s.close(false)
	tm.agentStatusChanged()
	log.Printf("terminal process for app %s exited with code %d", s.ID, code)
}

func (tm *TerminalManager) removeSession(id string, s *TerminalSession) {
	tm.mu.Lock()
	if tm.sessions[id] == s {
		delete(tm.sessions, id)
	}
	tm.mu.Unlock()
}

// Stop terminates a terminal session.
func (tm *TerminalManager) Stop(appID string) {
	tm.mu.Lock()
	s := tm.sessions[appID]
	delete(tm.logs, appID)
	if s != nil {
		delete(tm.sessions, appID)
	}
	tm.mu.Unlock()
	if s != nil {
		s.close(true)
		log.Printf("terminal stopped for app %s", appID)
	}
}

// StopSession stops s only while it is still the terminal for its ID, so a
// late cleanup cannot stop a newer terminal with the same ID.
func (tm *TerminalManager) StopSession(s *TerminalSession) {
	tm.StopRun(s.ID, s.Run)
}

// StopRun stops the terminal id only while it is still launch run.
func (tm *TerminalManager) StopRun(id string, run uint64) {
	tm.mu.Lock()
	s := tm.sessions[id]
	current := s != nil && s.Run == run
	if current {
		delete(tm.sessions, id)
		delete(tm.logs, id)
	}
	tm.mu.Unlock()
	if current {
		s.close(true)
		log.Printf("terminal stopped for app %s", id)
	}
}

// StopAll terminates all sessions managed by this TerminalManager. Launches
// fail until Resume, so a launch waiting on StopAll cannot start afterwards.
func (tm *TerminalManager) StopAll() {
	tm.launchMu.Lock()
	defer tm.launchMu.Unlock()
	tm.stopped = true
	tm.stops++
	tm.mu.Lock()
	ids := make([]string, 0, len(tm.logs))
	for id := range tm.logs {
		ids = append(ids, id)
	}
	tm.mu.Unlock()
	for _, id := range ids {
		tm.Stop(id)
	}
}

// Resume allows launches again after StopAll.
func (tm *TerminalManager) Resume() {
	tm.launchMu.Lock()
	defer tm.launchMu.Unlock()
	tm.stopped = false
}

// IsRunning reports whether a terminal still has a live process session.
// AgentSession returns the session a running terminal's agent reports now. It is
// empty between sessions, when the panel still holds the previous session's ID.
func (tm *TerminalManager) AgentSession(id string) (string, bool) {
	s := tm.session(id)
	if s == nil {
		return "", false
	}
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	return s.agentSessionID, true
}

// Running lists the IDs of terminals with a live process session.
func (tm *TerminalManager) Running() []string {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	ids := make([]string, 0, len(tm.sessions))
	for id, s := range tm.sessions {
		if !s.isClosed() {
			ids = append(ids, id)
		}
	}
	return ids
}

func (tm *TerminalManager) IsRunning(id string) bool {
	s := tm.session(id)
	return s != nil && !s.isClosed()
}

// Statuses maps each running terminal to its agent status, empty for a plain
// shell, so callers check many panels with one request to the holder.
func (tm *TerminalManager) Statuses() map[string]string {
	tm.mu.Lock()
	sessions := maps.Clone(tm.sessions)
	tm.mu.Unlock()
	statuses := make(map[string]string, len(sessions))
	for id, s := range sessions {
		s.mu.Lock()
		if !s.closed {
			statuses[id] = s.agentStatus
		}
		s.mu.Unlock()
	}
	return statuses
}

// AgentStatus is the last agent state of a running terminal: idle, working or done.
func (tm *TerminalManager) AgentStatus(id string) string {
	s := tm.session(id)
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ""
	}
	return s.agentStatus
}

func (tm *TerminalManager) session(id string) *TerminalSession {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.sessions[id]
}

func (s *TerminalSession) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *TerminalSession) close(killProcess bool) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	clients := make([]*terminalClient, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
		delete(s.clients, c)
	}
	ptyFile := s.ptyFile
	cmd := s.cmd
	s.mu.Unlock()

	for _, c := range clients {
		c.finish()
	}
	if killProcess && cmd != nil && cmd.Process != nil {
		killTerminalProcess(cmd.Process)
	}
	if ptyFile != nil {
		_ = ptyFile.Close()
	}
	s.readAgentSession()
	s.activity.cleanup()
	if killProcess && s.processDone != nil {
		<-s.processDone
	}
}

func (s *TerminalSession) addClient(c *terminalClient) {
	// Same lock order as broadcastOutput: the log, then the session. The log lock
	// covers the snapshot and joining, so each chunk is replayed or sent live, once.
	if s.log != nil {
		s.log.mu.Lock()
	}
	s.mu.Lock()
	output := s.pendingOutput
	if s.replayOutput && s.log != nil {
		output = s.log.tailLocked(terminalReplayLimit)
	}
	// Kept output may have lost the start of a full-screen program.
	if s.altScreen {
		output = append([]byte("\x1b[?1049h"), output...)
	}
	if len(output) > 0 {
		payload := append([]byte{terminalBinaryDataFrame}, output...)
		_ = c.sendBinary(payload)
	}
	s.pendingOutput = nil
	s.connected = true
	s.clients[c] = true
	if s.log != nil {
		s.log.mu.Unlock()
	}
	status := s.agentStatus
	if s.processStatus != "" {
		_ = c.send(terminalWSMessage{Type: "process-status", Data: s.processStatus})
	}
	if status != "" {
		_ = c.send(terminalWSMessage{Type: "agent-status", Data: status})
	}
	if s.agentTitle != "" || s.titleCleared {
		_ = c.send(terminalWSMessage{Type: "agent-title", Data: s.agentTitle, Fallback: s.titlePriority == 1})
		// A title refused before, for example while the thread had a typed description, gets another chance.
		if s.queueTitle != nil {
			s.queueTitle(AgentTitle{AppID: s.AppID, Title: s.agentTitle, Fallback: s.titlePriority == 1})
		}
	}
	// Always sent, so a reconnected or replaced panel drops an older list.
	_ = c.send(terminalWSMessage{Type: "agent-prompts", Prompts: s.agentPrompts})
	s.mu.Unlock()
}

func (s *TerminalSession) removeClient(c *terminalClient) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.clients, c)
	if s.sizeOwner != c {
		return
	}
	// The terminal returns to the size of the page used last that still shows it.
	s.sizeOwner = nil
	var next *terminalClient
	for other := range s.clients {
		if other.cols > 0 && other.rows > 0 && (next == nil || other.used > next.used) {
			next = other
		}
	}
	if next != nil {
		s.claimSizeLocked(next)
	}
}

// useClientSize gives the PTY the size of client c, after recording cols and rows
// as c's own size when they are set. A desktop window and a phone can show one
// terminal; the one that last typed or resized sets the size.
func (s *TerminalSession) useClientSize(c *terminalClient, cols, rows uint16) {
	if c == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if cols > 0 && rows > 0 {
		c.cols, c.rows = cols, rows
	}
	if s.sizeOwner != c || cols > 0 {
		s.claimSizeLocked(c)
	}
}

// claimSizeLocked makes connected client c the size owner and resizes the PTY,
// under s.mu so that concurrent claims resize it in the order they were made.
func (s *TerminalSession) claimSizeLocked(c *terminalClient) {
	if s.closed || s.ptyFile == nil || !s.clients[c] || c.cols == 0 || c.rows == 0 {
		return
	}
	first := c.used == 0
	s.sizeOwner = c
	s.sizeUses++
	c.used = s.sizeUses
	if s.cols == c.cols && s.rows == c.rows {
		// A newly opened page shows a full-screen program only once it draws
		// again; a size change makes it do that.
		if first && s.altScreen && c.rows > 1 {
			// Two quick changes could reach the program as one, with no change.
			cols, rows, ptyFile := c.cols, c.rows, s.ptyFile
			_ = pty.Setsize(ptyFile, &pty.Winsize{Cols: cols, Rows: rows - 1})
			time.AfterFunc(terminalRedrawDelay, func() {
				s.mu.Lock()
				defer s.mu.Unlock()
				if !s.closed && s.cols == cols && s.rows == rows {
					_ = pty.Setsize(ptyFile, &pty.Winsize{Cols: cols, Rows: rows})
				}
			})
		}
		return
	}
	s.cols, s.rows = c.cols, c.rows
	_ = pty.Setsize(s.ptyFile, &pty.Winsize{Cols: c.cols, Rows: c.rows})
}

// terminalReport matches replies a terminal emulator sends on its own: device
// attributes, cursor position, mode and color reports. Every page that shows a
// terminal answers, so only the size owner's answer reaches the process.
var terminalReport = regexp.MustCompile(`^(?:\x1b\[[?>]?[0-9;]*[cRnt]|\x1b\[\?[0-9;]*\$y|\x1b\][0-9]+;[^\x07\x1b]*(?:\x07|\x1b\\)|\x1bP[^\x1b]*\x1b\\)+$`)

// acceptInput reports whether input from client c goes to the process. Typing
// gives the PTY c's size.
func (s *TerminalSession) acceptInput(c *terminalClient, data []byte) bool {
	if c == nil {
		return true
	}
	if terminalReport.Match(data) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.sizeOwner == nil || s.sizeOwner == c
	}
	s.useClientSize(c, 0, 0)
	return true
}

func (s *TerminalSession) broadcast(msg terminalWSMessage) {
	if msg.Type == "agent-title" && s.queueTitle != nil {
		s.queueTitle(AgentTitle{AppID: s.AppID, Title: msg.Data, Fallback: msg.Fallback})
	}
	if msg.Type == "agent-status" && s.statusChanged != nil {
		s.statusChanged()
	}
	s.mu.Lock()
	clients := make([]*terminalClient, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.Unlock()
	for _, c := range clients {
		if err := c.send(msg); err != nil {
			s.removeClient(c)
		}
	}
}

func (s *TerminalSession) broadcastOutput(data []byte) {
	if len(data) == 0 {
		return
	}
	// Reconnect snapshots and live client selection must observe the same chunk,
	// so the log lock spans both; the session lock stays free while the log grows.
	if s.log != nil {
		s.log.mu.Lock()
	}
	s.mu.Lock()
	if !s.connected && !s.replayOutput {
		s.pendingOutput = append(s.pendingOutput, data...)
		if len(s.pendingOutput) > terminalOutputMaxBatch {
			s.pendingOutput = s.pendingOutput[len(s.pendingOutput)-terminalOutputMaxBatch:]
		}
	}
	clients := make([]*terminalClient, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.Unlock()
	if s.log != nil {
		s.log.appendLocked(data)
		s.log.mu.Unlock()
	}
	payload := make([]byte, len(data)+1)
	payload[0] = terminalBinaryDataFrame
	copy(payload[1:], data)
	for _, c := range clients {
		if err := c.sendBinary(payload); err != nil {
			s.removeClient(c)
		}
	}
}

func (c *terminalClient) send(msg terminalWSMessage) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return c.queue(string(b))
}

// sendBinary shares data with other pages; it must not change afterwards.
func (c *terminalClient) sendBinary(data []byte) error {
	return c.queue(data)
}

func (s *TerminalSession) handleInputBytes(c *terminalClient, data []byte) {
	if len(data) == 0 {
		return
	}
	if !s.acceptInput(c, data) {
		return
	}
	s.mu.Lock()
	closed := s.closed
	writable := s.Writable
	ptyFile := s.ptyFile
	s.mu.Unlock()
	if closed || !writable || ptyFile == nil {
		return
	}
	if s.activity != nil && s.activity.kind == "claude" {
		data = claudeEffortKeys(data)
	}
	_, _ = ptyFile.Write(data)
}

// claudeEffortKeys maps Alt+, and Alt+. to a session-only effort step, like Codex.
// Claude has no direct binding, so it opens the model picker (Alt+P),
// moves effort left or right, and applies it to this session only (s).
func claudeEffortKeys(data []byte) []byte {
	switch string(data) {
	case "\x1b,":
		return []byte("\x1bp\x1b[Ds")
	case "\x1b.":
		return []byte("\x1bp\x1b[Cs")
	}
	return data
}

func (s *TerminalSession) handleMessage(c *terminalClient, msg terminalWSMessage) {
	s.mu.Lock()
	closed := s.closed
	writable := s.Writable
	ptyFile := s.ptyFile
	s.mu.Unlock()
	if closed || ptyFile == nil {
		return
	}
	switch msg.Type {
	case "input":
		if writable && msg.Data != "" && s.acceptInput(c, []byte(msg.Data)) {
			_, _ = ptyFile.Write([]byte(msg.Data))
		}
	case "resize":
		if msg.Cols > 0 && msg.Rows > 0 {
			s.useClientSize(c, msg.Cols, msg.Rows)
		}
	case "ping":
		// Client keepalive; no response required.
	}
}

// ServeLiveTerminal connects a terminal socket to its running PTY. It reports
// false, without answering, when the request is no such socket.
func (tm *TerminalManager) ServeLiveTerminal(w http.ResponseWriter, req *http.Request) bool {
	if !strings.HasPrefix(req.URL.Path, "/terminal/ws/") {
		return false
	}
	s := tm.session(terminalIDFromPath(req.URL.Path))
	if s == nil || s.isClosed() {
		return false
	}
	serveTerminalWS(w, req, s)
	return true
}

// RegisterTerminalRoutes answers terminal sockets that the holder, which
// serves running terminals (ServeLiveTerminal), passes on.
func RegisterTerminalRoutes(app *r.App, allowed func(sid, terminalID string) bool) {
	app.GET("/terminal/ws/", func(w http.ResponseWriter, req *http.Request) {
		terminalID := terminalIDFromPath(req.URL.Path)
		sid := req.URL.Query().Get("sid")
		if terminalID == "" {
			http.Error(w, "missing terminal id", http.StatusBadRequest)
			return
		}
		// The 403/404 split reflects the truth: 404 = the pty is not
		// running, 403 = the client asked for an id we have never seen.
		if allowed != nil && !allowed(sid, terminalID) {
			http.Error(w, "terminal not found", http.StatusForbidden)
			return
		}
		http.Error(w, "terminal is not running", http.StatusNotFound)
	})
}

// sameOriginHandshake rejects terminal sockets opened by other web pages:
// a terminal accepts shell input, so only Libro's own page may connect.
func sameOriginHandshake(config *websocket.Config, req *http.Request) error {
	origin, err := websocket.Origin(config, req)
	if err != nil || origin == nil || !strings.EqualFold(origin.Host, req.Host) {
		return fmt.Errorf("terminal socket origin %q is not allowed", req.Header.Get("Origin"))
	}
	config.Origin = origin
	return nil
}

func serveTerminalWS(w http.ResponseWriter, req *http.Request, s *TerminalSession) {
	websocket.Server{Handshake: sameOriginHandshake, Handler: func(conn *websocket.Conn) {
		client := newTerminalClient(conn)
		s.addClient(client)
		defer client.stop()
		defer s.removeClient(client)
		_ = client.send(terminalWSMessage{Type: "ready"})
		for {
			var raw []byte
			if err := websocket.Message.Receive(conn, &raw); err != nil {
				return
			}
			if len(raw) > 0 && raw[0] == terminalBinaryDataFrame {
				s.handleInputBytes(client, raw[1:])
				continue
			}
			var msg terminalWSMessage
			if err := json.Unmarshal(raw, &msg); err != nil {
				_ = client.send(terminalWSMessage{Type: "error", Message: "invalid terminal message"})
				continue
			}
			s.handleMessage(client, msg)
		}
	}}.ServeHTTP(w, req)
}

func terminalIDFromPath(path string) string {
	id := strings.TrimPrefix(path, "/terminal/ws/")
	id = strings.Trim(id, "/")
	if slash := strings.IndexByte(id, '/'); slash >= 0 {
		id = id[:slash]
	}
	return id
}

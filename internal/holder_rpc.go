package libro

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"libro/internal/components"
)

// holderProtocol changes whenever the server and holder stop understanding
// each other. A server with another protocol needs a full restart of Libro.
const holderProtocol = 2

// holderEvent reports what happened in a terminal while the server may be away.
type holderEvent struct {
	Kind     string `json:"kind"` // session, title or status
	ID       string `json:"id,omitempty"`
	Value    string `json:"value,omitempty"`
	Fallback bool   `json:"fallback,omitempty"`
}

type holderStart struct {
	Generation  uint64   `json:"generation"`
	Current     bool     `json:"current,omitempty"` // use the current generation
	ID          string   `json:"id"`
	Command     string   `json:"command"`
	Cwd         string   `json:"cwd"`
	Writable    bool     `json:"writable"`
	Environment []string `json:"environment,omitempty"`
	Report      bool     `json:"report,omitempty"`
	Managed     bool     `json:"managed,omitempty"`
	LogPath     string   `json:"logPath,omitempty"`
	Sensitive   []string `json:"sensitive,omitempty"`
}

type holderTerminalID struct {
	ID    string        `json:"id"`
	Run   uint64        `json:"run,omitempty"`
	Stall time.Duration `json:"stall,omitempty"`
	// MaxBytes limits logs to the newest output.
	MaxBytes int `json:"maxBytes,omitempty"`
}

// holderReply carries the answers that are more than one value.
type holderReply struct {
	Text  string                   `json:"text,omitempty"`
	OK    bool                     `json:"ok,omitempty"`
	State components.ManagedStatus `json:"state"`
}

// queueEvent keeps events for the next server; a long swap drops the oldest.
func (h *holder) queueEvent(event holderEvent) {
	h.eventsMu.Lock()
	h.events = append(h.events, event)
	if len(h.events) > 10000 {
		h.events = h.events[len(h.events)-10000:]
	}
	h.eventsMu.Unlock()
	select {
	case h.eventSignal <- struct{}{}:
	default:
	}
}

// forwardTerminalEvents turns the manager's signals into events.
func (h *holder) forwardTerminalEvents() {
	for {
		select {
		case <-h.tm.AgentStatusSignal():
			h.queueEvent(holderEvent{Kind: "status"})
		case <-h.tm.AgentTitleSignal():
			for _, title := range h.tm.TakeAgentTitles() {
				h.queueEvent(holderEvent{Kind: "title", ID: title.AppID, Value: title.Title, Fallback: title.Fallback})
			}
		}
	}
}

func authorized(req *http.Request, token string) bool {
	return req.Header.Get("Origin") == "" && subtle.ConstantTimeCompare([]byte(req.Header.Get("Authorization")), []byte("Bearer "+token)) == 1
}

func decodeHolderArgs[T any](req *http.Request) (T, error) {
	var args T
	err := json.NewDecoder(io.LimitReader(req.Body, 64<<20)).Decode(&args)
	return args, err
}

// rpcHandler serves the holder's terminals to its server.
func (h *holder) rpcHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !authorized(req, h.token) || req.Method != http.MethodPost {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var result any
		var err error
		switch strings.TrimPrefix(req.URL.Path, "/") {
		case "hello":
			var protocol int
			if protocol, err = decodeHolderArgs[int](req); err == nil && protocol != holderProtocol {
				err = fmt.Errorf("libro holder protocol %d, server %d: restart Libro", holderProtocol, protocol)
			}
		case "ready":
			var address string
			if address, err = decodeHolderArgs[string](req); err == nil {
				h.serverReady(address)
			}
		case "generation":
			result = h.tm.Generation()
		case "start":
			var args holderStart
			if args, err = decodeHolderArgs[holderStart](req); err == nil {
				result, err = h.start(args)
			}
		case "stop", "stop-run", "interrupt", "running", "agent-session", "agent-status", "logs", "managed-status", "urls":
			var args holderTerminalID
			if args, err = decodeHolderArgs[holderTerminalID](req); err == nil {
				result = h.terminalCall(strings.TrimPrefix(req.URL.Path, "/"), args)
			}
		case "stop-all":
			h.tm.StopAll()
		case "running-ids":
			result = h.tm.Running()
		case "status-all":
			result = h.tm.Statuses()
		case "resume":
			h.tm.Resume()
		case "events-wait":
			h.eventsMu.Lock()
			pending := len(h.events) > 0
			h.eventsMu.Unlock()
			if !pending {
				select {
				case <-h.eventSignal:
				case <-time.After(25 * time.Second):
				case <-req.Context().Done():
				}
			}
		case "events-take":
			h.eventsMu.Lock()
			result = h.events
			h.events = nil
			h.eventsMu.Unlock()
		default:
			http.Error(w, "unknown call", http.StatusNotFound)
			return
		}
		reply := map[string]any{"result": result}
		if err != nil {
			reply["error"] = err.Error()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply)
	})
}

// holderStarted names the launch and, for a terminal that already ran, the
// session its agent reports now.
type holderStarted struct {
	Run     uint64 `json:"run"`
	Session string `json:"session,omitempty"`
}

func (h *holder) start(args holderStart) (holderStarted, error) {
	generation := args.Generation
	if args.Current {
		generation = h.tm.Generation()
	}
	var session *components.TerminalSession
	var err error
	if args.Managed {
		session, err = h.tm.StartManaged(generation, args.ID, args.Command, args.Cwd, args.LogPath, args.Environment, args.Sensitive...)
	} else {
		var report func(string)
		if args.Report {
			report = func(session string) { h.queueEvent(holderEvent{Kind: "session", ID: args.ID, Value: session}) }
		}
		session, err = h.tm.StartWithSessionReporter(generation, args.ID, args.Command, args.Cwd, args.Writable, args.Environment, report)
	}
	if err != nil {
		return holderStarted{}, err
	}
	current, _ := h.tm.AgentSession(args.ID)
	return holderStarted{Run: session.Run, Session: current}, nil
}

func (h *holder) terminalCall(call string, args holderTerminalID) any {
	switch call {
	case "stop":
		h.tm.Stop(args.ID)
	case "stop-run":
		h.tm.StopRun(args.ID, args.Run)
	case "interrupt":
		h.tm.InterruptManaged(args.ID)
	case "running":
		return h.tm.IsRunning(args.ID)
	case "agent-session":
		session, running := h.tm.AgentSession(args.ID)
		return holderReply{Text: session, OK: running}
	case "agent-status":
		return h.tm.AgentStatus(args.ID)
	case "logs":
		output, truncated := h.tm.Logs(args.ID, args.MaxBytes)
		return holderReply{Text: output, OK: truncated}
	case "managed-status":
		state, found := h.tm.ManagedStatus(args.ID, args.Stall)
		return holderReply{State: state, OK: found}
	case "urls":
		return h.tm.LocalURLs(args.ID)
	}
	return nil
}

// holderTerminals is the server's side of the holder's terminals.
type holderTerminals struct {
	url, token string
	// Client gives up on a stuck holder; events waits without a limit for the long poll.
	client, events *http.Client

	reportMu  sync.Mutex
	reporters map[string]func(string)
	// dispatchMu delivers events in the order the holder queued them.
	dispatchMu   sync.Mutex
	titleMu      sync.Mutex
	titles       []components.AgentTitle
	titleSignal  chan struct{}
	statusSignal chan struct{}
}

func newHolderTerminals(url, token string) *holderTerminals {
	return &holderTerminals{
		url: url, token: token,
		client:      &http.Client{Timeout: holderCallTimeout, Transport: &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 16}},
		events:      &http.Client{Transport: &http.Transport{Proxy: nil}},
		reporters:   make(map[string]func(string)),
		titleSignal: make(chan struct{}, 1), statusSignal: make(chan struct{}, 1),
	}
}

// holderCallTimeout bounds one call, so a stuck holder cannot hold a server lock forever.
const holderCallTimeout = time.Minute

// errHolderGone means the holder process ended; its terminals ended with it.
var errHolderGone = errors.New("libro holder is gone")

func (t *holderTerminals) call(name string, args, result any) error {
	body, err := json.Marshal(args)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, t.url+"/"+name, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+t.token)
	client := t.client
	if name == "events-wait" {
		client = t.events
	}
	response, err := client.Do(req)
	if os.IsTimeout(err) {
		return fmt.Errorf("libro holder did not answer %s: %w", name, err)
	}
	if err != nil {
		return errHolderGone
	}
	defer func() { _ = response.Body.Close() }()
	var reply struct {
		Result json.RawMessage `json:"result"`
		Error  string          `json:"error"`
	}
	if err = json.NewDecoder(response.Body).Decode(&reply); err != nil {
		return fmt.Errorf("holder %s: %w", name, err)
	}
	if reply.Error != "" {
		if reply.Error == components.ErrTerminalsStopped.Error() {
			return components.ErrTerminalsStopped
		}
		return errors.New(reply.Error)
	}
	if result != nil {
		return json.Unmarshal(reply.Result, result)
	}
	return nil
}

// do runs a call whose failure the caller cannot act on.
func (t *holderTerminals) do(name string, args, result any) {
	if err := t.call(name, args, result); err != nil {
		log.Printf("libro: terminal %s: %v", name, err)
	}
}

func (t *holderTerminals) Generation() uint64 {
	var generation uint64
	t.do("generation", nil, &generation)
	return generation
}

func (t *holderTerminals) start(args holderStart, report func(string)) (*components.TerminalSession, error) {
	args.Report = report != nil
	// Registered first, so an agent that reports at once is not missed.
	if report != nil {
		t.reportMu.Lock()
		t.reporters[args.ID] = report
		t.reportMu.Unlock()
	}
	var started holderStarted
	if err := t.call("start", args, &started); err != nil {
		return nil, err
	}
	// A terminal that kept running while the server was replaced is adopted
	// with the session its agent has now.
	if report != nil && started.Session != "" {
		t.dispatchMu.Lock()
		report(started.Session)
		t.dispatchMu.Unlock()
	}
	return &components.TerminalSession{ID: args.ID, AppID: args.ID, Command: args.Command, Cwd: args.Cwd, Writable: args.Writable, Run: started.Run}, nil
}

func (t *holderTerminals) StartWithEnvironment(appID, command, cwd string, writable bool, environment []string) (*components.TerminalSession, error) {
	return t.start(holderStart{Current: true, ID: appID, Command: command, Cwd: cwd, Writable: writable, Environment: environment}, nil)
}

func (t *holderTerminals) StartWithSessionReporter(generation uint64, appID, command, cwd string, writable bool, environment []string, reportSession func(string)) (*components.TerminalSession, error) {
	return t.start(holderStart{Generation: generation, ID: appID, Command: command, Cwd: cwd, Writable: writable, Environment: environment}, reportSession)
}

func (t *holderTerminals) StartManaged(generation uint64, id, command, cwd, logPath string, environment []string, sensitive ...string) (*components.TerminalSession, error) {
	return t.start(holderStart{Generation: generation, ID: id, Command: command, Cwd: cwd, Writable: true, Environment: environment, Managed: true, LogPath: logPath, Sensitive: sensitive}, nil)
}

// Stopping a terminal reports its agent's final session, which callers such
// as a restart read right after, so stops deliver pending events first.
func (t *holderTerminals) Stop(appID string) {
	t.do("stop", holderTerminalID{ID: appID}, nil)
	t.deliverEvents()
}

func (t *holderTerminals) StopSession(s *components.TerminalSession) {
	t.do("stop-run", holderTerminalID{ID: s.ID, Run: s.Run}, nil)
	t.deliverEvents()
}

func (t *holderTerminals) StopAll() {
	t.do("stop-all", nil, nil)
	t.deliverEvents()
}

func (t *holderTerminals) Resume() { t.do("resume", nil, nil) }

func (t *holderTerminals) IsRunning(id string) bool {
	var running bool
	t.do("running", holderTerminalID{ID: id}, &running)
	return running
}

func (t *holderTerminals) Running() []string {
	var ids []string
	t.do("running-ids", nil, &ids)
	return ids
}

func (t *holderTerminals) AgentSession(id string) (string, bool) {
	var reply holderReply
	t.do("agent-session", holderTerminalID{ID: id}, &reply)
	return reply.Text, reply.OK
}

func (t *holderTerminals) AgentStatus(id string) string {
	var status string
	t.do("agent-status", holderTerminalID{ID: id}, &status)
	return status
}

func (t *holderTerminals) Statuses() map[string]string {
	var statuses map[string]string
	t.do("status-all", nil, &statuses)
	return statuses
}

func (t *holderTerminals) Logs(id string, maxBytes int) (string, bool) {
	var reply holderReply
	t.do("logs", holderTerminalID{ID: id, MaxBytes: maxBytes}, &reply)
	return reply.Text, reply.OK
}

func (t *holderTerminals) ManagedStatus(id string, stall time.Duration) (components.ManagedStatus, bool) {
	var reply holderReply
	t.do("managed-status", holderTerminalID{ID: id, Stall: stall}, &reply)
	return reply.State, reply.OK
}

func (t *holderTerminals) InterruptManaged(id string) {
	t.do("interrupt", holderTerminalID{ID: id}, nil)
}

func (t *holderTerminals) LocalURLs(id string) []string {
	var urls []string
	t.do("urls", holderTerminalID{ID: id}, &urls)
	return urls
}

func (t *holderTerminals) AgentStatusSignal() <-chan struct{} { return t.statusSignal }
func (t *holderTerminals) AgentTitleSignal() <-chan struct{}  { return t.titleSignal }

func (t *holderTerminals) TakeAgentTitles() []components.AgentTitle {
	t.titleMu.Lock()
	defer t.titleMu.Unlock()
	titles := t.titles
	t.titles = nil
	return titles
}

// deliverEvents hands queued events to session reporters and the title and
// status readers.
func (t *holderTerminals) deliverEvents() {
	t.dispatchMu.Lock()
	defer t.dispatchMu.Unlock()
	var events []holderEvent
	if err := t.call("events-take", nil, &events); err != nil {
		return
	}
	for _, event := range events {
		switch event.Kind {
		case "session":
			t.reportMu.Lock()
			report := t.reporters[event.ID]
			t.reportMu.Unlock()
			if report != nil {
				report(event.Value)
			}
		case "title":
			t.titleMu.Lock()
			t.titles = append(t.titles, components.AgentTitle{AppID: event.ID, Title: event.Value, Fallback: event.Fallback})
			t.titleMu.Unlock()
			notify(t.titleSignal)
		case "status":
			notify(t.statusSignal)
		}
	}
}

func notify(signal chan struct{}) {
	select {
	case signal <- struct{}{}:
	default:
	}
}

// watchEvents delivers events until the holder ends, which ends the terminals
// too. Then the server has nothing left to show and quits.
func (t *holderTerminals) watchEvents(holderGone func()) {
	for {
		if err := t.call("events-wait", nil, nil); errors.Is(err, errHolderGone) {
			holderGone()
			return
		}
		t.deliverEvents()
	}
}

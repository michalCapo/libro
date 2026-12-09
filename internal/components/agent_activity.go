package components

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// ApplicationInstructions is shared by startup prompts and application tool help.
const ApplicationInstructions = `Libro owns the application processes. Project settings choose shared or per-thread mode; status reports the mode and assigned URL.
Your application MCP tool and CLI are scoped to your assigned workspace. Only control that application; do not target another thread, project, PID, or port. In shared mode, that assigned application is shared with the project.
Before running or testing the app, call the Libro application tool with action status (CLI: libro application status).
If running, reuse it. If starting, wait and check status again. If stopped, use action start (CLI: libro application start), then check readiness.
Do not launch a separate application server from a shell, background task, subprocess, or another port. This includes npm/pnpm/bun dev or start, framework dev servers, and equivalent project commands. Do not kill a port owner to make room for your own server.
Use Libro application restart only when needed; it restarts only your assigned application (affecting other threads only in shared mode). Use stop only when requested or required by the task.
If Libro is unavailable or the start command is missing, report the problem and ask the user to configure it in Libro project settings; do not fall back to a separate server.
One-shot builds, lint checks, and tests that do not launch another application server can run normally.`

// AgentInstructions adds browser testing guidance to the shared application rules.
const AgentInstructions = ApplicationInstructions + `

Use the agent-browser CLI for browsing and browser testing. Libro's MCP provides application, children, thread and repositories tools; it does not provide browser automation.
Before first use, run agent-browser --help and read its bundled guide with agent-browser skills get core --full when available.
Choose a unique session name for this agent/thread and pass --session <name> on every browser command. Keep using that name for this task so concurrent agents do not share a browser. Do not use the default session or close other agents' sessions.
Typical flow: agent-browser --session <name> open <url>, then snapshot -i, click @ref or fill @ref "text", and screenshot <path>. Include --session <name> on each command and take a fresh snapshot after navigation or page changes.
Use the application managed by Libro for testing, following the application rules above. Agent-browser runs its own browser and does not share Libro panel logins.
When finished, close only your session with agent-browser --session <name> close. If agent-browser is not installed, report that it is required for browser testing.

When the user asks to merge, squash, finish, close or discard this thread, use the Libro thread tool (CLI: libro thread; see libro thread --help), not raw git merge or worktree commands. The user's request is the confirmation.
Merge or squash: commit your work, call action preview, then merge or squash with the sourceHead and targetHead from that preview. Merge is the default. The thread and this agent stay open. To push, install or release afterwards, work in the returned targetPath.
Never close or remove the thread after a merge, ship or install; the user does that. End your last message with what was done and that the user can remove this thread, for example "Code merged and installed. You can remove this thread."
Close or discard only when the user asks for exactly that. Close: call action close. It keeps files, branch and worktree. Discard: call preview, then discard with its sourceHead, without committing. Discard deletes work.
Close and discard close the thread's panels, including this agent, so report what you are doing before the final call.

The Libro sidebar shows one line about this thread. Once you understand the task, after reading any link or file the user gave, call the Libro thread tool with action describe and a description of the work, at most 60 characters, in the user's language. Name the page or feature and the change, for example "Teams page: labels, counts, delete confirmation". Do not describe the link, the request or your progress. Call it again only when the task changes. If Libro says to try again, try once more shortly. If it refuses for another reason, carry on.

When the user links an email, card or issue that describes the task, download all of it, unchanged and not summarized: the page HTML as served when it holds the whole content, otherwise the full text with every comment, for example from the service's API. Then call the Libro thread tool with action task, file (the absolute path of the download) and url (the link). Libro keeps the copy with its images; the user opens it beside you. Call it again only for another task.

After you change Git state (commit, push, pull, merge, rebase, branch changes), call the Libro repositories tool (CLI: libro repositories) so the Repositories panel shows current status.

Libro shows every Git worktree of a project as a thread with its own tab, except worktrees whose path ends in .claude/worktrees/agent-<id>, like the ones Claude Code makes for subagents. When you create a working copy of your own with git worktree add, use the absolute path <folder that holds the project>/.claude/worktrees/agent-<unique id>, never a folder next to the project or inside any checkout. Keep its results, for example by merging its branch into yours, then remove it with git worktree remove and delete its branch.`

// Launch-local integrations never modify the user's agent settings. Only a
// status and session metadata are written to temporary activity files.
var agentCommandPattern = regexp.MustCompile(`^([a-zA-Z0-9_./-]+)(\s.*)?$`)
var agentSessionPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
var codexSessionPattern = regexp.MustCompile(`(?i)^([0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}|[0-9a-f]{8}-[0-9a-f-]+\.\.\.)(?: [^|]*)?(?: \| |$)`)
var ollamaClaudePattern = regexp.MustCompile(`^(\s+launch\s+claude(?:\s+(?:--model(?:=|\s+)(?:"[^"]*"|'[^']*'|[^\s;&|]+)|--yes|-y))*)(?:\s+--(\s.*)?)?\s*$`)

type agentActivity struct {
	kind, dir, path string
	env             []string
	codexHome       string // CODEX_HOME seen by the launched agent
	codexSession    string // session ID shown in Codex's title
	agyStarted      bool   // Antigravity reported a state after its startup sign-in
	osc             []byte
	escape, inOSC   bool
	// The watcher reads the status and session files only after they change.
	status, session fileWatch
}

// fileWatch tells whether a small file may have changed since it was last read.
type fileWatch struct {
	mu      sync.Mutex
	size    int64
	modTime time.Time
}

// changed records the file's size and time. A file written within the last two
// seconds counts as changed, because a coarse clock may not show a quick rewrite.
func (w *fileWatch) changed(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	same := info.Size() == w.size && info.ModTime().Equal(w.modTime)
	w.size, w.modTime = info.Size(), info.ModTime()
	return !same || time.Since(info.ModTime()) < 2*time.Second
}

func prepareAgentActivity(command string) (string, *agentActivity, error) {
	parts := agentCommandPattern.FindStringSubmatch(strings.TrimSpace(command))
	if parts == nil {
		return command, nil, nil
	}
	kind := filepath.Base(parts[1])
	if kind == "ollama" {
		launch := ollamaClaudePattern.FindStringSubmatch(parts[2])
		if launch == nil {
			return command, nil, nil
		}
		// Ollama consumes its own flags; only arguments after -- reach Claude.
		parts[1] += launch[1] + " --"
		parts[2] = launch[2]
		kind = "claude"
	}
	if kind != "codex" && kind != "claude" && kind != "pi" && kind != "opencode" && kind != "agy" {
		return command, nil, nil
	}
	executable, err := os.Executable()
	if err != nil {
		return command, nil, err
	}
	executableJSON, _ := json.Marshal(executable)
	instructionsJSON, _ := json.Marshal(AgentInstructions)
	libroMCP := map[string]any{"command": executable, "args": []string{"mcp"}}
	a := &agentActivity{kind: kind}
	if kind == "codex" {
		return agentExitCommand(parts[1] + ` -c 'tui.terminal_title=["run-state","session-id","thread-name","activity"]'` + " -c " + ShellQuote("mcp_servers.libro.command="+string(executableJSON)) + " -c " + ShellQuote(`mcp_servers.libro.args=["mcp"]`) + " -c " + ShellQuote(`mcp_servers.libro.env_vars=["LIBRO_INSTANCE","LIBRO_PORT","LIBRO_APPLICATION_PATH","LIBRO_PANEL_ID"]`) + " -c " + ShellQuote("developer_instructions="+string(instructionsJSON)) + parts[2]), a, nil
	}
	dir, err := os.MkdirTemp("", "libro-agent-")
	if err != nil {
		return command, nil, err
	}
	a.dir, a.path = dir, filepath.Join(dir, "status")
	pathJSON, _ := json.Marshal(a.path)
	sessionJSON, _ := json.Marshal(filepath.Join(dir, "session"))
	promptsJSON, _ := json.Marshal(filepath.Join(dir, "prompts.json"))
	var filename, content, args string
	switch kind {
	case "claude":
		hooks := map[string]any{}
		for event, state := range map[string]string{"UserPromptSubmit": "working", "PreToolUse": "working", "PostToolUse": "working", "PostToolUseFailure": "working", "PermissionRequest": "done", "Stop": "done", "StopFailure": "error", "SessionEnd": "idle", "SessionStart": "idle", "PreCompact": "idle"} {
			hookCommand := "printf '%s' " + ShellQuote(state) + " > " + ShellQuote(a.path)
			if event == "SessionStart" {
				// Auto-compaction starts the session again while the task keeps running.
				hookCommand = `grep -Eq '"source"[[:space:]]*:[[:space:]]*"compact"' ` + ShellQuote(filepath.Join(dir, "session")) + " || " + hookCommand
			}
			if event == "PreCompact" {
				// Manual compaction runs from the prompt. It clears a stale state left by Esc.
				hookCommand = `if grep -Eq '"trigger"[[:space:]]*:[[:space:]]*"manual"'; then ` + hookCommand + "; fi"
			}
			if event == "SessionStart" || event == "UserPromptSubmit" {
				hookCommand = "cat > " + ShellQuote(filepath.Join(dir, "session")) + "; " + hookCommand
			}
			if event == "PreToolUse" {
				// Matching hooks run in parallel. Use one writer for both states.
				hookCommand = `if printf '%s' "$hook_input" | grep -Eq '"tool_name"[[:space:]]*:[[:space:]]*"(AskUserQuestion|ExitPlanMode)"'; then s=done; else s=working; fi; printf '%s' "$s" > ` + ShellQuote(a.path)
			}
			if event == "PreToolUse" || event == "PostToolUse" || event == "PostToolUseFailure" || event == "PermissionRequest" {
				// Subagent tools must not clear a question in the main conversation.
				hookCommand = `hook_input=$(cat); if printf '%s' "$hook_input" | grep -Eq '"agent_id"[[:space:]]*:'; then exit 0; fi; ` + hookCommand
			}
			if event == "Stop" {
				// Running background shells and agents wake Claude again when they finish. Finished tasks,
				// watches and unknown kinds do not; if one does, the next prompt or tool sets working again.
				capture := ""
				if os.Getenv("LIBRO_DEBUG_HOOKS") != "" {
					capture = `printf '%s' "$hook_input" > ` + ShellQuote(filepath.Join(dir, "stop.json")) + "; "
				}
				hookCommand = `hook_input=$(cat); ` + capture + `if printf '%s' "$hook_input" | tr -d '\n\r' | tr '{' '\n' | grep -E '"type"[[:space:]]*:[[:space:]]*"(shell|subagent)"' | grep -Eq '"status"[[:space:]]*:[[:space:]]*"(running|pending)"'; then s=working; else s=done; fi; printf '%s' "$s" > ` + ShellQuote(a.path)
			}
			hooks[event] = []any{map[string]any{"hooks": []any{map[string]any{
				"type": "command", "command": hookCommand, "timeout": 2,
			}}}}
		}
		data, _ := json.Marshal(map[string]any{
			"hooks":       hooks,
			"permissions": map[string]any{"allow": []string{"mcp__libro__application", "mcp__libro__children", "mcp__libro__thread", "mcp__libro__repositories"}},
		})
		filename, content = "claude.json", string(data)
		mcpJSON, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"libro": libroMCP}})
		args = " --settings " + ShellQuote(filepath.Join(dir, filename)) + " --mcp-config " + ShellQuote(string(mcpJSON)) + " --append-system-prompt " + ShellQuote(AgentInstructions)
	case "pi":
		filename = "pi.mjs"
		content = `import { writeFileSync } from 'node:fs';
export default function (pi) {
  const status = value => { try { writeFileSync(` + string(pathJSON) + `, value); } catch {} };
  const reportSession = ctx => {
    try { writeFileSync(` + string(sessionJSON) + `, JSON.stringify({session_id:ctx.sessionManager.getSessionId(), title:pi.getSessionName()})); } catch {}
  };
  const nameSession = text => {
    if (pi.getSessionName()) return;
    const name = text.replace(/[\x00-\x1f\x7f-\x9f]/g, ' ').replace(/\s+/g, ' ').trim().slice(0, 160);
    if (name) pi.setSessionName(name);
  };
  // Prompts follow the session branch, so a resumed session lists its earlier prompts.
  let prompts = [];
  const savePrompts = () => { try { writeFileSync(` + string(promptsJSON) + `, JSON.stringify(prompts)); } catch {} };
  const textOf = content => typeof content === 'string' ? content : content.filter(part => part.type === 'text').map(part => part.text).join('\n');
  const loadPrompts = ctx => {
    prompts = ctx.sessionManager.getBranch().filter(entry => entry.type === 'message' && entry.message.role === 'user').map(entry => textOf(entry.message.content));
    savePrompts();
  };
  pi.on('session_start', (_event, ctx) => {
    status('idle');
    loadPrompts(ctx);
    if (prompts.length) nameSession(prompts[0]);
    reportSession(ctx);
  });
  pi.on('session_tree', (_event, ctx) => loadPrompts(ctx));
  pi.on('message_end', event => { if (event.message.role === 'user') { prompts.push(textOf(event.message.content)); savePrompts(); } });
  // Extensions may replace a message after message_end; the saved branch is final.
  pi.on('agent_end', (_event, ctx) => loadPrompts(ctx));
  pi.on('input', (event, ctx) => { if (event.source !== 'extension') { nameSession(event.text); reportSession(ctx); } });
  pi.on('session_info_changed', (_event, ctx) => reportSession(ctx));
  pi.on('agent_start', () => status('working'));
  // Retries and compaction recovery start again before the run settles.
  pi.on('agent_settled', () => status('done'));
  pi.on('session_shutdown', () => status('idle'));
}`
		args = " --extension " + ShellQuote(filepath.Join(dir, filename)) + " --append-system-prompt " + ShellQuote(AgentInstructions+"\nControl the saved project start command with libro application status|start|restart|stop|logs; see libro application --help. Application actions preserve the user’s active project and thread. Merge or discard this thread with libro thread; see libro thread --help.")
	case "opencode":
		filename = "opencode.mjs"
		content = `import { writeFileSync } from 'node:fs';
export default async function () {
  const sessions = new Map();
  // Prompts seen in this run: user message IDs per session in order, and their text parts.
  // The main session shown in the TUI is written to prompts.json.
  let root = '';
  const users = new Map();
  const texts = new Map();
  const others = new Set();
  const savePrompts = () => {
    const prompts = (users.get(root) || []).map(id => [...(texts.get(id)?.values() || [])].join('\n'));
    try { writeFileSync(` + string(promptsJSON) + `, JSON.stringify(prompts)); } catch {}
  };
  const status = () => {
    const states = [...sessions.values()];
    const value = states.includes('working') ? 'working' : states.includes('error') ? 'error' : states.length ? 'done' : 'idle';
    try { writeFileSync(` + string(pathJSON) + `, value); } catch {}
  };
  return { event: async ({ event }) => {
    const p = event.properties;
    if ((event.type === 'session.created' || event.type === 'session.updated') && !p.info.parentID) {
      try { writeFileSync(` + string(sessionJSON) + `, JSON.stringify({session_id:p.info.id})); } catch {}
      if (p.info.id !== root) { root = p.info.id; savePrompts(); }
    }
    const sessionID = p.sessionID || p.info?.sessionID || p.part?.sessionID;
    if (event.type === 'message.updated' && p.info.role === 'user') {
      if (!users.has(sessionID)) users.set(sessionID, []);
      if (!users.get(sessionID).includes(p.info.id)) users.get(sessionID).push(p.info.id);
      if (sessionID === root) savePrompts();
    }
    // Only user text is kept; assistant parts arrive in the same events.
    if (event.type === 'message.updated' && p.info.role !== 'user') { others.add(p.info.id); texts.delete(p.info.id); }
    if (event.type === 'message.part.updated' && p.part.type === 'text' && !p.part.synthetic && !others.has(p.part.messageID)) {
      if (!texts.has(p.part.messageID)) texts.set(p.part.messageID, new Map());
      texts.get(p.part.messageID).set(p.part.id, p.part.text);
      if (users.get(root)?.includes(p.part.messageID)) savePrompts();
    }
    if (event.type === 'session.status') {
      if (p.status.type !== 'idle') sessions.set(p.sessionID, 'working');
      else if (sessions.get(p.sessionID) !== 'error') sessions.set(p.sessionID, 'done');
    }
    else if (event.type === 'session.error') sessions.set(p.sessionID, 'error');
    else if (event.type === 'session.deleted') sessions.delete(p.info.id);
    else return;
    status();
  }};
}`
		// Inline configuration is merged with OpenCode's normal config. Preserve
		// existing inline settings and plugins, too.
		config := map[string]any{}
		if raw := os.Getenv("OPENCODE_CONFIG_CONTENT"); raw != "" {
			if err = json.Unmarshal([]byte(raw), &config); err != nil {
				break
			}
		}
		if config == nil {
			config = map[string]any{}
		}
		mcp, _ := config["mcp"].(map[string]any)
		if mcp == nil {
			mcp = map[string]any{}
		}
		mcp["libro"] = map[string]any{"type": "local", "command": []string{executable, "mcp"}, "enabled": true}
		config["mcp"] = mcp
		instructionsPath := filepath.Join(dir, "agent.md")
		if err = os.WriteFile(instructionsPath, []byte(AgentInstructions), 0600); err != nil {
			break
		}
		instructions, _ := config["instructions"].([]any)
		config["instructions"] = append(instructions, instructionsPath)
		plugins, _ := config["plugin"].([]any)
		config["plugin"] = append(plugins, "file://"+filepath.Join(dir, filename))
		encoded, _ := json.Marshal(config)
		a.env = []string{"OPENCODE_CONFIG_CONTENT=" + string(encoded)}
	case "agy":
		// Antigravity reports its state over OSC 7501 only after a terminal answers
		// its check. Its title command receives status JSON with the session ID; only
		// the ID is kept, not the account details. The empty output leaves the window
		// title blank. Settings passed here are never saved.
		a.env = []string{"AGY_CLI_OSC7501=on", "AGY_CLI_OSC7501_MESSAGES=brief"}
		data, _ := json.Marshal(map[string]any{"title": map[string]any{
			"type": "command", "command": `id=$(grep -o '"session_id"[[:space:]]*:[[:space:]]*"[^"]*"'); printf '{%s}' "$id" > ` + ShellQuote(filepath.Join(dir, "session")),
		}})
		filename, content = "agy.json", string(data)
		args = " --settings " + ShellQuote(filepath.Join(dir, filename))
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, filename), []byte(content), 0600)
	}
	if err != nil {
		a.cleanup()
		return command, nil, err
	}
	prepared := parts[1] + args + parts[2]
	return agentExitCommand(prepared), a, nil
}

const agentExitMarker = `; printf '\033]777;libro;exited\007'`

func agentExitCommand(command string) string { return command + agentExitMarker }

func (a *agentActivity) cleanup() {
	if a != nil && a.dir != "" {
		_ = os.RemoveAll(a.dir)
	}
}

func (s *TerminalSession) watchAgentActivity() {
	if s.activity == nil {
		return
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	var nextTitleRead time.Time
	for now := range ticker.C {
		s.mu.Lock()
		stopped := s.closed || s.agentEnded
		s.mu.Unlock()
		if stopped {
			return
		}
		s.readAgentSession()
		if s.activity.kind == "codex" && !now.Before(nextTitleRead) {
			s.readCodexTitle()
			s.findCodexRollout()
			nextTitleRead = now.Add(time.Second)
		}
		if s.activity.kind == "agy" && !now.Before(nextTitleRead) {
			s.readAgyTitle()
			nextTitleRead = now.Add(time.Second)
		}
		s.readAgentPrompts()
		if !s.activity.status.changed(s.activity.path) {
			continue
		}
		if data, err := os.ReadFile(s.activity.path); err == nil {
			s.setAgentStatus(string(data))
		}
	}
}

func (s *TerminalSession) readAgentSession() {
	if s.activity == nil || s.activity.dir == "" {
		return
	}
	path := filepath.Join(s.activity.dir, "session")
	if !s.activity.session.changed(path) {
		return
	}
	data, err := os.ReadFile(path)
	var payload struct {
		SessionID      string `json:"session_id"`
		Title          string `json:"title"`
		Prompt         string `json:"prompt"`
		TranscriptPath string `json:"transcript_path"`
	}
	if err == nil && json.Unmarshal(data, &payload) == nil && agentSessionPattern.MatchString(payload.SessionID) {
		s.setAgentStatus("session:" + payload.SessionID)
		s.agentMu.Lock()
		defer s.agentMu.Unlock()
		if s.activity.kind == "claude" {
			s.promptLog.source = payload.TranscriptPath
		}
		s.setAgentTitle(payload.Title, 2)
		if s.activity.kind == "claude" {
			s.mu.Lock()
			unnamed := s.agentTitle == ""
			s.mu.Unlock()
			if unnamed {
				// A resumed session keeps its original prompt, not the next follow-up.
				s.setAgentTitle(claudeFirstPrompt(payload.TranscriptPath), 1)
				s.setAgentTitle(payload.Prompt, 1)
			}
		}
	}
}

func (s *TerminalSession) setAgentStatus(status string) {
	if title, ok := strings.CutPrefix(status, "title:"); ok {
		s.agentMu.Lock()
		defer s.agentMu.Unlock()
		s.setAgentTitle(title, 2)
		return
	}
	if id, ok := strings.CutPrefix(status, "session:"); ok {
		if id == "" {
			s.agentMu.Lock()
			defer s.agentMu.Unlock()
			s.agentSessionID, s.codexSessionPrefix = "", ""
			s.clearAgentTitle()
			return
		}
		if s.activity != nil && s.activity.kind == "codex" && strings.HasSuffix(id, "...") {
			s.agentMu.Lock()
			s.codexSessionPrefix = strings.TrimSuffix(id, "...")
			s.agentMu.Unlock()
			return
		}
		if !agentSessionPattern.MatchString(id) {
			return
		}
		s.agentMu.Lock()
		defer s.agentMu.Unlock()
		s.codexSessionPrefix = ""
		s.updateAgentSession(id)
		return
	}
	switch status {
	case "idle", "working", "done", "input", "error", "exited":
	default:
		return
	}
	// The PTY exit marker and lifecycle file watcher can report concurrently.
	// Keep state changes and their websocket messages in the same order.
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	s.updateAgentStatus(status)
}

// updateAgentSession requires agentMu.
func (s *TerminalSession) updateAgentSession(id string) {
	if id == s.agentSessionID {
		return
	}
	// Titles seen before the first session ID belong to that session.
	if s.agentSessionID != "" {
		s.clearAgentTitle()
	}
	s.agentSessionID = id
	if s.reportSession != nil {
		s.reportSession(id)
	}
	// The old session's description refused titles until this report. Send the
	// current state again so a title or clear it refused takes effect now.
	s.mu.Lock()
	title, fallback, known := s.agentTitle, s.titlePriority == 1, s.agentTitle != "" || s.titleCleared
	s.mu.Unlock()
	if known {
		s.broadcast(terminalWSMessage{Type: "agent-title", Data: title, Fallback: fallback})
	}
}

// updateAgentStatus requires agentMu.
func (s *TerminalSession) updateAgentStatus(status string) {
	codex := s.activity != nil && s.activity.kind == "codex"
	// Codex shows Ready while spawned agents run; they wake it when finished.
	waiting := codex && status == "done" && (s.codexWaiting || s.codexReported != "done" && codexAgentsRunning(s.activity.codexHome, s.agentSessionID))
	if codex {
		s.codexReported = status
	}
	s.mu.Lock()
	if s.closed || s.agentEnded {
		s.mu.Unlock()
		return
	}
	if status == "exited" {
		// The PTY now runs a shell; Insert into agent must not paste there.
		s.agentEnded, s.agentPrompts = true, nil
		status = "idle"
		defer s.broadcast(terminalWSMessage{Type: "agent-prompts"})
	}
	// A freshly opened prompt is idle, not a completed task.
	if status == "done" && s.activity != nil && s.activity.kind == "codex" && !s.agentWorked {
		status = "idle"
	}
	// A question needs attention even while spawned agents still work.
	if status == "input" {
		status = "done"
	}
	if waiting && status == "done" {
		status = "working"
		if !s.codexWaiting {
			s.codexWaiting = true
			go s.waitCodexAgents()
		}
	}
	switch status {
	case "idle":
		s.agentWorked = false
	case "working":
		s.agentWorked = true
	}
	if status == s.agentStatus {
		s.mu.Unlock()
		return
	}
	s.agentStatus = status
	s.mu.Unlock()
	if s.managed != nil {
		s.managed.activity(status)
	}
	s.broadcast(terminalWSMessage{Type: "agent-status", Data: status})
}

func (s *TerminalSession) waitCodexAgents() {
	for running := true; running; {
		time.Sleep(time.Second)
		s.agentMu.Lock()
		id, reported := s.agentSessionID, s.codexReported
		s.agentMu.Unlock()
		s.mu.Lock()
		stopped := s.closed || s.agentEnded
		s.mu.Unlock()
		running = !stopped && reported == "done" && codexAgentsRunning(s.activity.codexHome, id)
	}
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	s.codexWaiting = false
	if s.codexReported == "done" {
		s.updateAgentStatus("done")
	}
}

// codexAgentsRunning reports whether agents spawned by a Codex thread are in a turn.
func codexAgentsRunning(home, threadID string) bool {
	if threadID == "" {
		return false
	}
	db := openCodexStateDB(home)
	if db == nil {
		return false
	}
	rows, err := db.Query(`SELECT t.rollout_path FROM thread_spawn_edges e JOIN threads t ON t.id = e.child_thread_id WHERE e.parent_thread_id = ? AND e.status = 'open'`, threadID)
	if err != nil {
		return false
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var path string
		if rows.Scan(&path) == nil && rolloutTurnRunning(path) {
			return true
		}
	}
	// A failed read finds no running child, like an empty one.
	_ = rows.Err()
	return false
}

// rolloutTurns follows child rollouts, so each check reads only what Codex appended.
var rolloutTurns = struct {
	sync.Mutex
	files map[string]*rolloutTurn
}{files: make(map[string]*rolloutTurn)}

type rolloutTurn struct {
	offset  int64
	running bool
	seen    time.Time
}

// rolloutTurnRunning reports whether the rollout's last turn started and has not ended.
func rolloutTurnRunning(path string) bool {
	rolloutTurns.Lock()
	defer rolloutTurns.Unlock()
	now := time.Now()
	for old, entry := range rolloutTurns.files {
		if old != path && now.Sub(entry.seen) > 15*time.Minute {
			delete(rolloutTurns.files, old)
		}
	}
	// Ignore rollouts abandoned mid-turn by a crashed or killed Codex.
	info, err := os.Stat(path)
	if err != nil || now.Sub(info.ModTime()) > 15*time.Minute {
		delete(rolloutTurns.files, path)
		return false
	}
	turn := rolloutTurns.files[path]
	if turn == nil || info.Size() < turn.offset {
		turn = &rolloutTurn{}
		rolloutTurns.files[path] = turn
	}
	turn.seen = now
	if info.Size() == turn.offset {
		return turn.running
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.NewSectionReader(file, turn.offset, info.Size()-turn.offset))
	if err != nil {
		return turn.running
	}
	// A line still being written is read again next time.
	data = data[:bytes.LastIndexByte(data, '\n')+1]
	turn.offset += int64(len(data))
	started := bytes.LastIndex(data, []byte(`"type":"task_started"`))
	ended := max(bytes.LastIndex(data, []byte(`"type":"task_complete"`)), bytes.LastIndex(data, []byte(`"type":"turn_aborted"`)))
	if started != ended {
		turn.running = started > ended
	}
	return turn.running
}

// codexHomeDir is the agent's CODEX_HOME, then Libro's, then ~/.codex.
func codexHomeDir(home string) string {
	if home == "" {
		home = os.Getenv("CODEX_HOME")
	}
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		home = filepath.Join(userHome, ".codex")
	}
	return home
}

// codexStateDBs keeps one read-only connection per Codex home. The folder is
// checked for a newer state file every few seconds, not on every title read.
var codexStateDBs = struct {
	sync.Mutex
	homes map[string]*codexStateDB
}{homes: make(map[string]*codexStateDB)}

type codexStateDB struct {
	path    string
	db      *sql.DB
	checked time.Time
}

// openCodexStateDB returns the shared connection; callers do not close it.
func openCodexStateDB(home string) *sql.DB {
	home = codexHomeDir(home)
	if home == "" {
		return nil
	}
	codexStateDBs.Lock()
	defer codexStateDBs.Unlock()
	cached := codexStateDBs.homes[home]
	if cached != nil && time.Since(cached.checked) < 5*time.Second {
		return cached.db
	}
	// Codex versions its state database file name.
	paths, _ := filepath.Glob(filepath.Join(home, "state_*.sqlite"))
	var dbPath string
	var newest time.Time
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil && info.ModTime().After(newest) {
			dbPath, newest = path, info.ModTime()
		}
	}
	if cached != nil && cached.path == dbPath {
		cached.checked = time.Now()
		return cached.db
	}
	if cached != nil && cached.db != nil {
		_ = cached.db.Close()
	}
	var db *sql.DB
	if dbPath != "" {
		if opened, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro&_pragma=busy_timeout(1000)"); err == nil {
			db = opened
			db.SetMaxIdleConns(1)
			db.SetConnMaxIdleTime(time.Minute)
		}
	}
	codexStateDBs.homes[home] = &codexStateDB{path: dbPath, db: db, checked: time.Now()}
	return db
}

// codexRolloutPath prefers Codex's exact index. Walking the standard rollout
// names reads the whole sessions folder, so callers that repeat use the index only.
func codexRolloutPath(home, sessionID string, walk bool) string {
	var path string
	if db := openCodexStateDB(home); db != nil {
		_ = db.QueryRow("SELECT rollout_path FROM threads WHERE id = ?", sessionID).Scan(&path)
	}
	if home = codexHomeDir(home); path != "" || !walk || home == "" {
		return path
	}
	_ = filepath.WalkDir(filepath.Join(home, "sessions"), func(candidate string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && strings.HasSuffix(entry.Name(), "-"+sessionID+".jsonl") {
			path = candidate
			return fs.SkipAll
		}
		return nil
	})
	return path
}

var codexStates = map[string]bool{"Working": true, "Thinking": true, "Waiting": true, "Ready": true, "Starting": true, "Action Required": true, "[ ! ] Action Required": true, "[ . ] Action Required": true, "": true}

// Parse only OSC title reports, including sequences split across PTY reads.
// Arbitrary terminal text and periods without output are never completion signals.
func (a *agentActivity) output(data []byte, report func(string)) {
	if a == nil {
		return
	}
	for _, b := range data {
		if a.inOSC {
			if b == 7 || (a.escape && b == '\\') {
				title := strings.TrimSuffix(string(a.osc), "\x1b")
				if title == "777;libro;exited" {
					report("exited")
				}
				state, threadTitle, _ := strings.Cut(title[min(len(title), 2):], " | ")
				// Only Codex titles carry its state. A shell title after Codex exits does not.
				if a.kind == "codex" && (strings.HasPrefix(title, "0;") || strings.HasPrefix(title, "2;")) && codexStates[state] {
					var session string
					if match := codexSessionPattern.FindStringSubmatch(threadTitle); match != nil {
						session = match[1]
					}
					// /new drops the session ID, then shows the new one. The thread
					// name may blink while working, so it is not a session signal.
					if !sameCodexSession(a.codexSession, session) {
						if a.codexSession != "" {
							report("session:")
							report("idle")
						}
						if session != "" {
							report("session:" + session)
						}
					}
					a.codexSession = session
					switch state {
					case "Working", "Thinking", "Waiting":
						report("working")
					case "Ready":
						report("done")
					case "Action Required", "[ ! ] Action Required", "[ . ] Action Required":
						report("input")
					case "Starting", "":
						report("idle")
					}
				}
				if state, ok := strings.CutPrefix(title, "7501;"); ok && a.kind == "agy" {
					status := agyStatus(state)
					// The saved account loads at startup behind a brief sign-in report.
					if status == "auth" && !a.agyStarted {
						status = ""
					} else if status == "auth" {
						status = "input"
					} else if status != "" {
						a.agyStarted = true
					}
					if status != "" {
						report(status)
					}
				}
				if strings.HasPrefix(title, "0;") || strings.HasPrefix(title, "2;") {
					if name := agentWindowTitle(a.kind, title[2:]); name != "" {
						report("title:" + name)
					}
				}
				a.inOSC, a.escape, a.osc = false, false, nil
				continue
			}
			if len(a.osc) >= 1024 {
				a.inOSC, a.osc = false, nil
			} else {
				a.osc = append(a.osc, b)
			}
		} else if a.escape && b == ']' {
			a.inOSC, a.osc = true, nil
		}
		a.escape = b == 27
	}
}

// agyStatus maps an OSC 7501 report such as "state=blocked:kind=permission:app=antigravity".
// A sign-in request is reported as "auth".
func agyStatus(report string) string {
	fields := map[string]string{}
	for field := range strings.SplitSeq(report, ":") {
		key, value, _ := strings.Cut(field, "=")
		fields[key] = value
	}
	switch fields["state"] {
	case "idle", "working", "done":
		return fields["state"]
	case "blocked":
		if fields["kind"] == "auth" {
			return "auth"
		}
		return "input"
	case "failed", "error":
		return "error"
	}
	return ""
}

// sameCodexSession compares IDs that Codex may abbreviate with "...".
func sameCodexSession(a, b string) bool {
	a, b = strings.TrimSuffix(a, "..."), strings.TrimSuffix(b, "...")
	if a == "" || b == "" {
		return a == b
	}
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

// ResumeAgentCommand preserves configured flags and uses the agent's session selector.
func ResumeAgentCommand(command, sessionID, model, effort string) string {
	if sessionID == "" {
		return command
	}
	parts := agentCommandPattern.FindStringSubmatch(strings.TrimSpace(command))
	if parts == nil {
		return command
	}
	kind := filepath.Base(parts[1])
	if kind == "ollama" {
		launch := ollamaClaudePattern.FindStringSubmatch(parts[2])
		if launch == nil {
			return command
		}
		return parts[1] + launch[1] + " --" + launch[2] + " --resume " + ShellQuote(sessionID)
	}
	hasModel, hasEffort := configuredSettings(command, kind)
	switch kind {
	case "codex":
		if model != "" && !hasModel {
			parts[2] += " -c " + ShellQuote("model="+configString(model))
		}
		if effort != "" && !hasEffort {
			parts[2] += " -c " + ShellQuote("model_reasoning_effort="+configString(effort))
		}
		return parts[1] + " resume " + ShellQuote(sessionID) + parts[2]
	case "claude":
		if model != "" && !hasModel {
			command += " --model " + ShellQuote(model)
		}
		if effort != "" && !hasEffort {
			command += " --effort " + ShellQuote(effort)
		}
		return command + " --resume " + ShellQuote(sessionID)
	case "pi", "opencode":
		return command + " --session " + ShellQuote(sessionID)
	case "agy":
		return command + " --conversation " + ShellQuote(sessionID)
	default:
		return command
	}
}

// configuredSettings reports whether the command's own arguments set the model
// or effort. Quoted text such as a prompt that mentions --model does not count.
func configuredSettings(command, kind string) (model, effort bool) {
	args := shellWords(command)
	for i, arg := range args {
		name, value, hasValue := strings.Cut(arg, "=")
		switch {
		case name == "--model" || name == "-m":
			model = true
		case name == "--effort" && kind == "claude":
			effort = true
		case (name == "-c" || name == "--config") && kind == "codex":
			if !hasValue && i+1 < len(args) {
				value = args[i+1]
			}
			key, _, _ := strings.Cut(value, "=")
			model = model || strings.TrimSpace(key) == "model"
			effort = effort || strings.TrimSpace(key) == "model_reasoning_effort"
		}
	}
	return model, effort
}

// shellWords splits a command into arguments like a POSIX shell, without expansion.
func shellWords(command string) []string {
	var words []string
	var word strings.Builder
	inWord := false
	var quote rune
	escaped := false
	for _, c := range command {
		switch {
		case escaped:
			word.WriteRune(c)
			escaped, inWord = false, true
		case quote == '\'':
			if c == '\'' {
				quote = 0
			} else {
				word.WriteRune(c)
			}
		case c == '\\' && quote != '\'':
			escaped = true
		case quote == '"':
			if c == '"' {
				quote = 0
			} else {
				word.WriteRune(c)
			}
		case c == '\'' || c == '"':
			quote, inWord = c, true
		case c == ' ' || c == '\t' || c == '\n':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteRune(c)
			inWord = true
		}
	}
	if inWord {
		words = append(words, word.String())
	}
	return words
}

// JSON string quoting also produces TOML basic strings for Codex config values.
func configString(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}

// RecoverAgentSettings reads only model metadata from the exact agent session.
// Missing files and unsupported agents leave the launch command unchanged.
func RecoverAgentSettings(command, sessionID, codexHome string) (string, string) {
	parts := agentCommandPattern.FindStringSubmatch(strings.TrimSpace(command))
	if parts == nil || !agentSessionPattern.MatchString(sessionID) {
		return "", ""
	}
	var path string
	kind := filepath.Base(parts[1])
	switch kind {
	case "codex":
		path = codexRolloutPath(codexHome, sessionID, true)
	case "claude":
		home, _ := os.UserHomeDir()
		paths, _ := filepath.Glob(filepath.Join(home, ".claude", "projects", "*", sessionID+".jsonl"))
		if len(paths) == 1 {
			path = paths[0]
		}
	default:
		return "", ""
	}
	file, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 16<<20)
	var model, effort string
	for scanner.Scan() {
		var entry struct {
			Type    string `json:"type"`
			Effort  string `json:"effort"`
			Payload struct {
				Model           string `json:"model"`
				Effort          string `json:"effort"`
				ReasoningEffort string `json:"reasoning_effort"`
			} `json:"payload"`
			Message struct {
				Model  string `json:"model"`
				Effort string `json:"effort"`
			} `json:"message"`
		}
		if json.Unmarshal(scanner.Bytes(), &entry) != nil {
			continue
		}
		if kind == "codex" && entry.Type == "turn_context" {
			model, effort = entry.Payload.Model, entry.Payload.Effort
			if effort == "" {
				effort = entry.Payload.ReasoningEffort
			}
		} else if kind == "claude" && entry.Type == "assistant" && entry.Message.Model != "" && entry.Message.Model != "<synthetic>" {
			model, effort = entry.Message.Model, entry.Message.Effort
			if effort == "" {
				effort = entry.Effort
			}
		}
	}
	if scanner.Err() != nil {
		return "", ""
	}
	return model, effort
}

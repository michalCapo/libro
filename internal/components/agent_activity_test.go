package components

import (
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCodexActivityAcrossPTYChunks(t *testing.T) {
	a := &agentActivity{kind: "codex"}
	var got []string
	for _, chunk := range []string{"Ready in ordinary output", "\x1b", "]0;Work", "ing\x07", "\x1b]2;Thinking\x1b", "\\", "\x1b]0;Ready\x07", "\x1b]2;Working | Fix sidebar\x07", "\x1b]0;[ ! ] Action Req", "uired | Fix sidebar\x07", "\x1b]2;Ready | Fix sidebar\x07", "\x1b]777;libro;exited\x07"} {
		a.output([]byte(chunk), func(status string) { got = append(got, status) })
	}
	if want := []string{"working", "working", "done", "working", "title:Fix sidebar", "input", "title:Fix sidebar", "done", "title:Fix sidebar", "exited"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("statuses = %v, want %v", got, want)
	}
}

func TestAgyActivity(t *testing.T) {
	command, a, err := prepareAgentActivity("agy --model example")
	if err != nil {
		t.Fatal(err)
	}
	defer a.cleanup()
	if !strings.HasPrefix(command, "agy --settings ") || !strings.Contains(command, " --model example") || !slices.Contains(a.env, "AGY_CLI_OSC7501=on") {
		t.Fatalf("launch = %s, env = %v", command, a.env)
	}
	var got []string
	for _, chunk := range []string{"\x1b]7501;state=blocked:kind=auth:app=antigravity:msg=U2lnbg==\x07", "\x1b]7501;state=idle:app=antigravity\x07", "\x1b]7501;state=work", "ing:app=antigravity\x1b\\", "\x1b]7501;state=blocked:kind=permission:app=antigravity\x07", "\x1b]7501;state=done:app=antigravity:msg=aGVsbG8=\x07", "\x1b]7501;state=failed:app=antigravity\x07", "\x1b]7501;state=blocked:kind=auth:app=antigravity\x07", "\x1b]2;\x07"} {
		a.output([]byte(chunk), func(status string) { got = append(got, status) })
	}
	if want := []string{"idle", "working", "input", "done", "error", "input"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("statuses = %v, want %v", got, want)
	}
	// Antigravity runs the title command with its status JSON on stdin.
	var settings struct{ Title struct{ Command string } }
	data, err := os.ReadFile(filepath.Join(a.dir, "agy.json"))
	if err != nil || json.Unmarshal(data, &settings) != nil {
		t.Fatalf("settings: %v %s", err, data)
	}
	cmd := exec.Command("sh", "-c", settings.Title.Command)
	cmd.Stdin = strings.NewReader(`{"cwd":"/tmp","session_id":"d12fb81e-1022-4def-b8d4-a9186b923e08","email":"user@example.com"}`)
	if output, err := cmd.CombinedOutput(); err != nil || len(output) != 0 {
		t.Fatalf("title command: %v: %q", err, output)
	}
	if saved, _ := os.ReadFile(filepath.Join(a.dir, "session")); strings.Contains(string(saved), "email") {
		t.Fatalf("account details saved: %s", saved)
	}
	var sessions []string
	s := &TerminalSession{activity: a, reportSession: func(id string) { sessions = append(sessions, id) }}
	s.readAgentSession()
	if !reflect.DeepEqual(sessions, []string{"d12fb81e-1022-4def-b8d4-a9186b923e08"}) {
		t.Fatalf("sessions = %v", sessions)
	}
}

func TestAgentActivityStartupAndExit(t *testing.T) {
	s := &TerminalSession{activity: &agentActivity{kind: "codex"}}
	for _, step := range []struct{ input, want string }{
		{"idle", "idle"}, {"done", "idle"}, {"working", "working"},
		{"done", "done"}, {"working", "working"}, {"exited", "idle"},
		{"working", "idle"}, // A stale file read must not revive an exited agent.
	} {
		s.setAgentStatus(step.input)
		if s.agentStatus != step.want {
			t.Fatalf("after %s: got %s, want %s", step.input, s.agentStatus, step.want)
		}
	}
}

func TestAgentLaunchIntegration(t *testing.T) {
	for _, kind := range []string{"codex", "claude", "pi", "opencode"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("OPENCODE_CONFIG_CONTENT", `{"theme":"existing","plugin":["existing-plugin"],"instructions":["existing.md"]}`)
			command, activity, err := prepareAgentActivity(kind + " --help")
			if err != nil {
				t.Fatal(err)
			}
			defer activity.cleanup()
			if !strings.Contains(command, " --help") || activity.kind != kind {
				t.Fatalf("launch lost arguments or identity: %s", command)
			}
			if kind != "opencode" && !strings.Contains(command, map[string]string{"codex": "mcp_servers.libro", "claude": "--mcp-config", "pi": "--append-system-prompt"}[kind]) {
				t.Fatal("Libro discovery missing")
			}
			if kind == "codex" && !strings.Contains(command, `tui.terminal_title=["run-state","session-id","thread-name","activity"]`) {
				t.Fatal("Codex titles must include the session ID for resume and activity for questions")
			}
			if kind != "opencode" && !strings.Contains(command, "Do not launch a separate application server") {
				t.Fatal("application ownership instructions missing at startup")
			}
			if kind == "opencode" {
				var config map[string]any
				if err := json.Unmarshal([]byte(strings.TrimPrefix(activity.env[0], "OPENCODE_CONFIG_CONTENT=")), &config); err != nil {
					t.Fatal(err)
				}
				if config["mcp"].(map[string]any)["libro"] == nil {
					t.Fatal("Libro MCP missing")
				}
				instructions := config["instructions"].([]any)
				if len(instructions) != 2 || instructions[0] != "existing.md" {
					t.Fatal("existing instructions lost")
				}
				data, err := os.ReadFile(instructions[1].(string))
				if err != nil || string(data) != AgentInstructions {
					t.Fatal("application startup instructions missing")
				}
				if config["theme"] != "existing" || len(config["plugin"].([]any)) != 2 {
					t.Fatal("existing config lost")
				}
			}
		})
	}
	command := "bash -l"
	if got, activity, err := prepareAgentActivity(command); got != command || activity != nil || err != nil {
		t.Fatal("ordinary terminal changed")
	}
}

func TestClaudeActivityHooks(t *testing.T) {
	_, activity, err := prepareAgentActivity("claude")
	if err != nil {
		t.Fatal(err)
	}
	defer activity.cleanup()
	data, err := os.ReadFile(filepath.Join(activity.dir, "claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Hooks       map[string][]struct{ Hooks []struct{ Command string } }
		Permissions struct{ Allow []string }
	}
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(config.Permissions.Allow, []string{"mcp__libro__application", "mcp__libro__children", "mcp__libro__thread", "mcp__libro__repositories"}) {
		t.Fatalf("Libro permissions = %v", config.Permissions.Allow)
	}
	for _, step := range []struct{ event, input, want string }{
		{"UserPromptSubmit", "", "working"},
		{"PreToolUse", `{"tool_name":"Bash"}`, "working"},
		{"PreToolUse", `{"tool_name":"AskUserQuestion"}`, "done"},
		{"PreToolUse", `{"agent_id":"background","tool_name":"Bash"}`, "done"},
		{"PostToolUse", `{"agent_id":"background","tool_name":"Bash"}`, "done"},
		{"PostToolUseFailure", `{"agent_id":"background","tool_name":"Bash"}`, "done"},
		{"PostToolUse", `{"tool_name":"AskUserQuestion"}`, "working"},
		{"PreToolUse", "{\n  \"tool_name\": \"AskUserQuestion\"\n}", "done"},
		{"PostToolUseFailure", `{"tool_name":"AskUserQuestion"}`, "working"},
		{"PreToolUse", `{"tool_name":"Bash","tool_input":{"command":"echo \"tool_name\":\"AskUserQuestion\""}}`, "working"},
		{"PreToolUse", `{"tool_name":"ExitPlanMode"}`, "done"},
		{"PostToolUse", `{"tool_name":"ExitPlanMode"}`, "working"},
		{"PermissionRequest", `{"agent_id":"background","tool_name":"Bash"}`, "working"},
		{"PermissionRequest", `{"tool_name":"Bash"}`, "done"},
		{"PostToolUse", `{"tool_name":"Bash"}`, "working"},
		{"Stop", `{"background_tasks":[{"id":"bfie1eo73","type":"shell","status":"running","description":"Run sleep in background","command":"sleep 20"}],"session_crons":[]}`, "working"},
		{"Stop", `{"background_tasks":[{"id":"ad37c8a4746a77eae","type":"subagent","status":"running","description":"Reply hi","agent_type":"general-purpose"}],"session_crons":[]}`, "working"},
		{"Stop", `{"background_tasks":[{"id":"a1","type":"subagent","status":"completed"},{"id":"a2","type":"subagent","status":"failed"},{"id":"b1","type":"shell","status":"killed"}]}`, "done"},
		{"Stop", `{"background_tasks":[{"id":"w1","type":"artifact_watch","status":"running"}]}`, "done"},
		{"Stop", `{"background_tasks":[{"id":"a1","type":"subagent","status":"completed","description":"echo {\"type\":\"shell\",\"status\":\"running\"}"}]}`, "done"},
		{"Stop", `{"background_tasks":[{"id":"a1","type":"subagent","status":"completed"},{"id":"w1","type":"artifact_watch","status":"running"},{"id":"b1","type":"shell","status":"running","command":"make {a,b}"}]}`, "working"},
		{"Stop", "{\n  \"background_tasks\": [\n    {\n      \"type\": \"shell\",\n      \"status\": \"running\"\n    }\n  ]\n}", "working"},
		{"Stop", `{"background_tasks":[],"session_crons":[]}`, "done"}, {"Stop", "{}", "done"},
		{"StopFailure", "", "error"}, {"SessionEnd", "", "idle"}, {"SessionStart", "", "idle"},
		{"UserPromptSubmit", "", "working"}, {"SessionStart", `{"source":"compact"}`, "working"},
		{"PreCompact", `{"trigger":"auto"}`, "working"}, {"PreCompact", `{"trigger":"manual"}`, "idle"},
	} {
		hook := exec.Command("sh", "-c", config.Hooks[step.event][0].Hooks[0].Command)
		hook.Stdin = strings.NewReader(step.input)
		if output, err := hook.CombinedOutput(); err != nil {
			t.Fatalf("hook failed: %v: %s", err, output)
		}
		got, _ := os.ReadFile(activity.path)
		if string(got) != step.want {
			t.Fatalf("%s: %s, want %s", step.event, got, step.want)
		}
	}
}

func TestCodexWaitsForSpawnedAgents(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	db, err := sql.Open("sqlite", filepath.Join(home, "state_5.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	child := filepath.Join(home, "child.jsonl")
	if _, err := db.Exec(`CREATE TABLE threads (id TEXT PRIMARY KEY, rollout_path TEXT NOT NULL);
CREATE TABLE thread_spawn_edges (parent_thread_id TEXT NOT NULL, child_thread_id TEXT NOT NULL PRIMARY KEY, status TEXT NOT NULL);
INSERT INTO threads VALUES ('child', ?);
INSERT INTO thread_spawn_edges VALUES ('parent', 'child', 'open');`, child); err != nil {
		t.Fatal(err)
	}
	write := func(events ...string) {
		var lines strings.Builder
		for _, event := range events {
			lines.WriteString(`{"type":"event_msg","payload":{"type":"`)
			lines.WriteString(event)
			lines.WriteString(`"}}` + "\n")
		}
		if err := os.WriteFile(child, []byte(lines.String()), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("task_started")
	s := &TerminalSession{activity: &agentActivity{kind: "codex"}, agentSessionID: "parent"}
	for _, step := range []struct{ input, want string }{{"working", "working"}, {"done", "working"}, {"done", "working"}} {
		s.setAgentStatus(step.input)
		if s.agentStatus != step.want {
			t.Fatalf("after %s: got %s, want %s", step.input, s.agentStatus, step.want)
		}
	}
	// Input must remain visible while child agents run, including blink frames.
	for _, title := range []string{"[ ! ] Action Required", "[ . ] Action Required"} {
		s.activity.output([]byte("\x1b]0;"+title+"\x07"), s.setAgentStatus)
		if s.agentStatus != "done" {
			t.Fatalf("question status = %s while spawned agent runs", s.agentStatus)
		}
	}
	s.setAgentStatus("working") // The answer resumes the parent turn.
	if s.agentStatus != "working" {
		t.Fatalf("answer status = %s", s.agentStatus)
	}
	s.setAgentStatus("done")
	write("task_started", "task_complete")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		s.mu.Lock()
		status := s.agentStatus
		s.mu.Unlock()
		if status == "done" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("status = %s after spawned agent finished", status)
		}
	}
	write("task_started", "turn_aborted")
	if codexAgentsRunning("", "parent") {
		t.Fatal("aborted agent reported running")
	}
}

func TestOllamaClaudeActivity(t *testing.T) {
	for _, test := range []struct{ command, prefix, suffix string }{
		{"ollama launch claude", "ollama launch claude --", ""},
		{"ollama launch claude --model kimi-k3:cloud", "ollama launch claude --model kimi-k3:cloud --", ""},
		{"/usr/bin/ollama launch claude --model 'some model' --yes -- --resume", "/usr/bin/ollama launch claude --model 'some model' --yes --", " --resume"},
		{"ollama launch claude -y --model=kimi-k3:cloud --", "ollama launch claude -y --model=kimi-k3:cloud --", ""},
	} {
		t.Run(test.command, func(t *testing.T) {
			command, activity, err := prepareAgentActivity(test.command)
			if err != nil || activity == nil {
				t.Fatalf("missing integration: %v", err)
			}
			defer activity.cleanup()
			executable, _ := os.Executable()
			mcp, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"libro": map[string]any{"command": executable, "args": []string{"mcp"}}}})
			want := agentExitCommand(test.prefix + " --settings " + ShellQuote(filepath.Join(activity.dir, "claude.json")) + " --mcp-config " + ShellQuote(string(mcp)) + " --append-system-prompt " + ShellQuote(AgentInstructions) + test.suffix)
			if command != want || activity.kind != "claude" {
				t.Fatalf("launch = %q, want %q", command, want)
			}
			if _, err := os.Stat(filepath.Join(activity.dir, "claude.json")); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, command := range []string{"ollama launch", "ollama launch claude --config", "ollama launch claude --restore", "ollama launch opencode", "ollama run claude"} {
		got, activity, err := prepareAgentActivity(command)
		if got != command || activity != nil || err != nil {
			activity.cleanup()
			t.Fatalf("unrelated launch changed: %s", command)
		}
	}
}

func TestPiAndOpenCodeLifecycle(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node unavailable")
	}
	for _, kind := range []string{"pi", "opencode"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("OPENCODE_CONFIG_CONTENT", "")
			_, activity, err := prepareAgentActivity(kind)
			if err != nil {
				t.Fatal(err)
			}
			defer activity.cleanup()
			script := `import { readFileSync } from 'node:fs';
import { pathToFileURL } from 'node:url';
import assert from 'node:assert/strict';
const plugin = (await import(pathToFileURL(process.argv[1]))).default;
const check = expected => assert.equal(readFileSync(process.argv[2], 'utf8'), expected);
const prompts = () => JSON.parse(readFileSync(process.argv[2].replace(/status$/, 'prompts.json'), 'utf8'));
`
			if kind == "pi" {
				script += `const hooks = {};
let name;
plugin({on:(event, handler) => hooks[event] = handler, getSessionName:() => name, setSessionName:value => name = value});
const ctx = {sessionManager:{getSessionId:() => 'pi-session', getBranch:() => []}};
hooks.input({text:'Fix\n login', source:'interactive'}, ctx);
assert.equal(name, 'Fix login');
const metadata = () => JSON.parse(readFileSync(process.argv[2].replace(/status$/, 'session'), 'utf8'));
assert.equal(metadata().title, 'Fix login');
hooks.input({text:'Second prompt', source:'interactive'}, ctx);
assert.equal(name, 'Fix login');
assert.equal(metadata().title, 'Fix login');
name = 'Renamed session';
hooks.session_info_changed({name}, ctx);
assert.equal(metadata().title, 'Renamed session');
name = undefined;
hooks.input({text:'Extension instructions', source:'extension'});
assert.equal(name, undefined);
hooks.session_start({reason:'resume'}, {sessionManager:{getSessionId:() => 'resumed', getBranch:() => [{type:'message', message:{role:'user', content:[{type:'image'}, {type:'text', text:'Restore title'}]}}]}});
assert.equal(name, 'Restore title');
assert.equal(metadata().title, 'Restore title');
assert.equal(metadata().session_id, 'resumed');
assert.deepEqual(prompts(), ['Restore title']);
hooks.message_end({message:{role:'user', content:'Next\nstep'}});
hooks.message_end({message:{role:'assistant', content:[{type:'text', text:'Answer'}]}});
assert.deepEqual(prompts(), ['Restore title', 'Next\nstep']);
hooks.session_tree({}, {sessionManager:{getBranch:() => []}});
assert.deepEqual(prompts(), []);
hooks.agent_start({}); check('working');
hooks.agent_settled({aborted:false}); check('done');
hooks.session_start({reason:'new'}, ctx); check('idle');
assert.equal(JSON.parse(readFileSync(process.argv[2].replace(/status$/, 'session'), 'utf8')).session_id, 'pi-session');
hooks.agent_start({}); check('working');
hooks.session_shutdown({}); check('idle');`
			} else {
				script += `const hooks = await plugin();
await hooks.event({event:{type:'session.created',properties:{info:{id:'parent-session'}}}});
await hooks.event({event:{type:'session.created',properties:{info:{id:'child-session',parentID:'parent-session'}}}});
assert.equal(JSON.parse(readFileSync(process.argv[2].replace(/status$/, 'session'), 'utf8')).session_id, 'parent-session');
const message = (sessionID, id, role) => hooks.event({event:{type:'message.updated',properties:{sessionID,info:{id,sessionID,role}}}});
const part = (sessionID, messageID, id, text, extra) => hooks.event({event:{type:'message.part.updated',properties:{sessionID,part:{id,messageID,sessionID,type:'text',text,...extra}}}});
await part('parent-session', 'm1', 'p1', 'Fix');
await message('parent-session', 'm1', 'user');
await part('parent-session', 'm1', 'p1', 'Fix login');
await part('parent-session', 'm1', 'p2', 'Context', {synthetic:true});
await message('parent-session', 'a1', 'assistant');
await part('parent-session', 'a1', 'p3', 'Answer');
await message('child-session', 'c1', 'user');
await part('child-session', 'c1', 'p4', 'Subtask');
assert.deepEqual(prompts(), ['Fix login']);
// A prompt sent before the switch event belongs to its session; switching back keeps each list.
await message('other-session', 'o1', 'user');
await part('other-session', 'o1', 'p5', 'Other task');
await hooks.event({event:{type:'session.updated',properties:{info:{id:'other-session'}}}});
assert.deepEqual(prompts(), ['Other task']);
await hooks.event({event:{type:'session.updated',properties:{info:{id:'parent-session'}}}});
assert.deepEqual(prompts(), ['Fix login']);
const send = (sessionID, type) => hooks.event({event:{type:'session.status',properties:{sessionID,status:{type}}}});
await send('a','busy'); check('working');
await send('b','busy'); check('working');
await send('a','idle'); check('working');
await send('b','retry'); check('working');
await send('b','idle'); check('done');
await send('a','busy'); check('working');
await hooks.event({event:{type:'session.error',properties:{sessionID:'a'}}}); check('error');
await send('a','idle'); check('error');`
			}
			cmd := exec.Command("node", "--input-type=module", "-e", script, filepath.Join(activity.dir, kind+".mjs"), activity.path)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("lifecycle failed: %v: %s", err, output)
			}
		})
	}
}

func TestCodexActivityNewSession(t *testing.T) {
	// Titles captured from Codex 0.160 across /new.
	const old, next = "01a101e9-e968-7e01-8597-97c1f...", "01a101ea-6f5f-71c3-b1cd-2f28c..."
	s := &TerminalSession{activity: &agentActivity{kind: "codex"}, clients: make(map[*terminalClient]bool)}
	for _, step := range []struct{ title, want string }{
		{"Ready", "idle"},
		{"Ready | " + old, "idle"},
		{"Action Required | " + old, "done"}, // A startup question also needs attention.
		{"Working | " + old, "working"},
		{"Working | " + old + " ⠼ | ⠼", "working"},
		{"Working | " + old, "working"}, // The thread name blinks while working.
		{"Working | " + old + " | Say hi", "working"},
		{"Waiting | " + old + " | Say hi", "working"}, // Background commands are still work.
		{"[ ! ] Action Required | " + old + " | Say hi", "done"},
		{"[ . ] Action Required | " + old + " | Say hi", "done"},
		{"Thinking | " + old + " | Say hi", "working"},
		{"Ready | " + old + " | Say hi", "done"},
		{"Ready", "idle"},
		{"Ready | " + next, "idle"},
		{"Working | " + next, "working"},
		{"Ready | " + next + " | Say bye", "done"},
	} {
		s.activity.output([]byte("\x1b]2;"+step.title+"\x07"), s.setAgentStatus)
		if s.agentStatus != step.want {
			t.Fatalf("after %s: got %s, want %s", step.title, s.agentStatus, step.want)
		}
		if step.title == "Ready" && (s.agentTitle != "" || s.codexSessionPrefix != "") {
			t.Fatalf("new session kept %q, %q", s.agentTitle, s.codexSessionPrefix)
		}
	}
	// The shell's own title after Codex exits is not a new session.
	s.activity.output([]byte("\x1b]0;capo@fedora:~/project\x07"), s.setAgentStatus)
	if s.agentTitle != "Say bye" || s.codexSessionPrefix != strings.TrimSuffix(next, "...") {
		t.Fatalf("title %q, session %q", s.agentTitle, s.codexSessionPrefix)
	}
}

func TestResumeAgentCommand(t *testing.T) {
	for _, test := range []struct{ command, want string }{
		{"codex --model example", "codex resume 'session-123' --model example"},
		{"/usr/bin/claude --model example", "/usr/bin/claude --model example --resume 'session-123'"},
		{"pi --model example", "pi --model example --session 'session-123'"},
		{"opencode", "opencode --session 'session-123'"},
		{"agy --model example", "agy --model example --conversation 'session-123'"},
		{"ollama launch claude --model 'some model' --yes", "ollama launch claude --model 'some model' --yes -- --resume 'session-123'"},
		{"ollama launch claude -- --verbose", "ollama launch claude -- --verbose --resume 'session-123'"},
	} {
		if got := ResumeAgentCommand(test.command, "session-123", "", ""); got != test.want {
			t.Errorf("resume %q = %q, want %q", test.command, got, test.want)
		}
		if got := ResumeAgentCommand(test.command, "", "", ""); got != test.command {
			t.Errorf("new launch changed: %q", got)
		}
	}
	if got := ResumeAgentCommand("pi", "a'; echo injected", "", ""); got != `pi --session 'a'"'"'; echo injected'` {
		t.Fatalf("session argument not quoted: %s", got)
	}
}

func TestAgentSessionCapture(t *testing.T) {
	const id = "01a0c304-7225-78c3-b807-123456789abc"
	var got []string
	s := &TerminalSession{activity: &agentActivity{kind: "codex"}, reportSession: func(id string) { got = append(got, id) }}
	for _, chunk := range []string{"\x1b]0;Ready | 01a0c304-", "7225-78c3-b807-123456789abc | Fix login\x07", "\x1b]0;Working | " + id + " ⠋ | Fix login\x07"} {
		s.activity.output([]byte(chunk), s.setAgentStatus)
	}
	if !reflect.DeepEqual(got, []string{id}) {
		t.Fatalf("session reports = %v", got)
	}
	_, activity, err := prepareAgentActivity("claude")
	if err != nil {
		t.Fatal(err)
	}
	defer activity.cleanup()
	data, err := os.ReadFile(filepath.Join(activity.dir, "claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Hooks map[string][]struct{ Hooks []struct{ Command string } }
	}
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", config.Hooks["SessionStart"][0].Hooks[0].Command)
	cmd.Stdin = strings.NewReader(`{"session_id":"claude-session"}`)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("hook: %v: %s", err, output)
	}
	s.activity = activity
	s.readAgentSession()
	if !reflect.DeepEqual(got, []string{id, "claude-session"}) {
		t.Fatalf("hook session reports = %v", got)
	}
}

func TestRolloutTurnReadsAppendedLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	appendLine := func(line string) {
		t.Helper()
		file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = file.WriteString(line)
		if closeErr := file.Close(); err != nil || closeErr != nil {
			t.Fatal(err, closeErr)
		}
	}
	appendLine(`{"type":"event_msg","payload":{"type":"task_started"}}` + "\n")
	if !rolloutTurnRunning(path) {
		t.Fatal("a started turn is not running")
	}
	appendLine(`{"type":"event_msg","payload":{"type":"token_count"}}` + "\n")
	if !rolloutTurnRunning(path) {
		t.Fatal("other events ended the turn")
	}
	appendLine(`{"type":"event_msg","payload":{"type":"task_complete"}}` + "\n" + `{"type":"event_msg","payload":{"type":"task_star`)
	if rolloutTurnRunning(path) {
		t.Fatal("a completed turn still runs")
	}
	appendLine(`ted"}}` + "\n")
	if !rolloutTurnRunning(path) {
		t.Fatal("a turn split across writes was missed")
	}
}

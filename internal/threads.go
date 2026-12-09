package libro

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"path/filepath"
	"slices"
	"strings"

	"libro/internal/components"

	r "github.com/michalCapo/g-sui/ui"
)

// Thread is a single agent session with its own tool state. Project and Path
// keep project-backed threads in the directory where they were created.
type Thread struct {
	Managed      bool   `json:"managed,omitempty"`
	ID           string `json:"id"`
	Name         string `json:"name"`
	Archived     bool   `json:"archived"`
	Project      string `json:"project,omitempty"`
	Path         string `json:"-"`
	SessionID    string `json:"-"`
	AgentID      string `json:"-"`
	AgentCommand string `json:"-"`
	AgentModel   string `json:"-"`
	AgentEffort  string `json:"-"`
}

func loadThreads() []Thread {
	rows, err := db.Query("SELECT id, name, archived, project, path, session_id, agent_id, agent_command, agent_model, agent_effort FROM threads WHERE project = '' ORDER BY rowid")
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	var threads []Thread
	for rows.Next() {
		var thread Thread
		if rows.Scan(&thread.ID, &thread.Name, &thread.Archived, &thread.Project, &thread.Path, &thread.SessionID, &thread.AgentID, &thread.AgentCommand, &thread.AgentModel, &thread.AgentEffort) == nil {
			threads = append(threads, thread)
		}
	}
	if err := rows.Err(); err != nil {
		log.Printf("db: load threads: %v", err)
	}
	_ = rows.Close()
	codexHome := agentEnvironment()["CODEX_HOME"]
	for i := range threads {
		if title := components.RecoverCodexTitle(threads[i].Name, codexHome); title != threads[i].Name && threadDescriptionSession(threads[i].ID) != handDescription {
			threads[i].Name = title
			_, _ = db.Exec("UPDATE threads SET name = ? WHERE id = ?", title, threads[i].ID)
		}
	}
	return threads
}

func (s *AppState) thread(id string) *Thread {
	for i := range s.Threads {
		if s.Threads[i].ID == id {
			return &s.Threads[i]
		}
	}
	return nil
}

func (s *AppState) workspaceApps(workspace string) []Application {
	if workspace == s.ActiveProject {
		return s.Apps
	}
	if snapshot := s.snapshots[workspace]; snapshot != nil {
		return snapshot.Apps
	}
	return nil
}

// primaryAgentID returns the first agent panel. Only it names the workspace
// and owns the thread's saved session; other agent panels keep their own.
func primaryAgentID(apps []Application) string {
	for _, app := range apps {
		if isAgentApp(app) {
			return app.ID
		}
	}
	return ""
}

// workspaceAgent ignores panels removed or replaced before their title arrived.
func (s *AppState) workspaceAgent(workspace, appID string) bool {
	id := primaryAgentID(s.workspaceApps(workspace))
	return id != "" && (appID == "" || appID == id)
}

// primaryAgentSession is the conversation that owns the workspace's description.
// A thread's panel has no session of its own until a resumed agent reports it.
func (s *AppState) primaryAgentSession(workspace string) string {
	// Session reports arrive from terminal goroutines.
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	apps := s.workspaceApps(workspace)
	index := slices.IndexFunc(apps, isAgentApp)
	if index < 0 {
		return ""
	}
	if apps[index].SessionID != "" {
		return apps[index].SessionID
	}
	if thread := s.thread(workspace); thread != nil {
		return thread.SessionID
	}
	return ""
}

// workspaceDescription tells whether the saved description belongs to the current
// conversation or the user, which generated titles and their replays must not
// replace, or to an earlier conversation, which any title replaces. id is the
// threadDescriptionKey ID.
func (s *AppState) workspaceDescription(workspace, id string) (current, stale bool) {
	owner := threadDescriptionSession(id)
	if owner == handDescription {
		return true, false
	}
	session := s.primaryAgentSession(workspace)
	if owner == "" || session == "" {
		return false, false
	}
	return owner == session, owner != session
}

// Empty checkouts must not display a description left by an earlier agent.
func (s *AppState) workspaceTitle(workspace, path string) string {
	if !s.workspaceAgent(workspace, "") && threadDescriptionSession(applicationPath(path)) != handDescription {
		return ""
	}
	return worktreeTitle(path)
}

func threadProjectContext(state *AppState, id string) (string, string) {
	if state == nil || id == "" {
		return "", ""
	}
	if thread := state.thread(id); thread != nil {
		return thread.Project, thread.Path
	}
	for _, project := range state.Projects {
		if project.Name == id {
			return project.Name, project.Path
		}
	}
	return "", ""
}

func (s *AppState) projectScope(id string) string {
	project, _ := threadProjectContext(s, id)
	if project == "" && id != "" && !strings.HasPrefix(id, "thread:") {
		return id
	}
	return project
}

// parentProjectScope maps a worktree thread to the project it was made from.
func (s *AppState) parentProjectScope(id string) string {
	name := s.projectScope(id)
	for _, project := range s.Projects {
		if project.Name == name && project.Virtual {
			return project.ParentProject
		}
	}
	return name
}

func isSharedProjectApp(app Application) bool {
	return !app.ApplicationPerThread && (app.PluginID == "project-command" || appDock(app) == "bottom")
}

func enabledAgentPlugin(id string) bool {
	for _, plugin := range plugins() {
		if plugin.ID == id {
			return !plugin.Disabled && !plugin.Removed && plugin.Dock == "center" && plugin.Type == AppTypeTerminal
		}
	}
	return false
}

// startAgentJS opens an agent in a new workspace. The start is skipped if the
// user has switched away or an agent is already open there.
func startAgentJS(sid, workspace, agentID string) r.Result {
	return r.Result{}.Run(actionAppStart.Call(actionAppStartInput{SID: sid, Plugin: agentID, Type: "terminal", Dock: "center", Writable: new(true), AutolaunchProject: new(workspace)}))
}

// createProjectWorktree always branches from the original project, even when
// the request comes from one of its existing worktrees. An empty branch names
// the thread after its source branch plus a random suffix, like main-1a2b3c4d.
func (sm *StateManager) createProjectWorktree(sid, projectID, branch string) (string, error) {
	state := sm.Get(sid)
	project, _ := threadProjectContext(state, projectID)
	for _, p := range state.Projects {
		if p.Name == project && p.Virtual {
			project = p.ParentProject
			break
		}
	}
	for _, p := range state.Projects {
		if p.Name != project {
			continue
		}
		if !GitIsRepo(p.Path) || GitCurrentBranch(p.Path) == "" {
			return "", fmt.Errorf("project threads require a Git repository with a committed branch")
		}
		if branch == "" {
			var random [4]byte
			if _, err := rand.Read(random[:]); err != nil {
				return "", err
			}
			// Keep the worktree folder name within file system limits.
			base := []rune(GitCurrentBranch(p.Path))
			branch = string(base[:min(len(base), 64)]) + "-" + hex.EncodeToString(random[:])
		}
		path := filepath.Join(filepath.Dir(p.Path), filepath.Base(p.Path)+"-"+strings.ReplaceAll(branch, "/", "-"))
		defer forgetProjectGitInfo(p.Path)
		if err := GitCreateWorktree(p.Path, branch, path); err != nil {
			return "", err
		}
		name := p.Name + "/" + branch
		sm.AddVirtualProject(sid, name, path, p.Name)
		return name, nil
	}
	return "", fmt.Errorf("project not found")
}

// noticeError is an error whose text the user reads as it is.
type noticeError string

func (e noticeError) Error() string { return string(e) }

// newThreadWorkspace makes a new thread and returns its workspace: an own
// worktree of a Git project, or a thread without a folder when projectID is empty.
// Its errors are messages for the user.
func newThreadWorkspace(sid, projectID, name, agentID string) (string, error) {
	state := sm.Get(sid)
	restoreWorktreeProject(sm, sid, projectID)
	project, path := threadProjectContext(state, projectID)
	if projectID != "" && state.thread(projectID) == nil && project == "" {
		return "", noticeError("Project not found")
	}
	if project != "" {
		workspace, err := sm.createProjectWorktree(sid, projectID, "")
		if err != nil {
			return "", noticeError("Could not create project thread: " + err.Error())
		}
		return workspace, nil
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", noticeError("Could not create thread")
	}
	thread := Thread{ID: "thread:" + hex.EncodeToString(random[:]), Name: name, Project: project, Path: path, AgentID: agentID}
	// Project threads live only in the current session.
	if thread.Project == "" {
		if _, err := db.Exec("INSERT INTO threads (id, name, agent_id) VALUES (?, ?, ?)", thread.ID, thread.Name, thread.AgentID); err != nil {
			return "", noticeError("Could not save thread")
		}
	}
	sm.mu.Lock()
	sm.states[sid].Threads = append(sm.states[sid].Threads, thread)
	sm.mu.Unlock()
	return thread.ID, nil
}

func registerThreadActions(app *r.App, switchWorkspace func(string, string, string) (r.Result, bool)) {
	registerSwitchAction(app, "thread.create", func(_ *r.Context, in actionThreadCreateInput) (r.Result, error) {
		sid := inputSID(in.SID)
		name := in.Name
		name = strings.TrimSpace(name)
		if len(name) > 200 {
			return r.Result{}.Run(r.Notify("error", "Enter a thread name (up to 200 characters)")), nil
		}
		if name == "" {
			name = "New thread"
		}
		agentID := in.Agent
		if agentID != "" && !enabledAgentPlugin(agentID) {
			return r.Result{}.Run(r.Notify("error", "This agent is not available")), nil
		}
		workspace, err := newThreadWorkspace(sid, in.Project, name, agentID)
		if err != nil {
			return r.Result{}.Run(r.Notify("error", err.Error())), nil //nolint:nilerr // the error is shown to the user
		}
		response, _ := switchWorkspace(sid, workspace, agentID)
		return response, nil
	})
	registerWorkspaceAction(app, "thread.description", func(_ *r.Context, in actionThreadDescriptionInput) (r.Result, error) {
		return describeThreadByHand(inputSID(in.SID), in.Name, in.Description), nil
	})
}

// startAgentEvents describes threads with their agents' titles and sends every
// window the agents' status. The backend does it, so a thread no window shows,
// such as one made on the phone, gets its description and status too.
func startAgentEvents(app *r.App) context.CancelFunc {
	ctx, cancel := context.WithCancel(context.Background())
	terminals := tm
	// An event does not restore a workspace that is not loaded.
	loaded := func() string {
		sm.backendMu.Lock()
		defer sm.backendMu.Unlock()
		return sm.backendSID
	}
	broadcast := func(update r.Result) {
		if err := app.Broadcast(update); err != nil {
			log.Printf("libro: agent update: %v", err)
		}
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-terminals.AgentTitleSignal():
				for _, title := range terminals.TakeAgentTitles() {
					backendActionMu.Lock()
					if ctx.Err() == nil {
						if update := applyAgentTitle(loaded(), title); !update.Empty() {
							broadcast(update)
						}
					}
					backendActionMu.Unlock()
				}
			case <-terminals.AgentStatusSignal():
				backendActionMu.Lock()
				if sid := loaded(); ctx.Err() == nil && sid != "" {
					broadcast(r.Result{}.Append(ActionEffectsID, workspaceAgentsNode(workspaceAgents(sm.Get(sid)))))
				}
				backendActionMu.Unlock()
			}
		}
	}()
	return cancel
}

// workspaceAgents maps each open workspace to the status of its agents, by
// panel. Windows use it for threads they have not rendered.
func workspaceAgents(state *AppState) map[string]map[string]string {
	type agent struct{ workspace, id, terminal string }
	var agents []agent
	sm.mu.RLock()
	add := func(workspace string, apps []Application) {
		if state.closedWorkspaces[workspace] {
			return
		}
		for _, app := range apps {
			// Only agents open in the main area, and the check needs no plugin lookup.
			if app.Type == AppTypeTerminal && app.Dock == "center" {
				agents = append(agents, agent{workspace, app.ID, cmp.Or(app.TerminalID, app.ID)})
			}
		}
	}
	add(state.ActiveProject, state.Apps)
	for workspace, snapshot := range state.snapshots {
		if workspace != state.ActiveProject && snapshot != nil {
			add(workspace, snapshot.Apps)
		}
	}
	sm.mu.RUnlock()
	running := tm.Statuses()
	statuses := map[string]map[string]string{}
	for _, agent := range agents {
		status := running[agent.terminal]
		if status == "" {
			continue
		}
		if statuses[agent.workspace] == nil {
			statuses[agent.workspace] = map[string]string{}
		}
		statuses[agent.workspace][agent.id] = status
	}
	return statuses
}

func workspaceAgentsNode(agents map[string]map[string]string) *r.Node {
	return clientScriptNode("if(props[1]<(window.__libroAgentsVersion||0))return;window.__libroAgentsVersion=props[1];window.__libroWorkspaceAgents=props[0];window.dispatchEvent(new Event('libro-agent-status'));", agents, projectsVersion())
}

// applyAgentTitle requires backendActionMu. Only an agent in the main area names its thread.
func applyAgentTitle(sid string, title components.AgentTitle) r.Result {
	panel, workspace, _, found := sm.workspaceApp(sid, title.AppID)
	if sid == "" || !found || appDock(panel) != "center" {
		return r.Result{}
	}
	state := sm.Get(sid)
	if state.thread(workspace) != nil {
		return applyThreadTitle(state, threadTitleInput{AppID: title.AppID, ID: workspace, Name: title.Title, Fallback: title.Fallback})
	}
	return applyWorktreeTitle(state, worktreeTitleInput{AppID: title.AppID, Project: workspace, Name: title.Title, Fallback: title.Fallback})
}

// threadTitleInput and worktreeTitleInput are titles an agent gave its terminal.
type threadTitleInput struct {
	AppID    string
	ID       string
	Name     string
	Fallback bool
}

type worktreeTitleInput struct {
	AppID    string
	Name     string
	Project  string
	Fallback bool
}

// applyThreadTitle saves a title reported by a thread's agent CLI.
func applyThreadTitle(state *AppState, in threadTitleInput) r.Result {
	id := in.ID
	name := strings.TrimSpace(in.Name)
	if runes := []rune(name); len(runes) > 200 {
		name = string(runes[:200])
	}
	thread := state.thread(id)
	// Child threads keep the name their parent chose.
	if in.AppID == "" || !state.workspaceAgent(id, in.AppID) || thread == nil || thread.Managed {
		return r.Result{}
	}
	current, stale := state.workspaceDescription(id, id)
	// A first prompt only names a new thread, so a resumed session keeps its
	// saved description.
	if current || !stale && in.Fallback && thread.Name != "New thread" {
		return r.Result{}
	}
	// A new agent session has no description yet.
	if name == "" {
		name = "New thread"
	}
	// Agent titles arrive on every status change; skip unchanged names.
	if !stale && thread.Name == name {
		return r.Result{}
	}
	if _, err := db.Exec("UPDATE threads SET name = ? WHERE id = ?", name, id); err != nil {
		return r.Result{}
	}
	_ = saveThreadDescriptionSession(id, "")
	sm.mu.Lock()
	thread.Name = name
	sm.mu.Unlock()
	return projectsJS(state)
}

// applyWorktreeTitle saves a title reported by the agent CLI of a checkout or worktree.
func applyWorktreeTitle(state *AppState, in worktreeTitleInput) r.Result {
	name := strings.TrimSpace(in.Name)
	if runes := []rune(name); len(runes) > 200 {
		name = string(runes[:200])
	}
	if in.AppID == "" || !state.workspaceAgent(in.Project, in.AppID) {
		return r.Result{}
	}
	// The project's base checkout is saved by path, the same as a worktree.
	for _, p := range state.Projects {
		if p.Name != in.Project {
			continue
		}
		current, stale := state.workspaceDescription(in.Project, applicationPath(p.Path))
		if current {
			return r.Result{}
		}
		// Agent titles arrive on every status change; skip unchanged names.
		// A first prompt never replaces a saved description, and an empty
		// name clears the description of a previous agent session.
		saved := worktreeTitle(p.Path)
		if !stale && (saved == name || in.Fallback && saved != "") || saveWorktreeTitle(p.Path, name) != nil {
			return r.Result{}
		}
		return projectsJS(state)
	}
	return r.Result{}
}

// adjacentProjectThread prefers the previous open thread in the same project.
func (s *AppState) adjacentProjectThread() string {
	active := s.thread(s.ActiveProject)
	if active == nil {
		return ""
	}
	previous := ""
	found := false
	for _, thread := range s.Threads {
		if thread.ID == active.ID {
			if previous != "" {
				return previous
			}
			found = true
			continue
		}
		if thread.Archived || thread.Project != active.Project {
			continue
		}
		if found {
			return thread.ID
		}
		previous = thread.ID
	}
	return ""
}

// worktreeBase reports whether the workspace is a project's main folder that
// can branch into worktrees.
func (s *AppState) worktreeBase(id string) bool {
	for _, p := range s.Projects {
		if p.Name == id {
			return !p.Virtual && (p.IsGitRepo || GitIsRepo(p.Path)) && GitCurrentBranch(p.Path) != ""
		}
	}
	return false
}

// An added agent panel joins the thread's other agents.
func (s *AppState) canStartThreadApp(app Application, add bool) bool {
	if appDock(app) != "center" {
		return true
	}
	if !isAgentApp(app) {
		return false
	}
	if add {
		thread := s.thread(s.ActiveProject)
		return thread == nil || !thread.Managed
	}
	for _, existing := range s.Apps {
		if appDock(existing) == "center" {
			return false
		}
	}
	return true
}

// ReplaceThreadAgent starts a fresh conversation while keeping the thread's tools.
func (sm *StateManager) ReplaceThreadAgent(sid, agentID, command string) ([]Application, error) {
	defer sm.scheduleLayoutSave(sid)
	sm.mu.Lock()
	defer sm.mu.Unlock()
	state := sm.states[sid]
	if state == nil {
		return nil, nil
	}
	thread := state.thread(state.ActiveProject)
	if thread == nil {
		return nil, nil
	}
	// A fresh conversation gets a new description. Child threads keep the name
	// their parent chose, and typed text stays.
	name := thread.Name
	if !thread.Managed && threadDescriptionSession(thread.ID) != handDescription {
		name = "New thread"
	}
	if _, err := db.Exec("UPDATE threads SET name = ?, session_id = '', agent_id = ?, agent_command = ?, agent_model = '', agent_effort = '', archived = 0 WHERE id = ?", name, agentID, command, thread.ID); err != nil {
		return nil, err
	}
	thread.Name, thread.SessionID, thread.AgentID, thread.AgentCommand = name, "", agentID, command
	thread.Archived = false
	thread.AgentModel, thread.AgentEffort = "", ""
	var removed, kept []Application
	for _, app := range state.Apps {
		if isAgentApp(app) {
			removed = append(removed, app)
		} else {
			kept = append(kept, app)
		}
	}
	state.Apps = kept
	state.SelectedIndex = 0
	return removed, nil
}

// CloseThreadAgent persists the archive before clearing the active thread.
// It returns the closed panels and whether the thread was archived. Nil panels
// leave normal panel closing to the caller. Closing one of several agent panels
// keeps the thread; the next agent takes over its session in the same lock, so
// a late session report from the closed panel cannot win.
func (sm *StateManager) CloseThreadAgent(sid, appID string) ([]Application, bool, error) {
	defer sm.scheduleLayoutSave(sid)
	sm.mu.Lock()
	defer sm.mu.Unlock()
	state := sm.states[sid]
	if state == nil {
		return nil, false, nil
	}
	thread := state.thread(state.ActiveProject)
	if thread == nil {
		return nil, false, nil
	}
	for i, app := range state.Apps {
		if app.ID != appID || appDock(app) != "center" {
			continue
		}
		if next := slices.IndexFunc(state.Apps, func(other Application) bool { return other.ID != appID && isAgentApp(other) }); next >= 0 {
			if primaryAgentID(state.Apps) == appID {
				if err := thread.useAgent(state.Apps[next]); err != nil {
					return nil, false, err
				}
			}
			return []Application{*removeApp(state, i)}, false, nil
		}
		// A reordered panel may not have reported its session to the thread yet.
		if app.SessionID != "" && app.SessionID != thread.SessionID {
			if err := thread.useAgent(app); err != nil {
				return nil, false, err
			}
		}
		if _, err := db.Exec("UPDATE threads SET archived = 1 WHERE id = ?", thread.ID); err != nil {
			return nil, false, err
		}
		thread.Archived = true
		apps := make([]Application, 0, len(state.Apps))
		shared := make([]Application, 0, 2)
		for _, existing := range state.Apps {
			if thread.Project != "" && isSharedProjectApp(existing) {
				shared = append(shared, existing)
			} else {
				apps = append(apps, existing)
			}
		}
		state.Apps = shared
		state.SelectedIndex = 0
		return apps, true, nil
	}
	return nil, false, nil
}

// useAgent stores an agent panel's session as the thread's session.
func (thread *Thread) useAgent(agent Application) error {
	if _, err := db.Exec("UPDATE threads SET session_id = ?, agent_id = ?, agent_command = ?, agent_model = ?, agent_effort = ? WHERE id = ?", agent.SessionID, agent.PluginID, agent.Command, agent.AgentModel, agent.AgentEffort, thread.ID); err != nil {
		return err
	}
	thread.SessionID, thread.AgentID, thread.AgentCommand = agent.SessionID, agent.PluginID, agent.Command
	thread.AgentModel, thread.AgentEffort = agent.AgentModel, agent.AgentEffort
	return nil
}

// DiscardThread forgets a thread without a project for good. Close it first.
func (sm *StateManager) DiscardThread(sessionID, id string) error {
	defer sm.scheduleLayoutSave(sessionID)
	sm.mu.Lock()
	defer sm.mu.Unlock()
	s := sm.states[sessionID]
	if s == nil || s.thread(id) == nil || s.thread(id).Project != "" {
		return fmt.Errorf("thread not found")
	}
	if _, err := db.Exec("DELETE FROM threads WHERE id = ?", id); err != nil {
		return err
	}
	_ = saveThreadDescriptionSession(id, "")
	removeThreadTask("thread:" + id)
	s.Threads = slices.DeleteFunc(s.Threads, func(thread Thread) bool { return thread.ID == id })
	delete(s.snapshots, id)
	delete(s.renderedProjects, id)
	delete(s.closedWorkspaces, id)
	if s.ActiveProject == id {
		s.ActiveProject = ""
	}
	return nil
}

// Ignore late session reports from a panel that has been replaced.
func (sm *StateManager) saveThreadSession(sid, _ string, appID, agentID, command, sessionID string) {
	// Empty Codex titles can be temporary; retain the last confirmed session.
	if sessionID == "" || sm.layoutClosed.Load() {
		return
	}
	if sm.recordAgentSession(sid, appID, agentID, command, sessionID, false) {
		sm.scheduleLayoutSave(sid)
	}
}

func (sm *StateManager) recordAgentSession(sid, appID, agentID, command, sessionID string, shutdown bool) bool {
	model, effort := components.RecoverAgentSettings(command, sessionID, agentEnvironment()["CODEX_HOME"])
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if !shutdown && sm.layoutClosed.Load() {
		return false
	}
	state := sm.states[sid]
	if state == nil {
		return false
	}
	workspace := state.ActiveProject
	apps := state.Apps
	contains := func(apps []Application) bool {
		return slices.ContainsFunc(apps, func(app Application) bool { return app.ID == appID })
	}
	if !contains(apps) {
		apps = nil
		for name, snapshot := range state.snapshots {
			if snapshot != nil && contains(snapshot.Apps) {
				workspace, apps = name, snapshot.Apps
				break
			}
		}
	}
	for i := range apps {
		panel := &apps[i]
		if panel.ID != appID {
			continue
		}
		thread := state.thread(workspace)
		if primaryAgentID(apps) != appID {
			thread = nil
		}
		if panel.SessionID == sessionID {
			if model == "" {
				model = panel.AgentModel
			}
			if effort == "" {
				effort = panel.AgentEffort
			}
		}
		if thread != nil && thread.SessionID == sessionID && thread.AgentID == agentID {
			if model == "" {
				model = thread.AgentModel
			}
			if effort == "" {
				effort = thread.AgentEffort
			}
		}
		changed := panel.SessionID != sessionID || panel.AgentModel != model || panel.AgentEffort != effort
		panel.SessionID, panel.AgentModel, panel.AgentEffort = sessionID, model, effort
		if thread == nil {
			return changed
		}
		if thread.SessionID == sessionID && thread.AgentID == agentID && thread.AgentCommand == command && thread.AgentModel == model && thread.AgentEffort == effort {
			return changed
		}
		if _, err := db.Exec("UPDATE threads SET session_id = ?, agent_id = ?, agent_command = ?, agent_model = ?, agent_effort = ? WHERE id = ?", sessionID, agentID, command, model, effort, thread.ID); err != nil {
			return changed
		}
		thread.SessionID, thread.AgentID, thread.AgentCommand = sessionID, agentID, command
		thread.AgentModel, thread.AgentEffort = model, effort
		return true
	}
	return false
}

// Package libro implements the Libro server, desktop bundling, and UI components.
package libro

import (
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"libro/internal/components"
	"libro/internal/version"
	"log"
	"net"
	"net/http"
	"slices"
	"time"

	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	r "github.com/michalCapo/g-sui/ui"
)

func hydrateAppAfterScrollJS(in actionAppHydrateInput) r.Result {
	// Start terminal processes in the backend; the frontend only mounts them.
	if panel, _, _, found := sm.workspaceApp(in.SID, in.ID); found && panel.Type == AppTypeTerminal && panel.PluginID != "project-command" {
		return r.Merge(clientScript(`requestAnimationFrame(function(){var frame=document.querySelector('[data-app-id="'+CSS.escape(props[0])+'"]');if(frame&&window.__libroScrollToApp)window.__libroScrollToApp(frame);});`, in.ID), hydrateApp(in.SID, in.ID, in.OpenURL))
	}
	return clientScript(`
(function(){
	var appID=props[0];
	var payload=props[1];
	function hydrate(){
		if(typeof __ws!=='undefined'&&__ws.call)__ws.call('app.hydrate',payload);
	}
	requestAnimationFrame(function(){
		var app=document.querySelector('[data-app-id="'+String(appID).replace(/"/g,'\\"')+'"]');
		if(app&&window.__libroScrollToApp)window.__libroScrollToApp(app);
		requestAnimationFrame(hydrate);
	});
})();
`, in.ID, in)
}

// insertURLPanel adds a URL panel to the active workspace, selects and renders it.
func insertURLPanel(sid, url, name, pluginID, dock string, width Width, index int) r.Result {
	hadApps := len(sm.Get(sid).Apps)
	sm.InsertApp(sid, url, width, name, index)
	state := sm.Get(sid)
	sm.SetAppPlugin(sid, state.Apps[state.SelectedIndex].ID, pluginID, dock)
	state = sm.Get(sid)
	topBarJS := r.Result{}.Morph(TopBarID, renderTopBar(state, sid))
	projJS := projectsJS(state)
	hydrateJS := hydrateAppAfterScrollJS(actionAppHydrateInput{SID: sid, ID: state.Apps[state.SelectedIndex].ID, OpenURL: state.Apps[state.SelectedIndex].URL == ""})
	if hadApps > 0 {
		newApp := state.Apps[state.SelectedIndex]
		frame := renderAppFramePlaceholder(newApp, state.SelectedIndex, true, sid)
		return r.Merge(insertAppJS(frame, false, state.ActiveProject), navigateJS(state, sid), topBarJS, projJS, hydrateJS)
	}
	return r.Merge(r.Result{}.Morph(projectMainID(state.ActiveProject), renderMainAreaWithPlaceholder(state, sid, state.Apps[state.SelectedIndex].ID)), topBarJS, projJS, navigateJS(state, sid), hydrateJS)
}

// hydrateApp is the single start path for new and restored terminal panels.
func hydrateApp(sid, appID string, openURL bool) r.Result {
	if appID == "" {
		return r.Result{}
	}
	generation := tm.Generation()
	if js, handled := hydrateProjectCommand(sid, appID); handled {
		return js
	}
	panel, workspace, pwd, found := sm.workspaceApp(sid, appID)
	if !found {
		return r.Result{}
	}
	if panel.Type == AppTypeTerminal && !panel.TerminalReady {
		var environment []string
		if isAgentApp(panel) {
			environment = append(agentEnvironmentList(), "LIBRO_APPLICATION_PATH="+pwd, "LIBRO_PANEL_ID="+panel.ID)
		}
		command, reportSession := agentLaunchInWorkspace(sid, workspace, panel)
		session, err := tm.StartWithSessionReporter(generation, panel.ID, command, pwd, panel.Writable, environment, reportSession)
		// Libro is quitting; keep the panel so the final layout still has it.
		if errors.Is(err, components.ErrTerminalsStopped) {
			return r.Result{}
		}
		if err != nil {
			sm.RemoveAppByID(sid, panel.ID)
			state := sm.Get(sid)
			return r.Merge(removeAppJS(panel.ID), navigateJS(state, sid), r.Result{}.Morph(TopBarID, renderTopBar(state, sid)), projectsJS(state), r.Result{}.Run(r.Notify("error", "Failed to start terminal: "+err.Error())))
		}
		if !sm.HydrateTerminalAnywhere(sid, panel.ID) {
			tm.StopSession(session)
			return r.Result{}.Run(r.Notify("error", "Terminal placeholder disappeared"))
		}
		panel, _, _, _ = sm.workspaceApp(sid, appID)
	}
	return r.Merge(
		// Preserve already hydrated content when a duplicate response arrives.
		clientScript(`var content=document.getElementById(props[0]);if(!content||!content.querySelector('[data-app-placeholder]')){if(content&&!content.hasAttribute('data-gsui-preserve')){content.__libroSkipHydrate=true;content.setAttribute('data-gsui-preserve','');}return;}var popup=document.getElementById(props[1]);var input=document.getElementById('url-popup-input');if(popup&&content.contains(popup)&&!popup.classList.contains('hidden')){popup.__libroHydrateValue=input?input.value:'';}if(window.__libroParkFloatingPopups)window.__libroParkFloatingPopups();`, appContentID(appID), URLPopupID),
		r.Result{}.Morph(appContentID(appID), renderAppContent(panel, sid, false, nil)),
		clientScript(`var content=document.getElementById(props[2]);if(content&&content.__libroSkipHydrate){delete content.__libroSkipHydrate;content.removeAttribute('data-gsui-preserve');}var popup=document.getElementById(props[1]);if(popup&&popup.__libroHydrateValue!==undefined){var value=popup.__libroHydrateValue;delete popup.__libroHydrateValue;setTimeout(function(){if(window.__libroOpenURLPopupFor)window.__libroOpenURLPopupFor(props[0],value);},30);}`, appID, URLPopupID, appContentID(appID)),
		settleHydratedAppContentJS(appID),
		clientScript(`requestAnimationFrame(function(){requestAnimationFrame(function(){if(props[0]&&window.__libroSelectedApp===props[1]&&window.__libroOpenURLPopupFor)window.__libroOpenURLPopupFor(props[1],'');});});`, openURL, appID))
}

func settleHydratedAppContentJS(appID string) r.Result {
	return clientScript(`
(function(){
	var appID=props[0];
	var app=document.querySelector('[data-app-id="'+String(appID).replace(/"/g,'\\"')+'"]');
	function settle(){
		if(app&&window.__libroScrollToApp)window.__libroScrollToApp(app);
		var termFrame=document.querySelector('[data-terminal-app="'+String(appID).replace(/"/g,'\\"')+'"]');
		if(termFrame&&window.__libroFitTerminalFrame)window.__libroFitTerminalFrame(termFrame);
		if((window.__libroSelectedApp||'')===appID&&window.__libroFocusAppByID)window.__libroFocusAppByID(appID);
	}
	requestAnimationFrame(function(){settle();requestAnimationFrame(settle);});
})();
`, appID)
}

func reparentProjectAppsJS(apps []Application, project string) r.Result {
	if len(apps) == 0 {
		return r.Result{}
	}
	ids := make([]string, 0, len(apps))
	for _, app := range apps {
		ids = append(ids, app.ID)
	}
	return clientScript(`
(function(){
	var grid=document.getElementById(props[0]);
	if(!grid)return;
	props[1].forEach(function(id){
		var frame=document.getElementById('frame-'+id);
		if(frame)grid.appendChild(frame);
	});
})();`, stripID(project), ids)
}

func stateWithoutApps(state *AppState, removed []Application) *AppState {
	copy := *state
	ids := make(map[string]bool, len(removed))
	for _, app := range removed {
		ids[app.ID] = true
	}
	copy.Apps = nil
	for _, app := range state.Apps {
		if !ids[app.ID] {
			copy.Apps = append(copy.Apps, app)
		}
	}
	if len(copy.Apps) == 0 {
		copy.SelectedIndex = 0
	} else if copy.SelectedIndex >= len(copy.Apps) {
		copy.SelectedIndex = len(copy.Apps) - 1
	}
	return &copy
}

func switchToProjectName(sid, name string) r.Result {
	result, _ := switchToProjectWithAgent(sid, name, "")
	return result
}

func switchToProjectWithAgent(sid, name, agentID string) (r.Result, bool) {
	if name == "" {
		return r.Result{}, false
	}

	prevState := sm.Get(sid)
	closeDevtoolsJS := closeDevtoolsForAppsJS(prevState.Apps)
	targetRendered := prevState.renderedProjects[name]

	// Worktrees can exist before their virtual project has been created
	// in the current session. Resolve the matching worktree lazily.
	restoreWorktreeProject(sm, sid, name)

	movedProjectApps := sm.MoveSharedProjectApps(sid, name)
	if !sm.SwitchProject(sid, name) {
		return r.Result{}, false
	}

	state := sm.Get(sid)

	var jsSwitch r.Result
	if targetRendered {
		// Project div exists in DOM, just hide/show
		jsSwitch = r.Merge(switchProjectJS(name, nil), reparentProjectAppsJS(movedProjectApps, name))
	} else {
		// Project div doesn't exist yet, append new content and hide old
		contentState := state
		if len(movedProjectApps) > 0 {
			contentState = stateWithoutApps(state, movedProjectApps)
		}
		jsSwitch = r.Merge(switchProjectJS(name, renderMainArea(contentState, sid)), reparentProjectAppsJS(movedProjectApps, name))
	}
	sm.IsProjectRendered(sid, name)
	autolaunch := projectAutolaunchJS(state, sid)
	if agentID != "" {
		autolaunch = startAgentJS(sid, name, agentID)
	}

	resp := r.Result{}.
		Add(projectsJS(state)).
		Morph(TopBarID, renderTopBar(state, sid)).
		Add(closeDevtoolsJS).
		Add(jsSwitch).
		Add(pendingTerminalsJS(state, sid)).
		Add(navigateJS(state, sid)).
		Add(updateHashJS(name)).
		Add(autolaunch).
		Add(focusSelectedAppJS(state))
	return resp, true
}

// Closing a thread's agent archives the thread and closes thread-local tools.
// The project command and bottom terminals remain available to the other project threads.
func closeWorkspaceApp(sid, appID string) r.Result {
	target := sm.Get(sid).adjacentProjectThread()
	apps, closedThread, err := sm.CloseThreadAgent(sid, appID)
	if err != nil {
		return r.Result{}.Run(r.Notify("error", "Could not archive thread"))
	}
	if apps == nil {
		if removed := sm.RemoveAppByID(sid, appID); removed != nil {
			apps = []Application{*removed}
		}
	}
	js := closeDevtoolsForAppsJS(apps)
	for _, app := range apps {
		if app.Type == AppTypeTerminal {
			tm.Stop(app.ID)
		}
		js = r.Merge(js, removeAppJS(app.ID))
	}
	if len(apps) == 0 {
		js = removeAppJS(appID)
	}
	if closedThread && target != "" {
		return r.Merge(js, switchToProjectName(sid, target))
	}
	state := sm.Get(sid)
	return r.Merge(js, trustedResponse("if(window.libroWorkspace)libroWorkspace.restorePanelFocus();"), r.Result{}.Morph(TopBarID, renderTopBar(state, sid)), projectsJS(state))
}

// closeOtherPanels closes every tool panel in the active workspace except the
// selected one. Thread agents and shared project panels stay open: closing an
// agent would archive its thread and shared panels belong to the whole project.
func closeOtherPanels(sid, keepID string) r.Result {
	state := sm.Get(sid)
	if len(state.Apps) == 0 {
		return r.Result{}
	}
	if keepID == "" {
		index := state.SelectedIndex
		if index < 0 || index >= len(state.Apps) {
			index = 0
		}
		keepID = state.Apps[index].ID
	}
	ids := make([]string, 0, len(state.Apps))
	for _, app := range state.Apps {
		if app.ID == keepID || appDock(app) == "center" || isSharedProjectApp(app) {
			continue
		}
		ids = append(ids, app.ID)
	}
	var closed []Application
	for _, id := range ids {
		if removed := sm.RemoveAppByID(sid, id); removed != nil {
			closed = append(closed, *removed)
		}
	}
	if len(closed) == 0 {
		return r.Result{}
	}
	var js r.Result

	js = js.Add(closeDevtoolsForAppsJS(closed))
	for _, app := range closed {
		if app.Type == AppTypeTerminal {
			tm.Stop(app.ID)
		}
		js = js.Add(removeAppJS(app.ID))
	}
	state = sm.Get(sid)
	return r.Merge(js, trustedResponse("if(window.libroWorkspace)libroWorkspace.restorePanelFocus();"), r.Result{}.Morph(TopBarID, renderTopBar(state, sid)), projectsJS(state))
}

// agentLaunch resumes a thread's saved agent session and keeps reporting new
// session IDs. Other terminals run their own command.
func agentLaunch(sid string, term Application) (string, func(string)) {
	sm.mu.RLock()
	workspace := ""
	if state := sm.states[sid]; state != nil {
		workspace = state.ActiveProject
	}
	sm.mu.RUnlock()
	return agentLaunchInWorkspace(sid, workspace, term)
}

func agentLaunchInWorkspace(sid, workspace string, term Application) (string, func(string)) {
	if !isAgentApp(term) {
		return term.Command, nil
	}
	baseCommand := term.Command
	sessionID, model, effort := term.SessionID, term.AgentModel, term.AgentEffort
	sm.mu.RLock()
	if state := sm.states[sid]; state != nil {
		// A panel's own session wins: reordering can make another agent primary.
		if thread := state.thread(workspace); thread != nil && term.SessionID == "" && thread.AgentID == term.PluginID && primaryAgentID(state.workspaceApps(workspace)) == term.ID {
			sessionID = thread.SessionID
			if thread.AgentCommand != "" {
				baseCommand = thread.AgentCommand
			}
			model, effort = thread.AgentModel, thread.AgentEffort
		}
	}
	sm.mu.RUnlock()
	// The session file has the model last chosen inside the agent, even after a crash.
	m, e := components.RecoverAgentSettings(baseCommand, sessionID, agentEnvironment()["CODEX_HOME"])
	model, effort = cmp.Or(m, model), cmp.Or(e, effort)
	command := components.ResumeAgentCommand(baseCommand, sessionID, model, effort)
	return command, func(id string) {
		sm.saveThreadSession(sid, workspace, term.ID, term.PluginID, baseCommand, id)
	}
}

// Look up the owning workspace before starting a placeholder. A hydration
// request can arrive after the user has switched to another workspace.
func (sm *StateManager) workspaceApp(sid, appID string) (Application, string, string, bool) {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	state := sm.states[sid]
	if state == nil {
		return Application{}, "", "", false
	}
	find := func(workspace string, apps []Application) (Application, string, string, bool) {
		for _, app := range apps {
			if app.ID != appID {
				continue
			}
			_, path := threadProjectContext(state, workspace)
			if path == "" {
				path = generalDir()
			}
			return app, workspace, path, true
		}
		return Application{}, "", "", false
	}
	if app, workspace, path, ok := find(state.ActiveProject, state.Apps); ok {
		return app, workspace, path, true
	}
	for workspace, snapshot := range state.snapshots {
		if snapshot != nil {
			if app, workspace, path, ok := find(workspace, snapshot.Apps); ok {
				return app, workspace, path, true
			}
		}
	}
	return Application{}, "", "", false
}

// Autolaunch starts the workspace's agent when it has no agent panel.
func projectAutolaunchJS(state *AppState, sid string) r.Result {
	plugin := projectAutolaunchPlugin(state)
	if plugin == nil {
		return r.Result{}
	}
	return r.Result{}.Run(actionAppStart.Call(actionAppStartInput{SID: sid, Type: string(plugin.Type), Plugin: plugin.ID, Name: plugin.Name, Dock: "center", Writable: new(true), AutolaunchProject: new(state.ActiveProject)}))
}

func projectAutolaunchPlugin(state *AppState) *Plugin {
	// A main folder starts empty until the user picks an agent.
	if state.ActiveProject == "" || slices.ContainsFunc(state.Apps, isAgentApp) || state.worktreeBase(state.ActiveProject) {
		return nil
	}
	agent := ""
	if thread := state.thread(state.ActiveProject); thread != nil {
		if thread.Managed {
			return nil
		}
		agent = thread.AgentID
	}
	if agent == "" {
		agent = defaultThreadAgent()
	}
	for _, plugin := range plugins() {
		if plugin.ID == agent && !plugin.Disabled && !plugin.Removed && plugin.Dock == "center" && plugin.Type == AppTypeTerminal {
			return &plugin
		}
	}
	return nil
}

// finalizeProjectCreate registers the project, optionally persists it, and
// returns the JS that switches to it and dismisses the dialog.
func finalizeProjectCreate(sid, path, name string, transient bool) r.Result {
	if !sm.AddProjectWithOptions(sid, name, path, transient) {
		return r.Result{}.Run(r.Notify("error", "Project '"+name+"' already exists"))
	}

	if !transient {
		DBSaveProject(name, path)
	}

	sm.CloseProjectDialog(sid)
	sm.SwitchProject(sid, name)
	sm.IsProjectRendered(sid, name)
	state := sm.Get(sid)

	jsSwitch := switchProjectJS(name, renderMainArea(state, sid))

	resp := r.Result{}.
		Add(projectsJS(state)).
		Morph(TopBarID, renderTopBar(state, sid)).
		Replace(ProjectDialogID, renderProjectDialog(false, sid)).
		Add(trustedResponse(`if(window.__libroProjectDialogBind)window.__libroProjectDialogBind();`)).
		Add(jsSwitch).
		Add(updateHashJS(name)).
		Add(projectAutolaunchJS(state, sid)).
		Add(focusSelectedAppJS(state))
	if transient {
		resp = resp.Add(showToastJS("Opened folder", path, "success"))
	}
	return resp
}

type projectDirLookupMatch struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Parent bool   `json:"parent,omitempty"`
}

func expandUserPath(path string) string {
	home, _ := os.UserHomeDir()
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") && home != "" {
		return filepath.Join(home, strings.TrimPrefix(path, "~/"))
	}
	// In the project picker, ./ is a home-relative shorthand. It lets users
	// browse ~/code by typing ./code without leaving project-search mode for
	// ordinary terms like "nisa".
	if strings.HasPrefix(path, "./") && home != "" {
		return filepath.Join(home, strings.TrimPrefix(path, "./"))
	}
	return path
}

// projectLookupSkip names folders of dependencies, builds and system data that
// hold many folders but never a project; the search does not walk them.
var projectLookupSkip = map[string]bool{"node_modules": true, "vendor": true, "dist": true, "build": true, "target": true, "Library": true}

func projectDirLookup(ctx context.Context, query string) []projectDirLookupMatch {
	query = strings.TrimSpace(query)
	if query == "" || ctx.Err() != nil {
		return nil
	}

	home, _ := os.UserHomeDir()
	children := func(dir, prefix string) []projectDirLookupMatch {
		dir = filepath.Clean(expandUserPath(dir))
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil
		}
		var out []projectDirLookupMatch
		prefix = strings.ToLower(prefix)
		for _, e := range entries {
			if ctx.Err() != nil {
				break
			}
			name := e.Name()
			if !e.IsDir() || strings.HasPrefix(name, ".") {
				continue
			}
			if prefix != "" && !strings.HasPrefix(strings.ToLower(name), prefix) {
				continue
			}
			out = append(out, projectDirLookupMatch{Name: name, Path: filepath.Join(dir, name)})
			if len(out) >= 80 {
				break
			}
		}
		if prefix == "" {
			if parent := filepath.Dir(dir); parent != dir {
				out = append([]projectDirLookupMatch{{Name: "..", Path: parent, Parent: true}}, out...)
			}
		}
		return out
	}

	expanded := expandUserPath(query)
	isExplicitPath := filepath.IsAbs(expanded) || strings.HasPrefix(query, "~/") || query == "~" || strings.HasPrefix(query, "./") || strings.HasPrefix(query, "../")
	if isExplicitPath {
		if strings.HasSuffix(query, string(os.PathSeparator)) {
			return children(expanded, "")
		}
		if expanded == home && (query == "~" || query == "./") {
			return children(expanded, "")
		}
		return children(filepath.Dir(expanded), filepath.Base(expanded))
	}

	target := strings.ToLower(query)
	roots := []string{}
	if home != "" {
		roots = append(roots, filepath.Join(home, "code"), home)
	}
	if cwd, err := os.Getwd(); err == nil {
		roots = append(roots, cwd)
	}
	seenRoot := map[string]bool{}
	seen := map[string]bool{}
	var out []projectDirLookupMatch
	for _, root := range roots {
		if ctx.Err() != nil || len(out) >= 80 {
			break
		}
		root = filepath.Clean(root)
		if seenRoot[root] {
			continue
		}
		seenRoot[root] = true
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			continue
		}
		rootDepth := len(strings.Split(strings.Trim(filepath.Clean(root), string(os.PathSeparator)), string(os.PathSeparator)))
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if ctx.Err() != nil || len(out) >= 80 {
				return filepath.SkipAll
			}
			if err != nil {
				return nil //nolint:nilerr // unreadable entries are skipped
			}
			name := d.Name()
			if path != root && d.IsDir() {
				// Hidden folders such as .cache, .local, .npm and .cargo are skipped too.
				if strings.HasPrefix(name, ".") || projectLookupSkip[name] || name == "pkg" && filepath.Base(filepath.Dir(path)) == "go" {
					return filepath.SkipDir
				}
				depth := len(strings.Split(strings.Trim(filepath.Clean(path), string(os.PathSeparator)), string(os.PathSeparator))) - rootDepth
				if depth > 5 {
					return filepath.SkipDir
				}
				if strings.Contains(strings.ToLower(name), target) || fuzzyMatchPath(name, target) {
					clean := filepath.Clean(path)
					if !seen[clean] {
						seen[clean] = true
						out = append(out, projectDirLookupMatch{Name: name, Path: clean})
					}
				}
			}
			return nil
		})
	}
	return out
}

// withProjectDir puts the project folder into a command template as a literal
// shell value whether __dir__ is unquoted, single-quoted, or double-quoted,
// so a folder name can never execute shell substitutions or split arguments.
func withProjectDir(command, dir string) string {
	const token = "__dir__"
	if !strings.Contains(command, token) {
		return command
	}
	quoted := components.ShellQuote(dir)
	var out strings.Builder
	out.Grow(len(command) + len(quoted))
	inSingle, inDouble, escaped := false, false, false
	for i := 0; i < len(command); {
		if escaped {
			out.WriteByte(command[i])
			escaped = false
			i++
			continue
		}
		if !inSingle && command[i] == '\\' {
			out.WriteByte(command[i])
			escaped = true
			i++
			continue
		}
		if !inSingle && !inDouble && (strings.HasPrefix(command[i:], `"`+token+`"`) || strings.HasPrefix(command[i:], `'`+token+`'`)) {
			out.WriteString(quoted)
			i += len(token) + 2
			continue
		}
		if strings.HasPrefix(command[i:], token) {
			switch {
			case inDouble:
				out.WriteByte('"')
				out.WriteString(quoted)
				out.WriteByte('"')
			case inSingle:
				out.WriteByte('\'')
				out.WriteString(quoted)
				out.WriteByte('\'')
			default:
				out.WriteString(quoted)
			}
			i += len(token)
			continue
		}
		ch := command[i]
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
		} else if ch == '"' && !inSingle {
			inDouble = !inDouble
		}
		out.WriteByte(ch)
		i++
	}
	return out.String()
}

func fuzzyMatchPath(text, query string) bool {
	text = strings.ToLower(text)
	query = strings.ToLower(query)
	if query == "" {
		return true
	}
	j := 0
	for i := 0; i < len(text) && j < len(query); i++ {
		if text[i] == query[j] {
			j++
		}
	}
	return j == len(query)
}

func projectNameForPath(sid, path string) (string, bool) {
	base := filepath.Base(path)
	if base == "" || base == "." || base == "/" {
		return "", false
	}
	parent := filepath.Base(filepath.Dir(path))
	name := base
	if parent != "" && parent != "." && parent != string(os.PathSeparator) {
		name = parent + "/" + base
	}
	state := sm.Get(sid)
	used := make(map[string]bool, len(state.Projects))
	for _, p := range state.Projects {
		used[p.Name] = true
	}
	if !used[name] {
		return name, true
	}
	for i := 2; i < 1000; i++ {
		candidate := fmt.Sprintf("%s-%d", name, i)
		if !used[candidate] {
			return candidate, true
		}
	}
	return "", false
}

var (
	sm                                  = NewStateManager()
	tm                  terminalManager = components.NewTerminalManager()
	shutdownCleanupOnce sync.Once
	signalHandlerOnce   sync.Once
)

// CleanupRuntime tears down terminal backends and language servers.
func CleanupRuntime() {
	shutdownCleanupOnce.Do(func() {
		stopBackend()
		stopRuntime()
	})
}

// Stopping a terminal reads its final agent session, so save the layout after.
func stopRuntime() {
	tm.StopAll()
	sm.flushLayout()
	closeNavigationServers()
}

func installShutdownSignalHandler() {
	signalHandlerOnce.Do(func() {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
		go func() {
			sig := <-ch
			log.Printf("libro: received %s, cleaning up terminal sessions", sig)
			CleanupRuntime()
			CloseDB()
			signal.Stop(ch)
			os.Exit(0)
		}()
	})
}

// listenAddress keeps Libro on this computer: the workspace has no login.
func listenAddress() string {
	return net.JoinHostPort("127.0.0.1", Port())
}

// loopbackHostOnly rejects requests addressed to another host name. A web
// page that rebinds its own domain to 127.0.0.1 still sends that domain as
// Host, so it cannot reach the workspace. Names under localhost always mean
// this device (RFC 6761); the Vemari phone app opens each connection under one.
func loopbackHostOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		host := req.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		host = strings.ToLower(strings.Trim(host, "[]"))
		if ip := net.ParseIP(host); host != "localhost" && !strings.HasSuffix(host, ".localhost") && (ip == nil || !ip.IsLoopback()) {
			http.Error(w, "host not allowed", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, req)
	})
}

// frameGuard keeps other sites from showing Libro in a frame, where a page
// could trick the user into clicking its controls.
func frameGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.Header.Get("Sec-Fetch-Dest") {
		case "iframe", "frame", "embed", "object":
			if site := req.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
				http.Error(w, "Libro cannot be shown in another site's frame", http.StatusForbidden)
				return
			}
		}
		w.Header().Add("Content-Security-Policy", "frame-ancestors 'self'")
		next.ServeHTTP(w, req)
	})
}

// RunServer runs the Libro server under the holder (see RunHolder), which
// keeps the terminals and passes requests on. `serve --check` tells a holder
// whether this build can replace its server.
func RunServer(assets embed.FS, args []string) error {
	if len(args) == 1 && args[0] == "--check" {
		fmt.Printf("libro-server %d\n", holderProtocol)
		return nil
	}
	// Separate from --check, whose exact output holders of earlier builds compare.
	if len(args) == 1 && args[0] == "--holder-code" {
		fmt.Println(version.Holder)
		return nil
	}
	holderURL, token := os.Getenv("LIBRO_HOLDER_URL"), os.Getenv("LIBRO_HOLDER_TOKEN")
	if holderURL == "" || token == "" {
		return errors.New("libro serve runs only under libro")
	}
	desktopWindow = os.Getenv("LIBRO_DESKTOP") == "1"
	start := os.Getenv("LIBRO_SERVER_START")
	installedExecutable = os.Getenv("LIBRO_INSTALLED")
	// Commands the server runs do not need the holder's address.
	for _, name := range []string{"LIBRO_HOLDER_URL", "LIBRO_HOLDER_TOKEN", "LIBRO_DESKTOP", "LIBRO_SERVER_START", "LIBRO_INSTALLED"} {
		_ = os.Unsetenv(name)
	}
	terminals := newHolderTerminals(holderURL, token)
	if err := terminals.call("hello", holderProtocol, nil); err != nil {
		return err
	}
	tm = terminals
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer func() { _ = listener.Close() }()

	installShutdownSignalHandler()
	InitDB()
	defer CloseDB()
	// Terminals stop only when the holder quits Libro, not when this server fails.
	defer sm.flushLayout()
	backendSessionID()
	app := r.NewApp()
	app.Title = "Libro"
	// Slow work shows its own busy state; see beginSwitch in workspace.js.
	app.Loader = r.LoaderNone
	// Only Libro's own pages may show it in a frame (see frameGuard). Electron
	// webviews, such as a browser panel showing a development Libro, are not frames.
	app.FrameOptions = "SAMEORIGIN"
	// Files saves send whole text files up to the 1 MB preview limit.
	app.MessageLimit = func(*http.Request) int64 { return 8 << 20 }
	if name := os.Getenv("LIBRO_INSTANCE"); name != "" {
		app.Title += " (" + name + ")"
	}
	app.Description = "Application Manager"
	app.Assets(assets, "assets", "/assets/")
	app.Favicon = "/assets/logo.svg"
	registerStyles(app)
	registerWidgets(app)
	registerPhone(app)

	registerSettingsActions(app)
	registerFilesActions(app)
	registerReposActions(app)
	registerReleasesActions(app)
	registerVoiceRoutes(app)
	registerBrowserFrameRoutes(app)
	registerBackendAttachments(app)
	registerWorkspaceAction(app, "app.notify", func(_ *r.Context, in actionAppNotifyInput) (r.Result, error) {
		title := in.Title
		subtitle := in.Subtitle
		variant := in.Variant
		return showToastJS(title, subtitle, variant), nil
	})
	// Open add dialog
	registerWorkspaceAction(app, "app.dialog.open", func(_ *r.Context, _ sessionInput) (r.Result, error) {
		return trustedResponse(`if(window.libroWorkspace)libroWorkspace.launcher();`), nil
	})
	// Quick browse - open URL or Google search

	// Open Neovim if available, otherwise fall back to Vim; notify if neither exists.
	registerWorkspaceAction(app, "app.nvim.open", func(_ *r.Context, in sessionInput) (r.Result, error) {
		sid := inputSID(in.SID)
		cmd := ""
		name := ""
		if _, err := exec.LookPath("nvim"); err == nil {
			cmd = "nvim"
			name = "nvim"
		} else if _, err := exec.LookPath("vim"); err == nil {
			cmd = "vim"
			name = "vim"
		}
		if cmd == "" {
			return showToastJS("Editor not installed", "Install nvim or vim to use ⌘/Win+E", "error"), nil
		}
		return r.Result{}.Run(actionAppStart.Call(actionAppStartInput{SID: sid, Type: "terminal", Command: cmd, Writable: new(true), Name: name, Side: "right"})), nil
	})
	// Open the Pi coding agent if available.
	registerWorkspaceAction(app, "app.pi.open", func(_ *r.Context, in sessionInput) (r.Result, error) {
		sid := inputSID(in.SID)
		if _, err := exec.LookPath("pi"); err != nil {
			return showToastJS("Pi agent not installed", "Install pi to use ⌘/Win+Y", "error"), nil //nolint:nilerr // a missing command is shown to the user
		}
		return r.Result{}.Run(actionAppStart.Call(actionAppStartInput{SID: sid, Type: "terminal", Command: "pi", Writable: new(true), Name: "pi", Side: "right"})), nil
	})
	registerWorkspaceAction(app, "plugin.open", func(_ *r.Context, in actionPluginOpenInput) (r.Result, error) {
		sid := inputSID(in.SID)
		id := in.Plugin
		dock := in.Dock
		for _, p := range plugins() {
			if p.ID != id {
				continue
			}
			p.Command = agentCommand(p)
			if p.Command != "" {
				if _, err := exec.LookPath(extractBaseCmd(p.Command)); err != nil {
					return showToastJS(p.Name+" is not installed", "Install "+extractBaseCmd(p.Command)+" and try again.", "error"), nil //nolint:nilerr // a missing command is shown to the user
				}
			}
			if !validDock(dock) {
				dock = p.Dock
			}
			return r.Result{}.Run(actionAppStart.Call(actionAppStartInput{SID: sid, Type: string(p.Type), Command: p.Command, Url: p.URL, Name: p.Name, Plugin: p.ID, Dock: dock, Writable: new(true)})), nil
		}
		return r.Result{}.Run(r.Notify("error", "Plugin not found")), nil
	})
	registerWorkspaceAction(app, "app.dock", func(_ *r.Context, in actionAppDockInput) (r.Result, error) {
		sid := inputSID(in.SID)
		id := in.ID
		dock := in.Dock
		if !validDock(dock) || dock == "bottom" {
			return r.Result{}, nil
		}
		state := sm.Get(sid)
		for _, a := range state.Apps {
			if a.ID == id {
				if dock == "center" && !isAgentApp(a) {
					return r.Result{}.Run(r.Notify("error", "The main area is only for agents")), nil
				}
				sm.SetAppPlugin(sid, id, a.PluginID, dock)
				return r.Merge(r.Result{}.Run(r.SetAttr("frame-"+id, "data-dock", dock)), clientScript("if(window.libroWorkspace)libroWorkspace.select(props[0]);", id)), nil
			}
		}
		return r.Result{}, nil
	})
	// Start an application instance.
	actionAppStart = registerWorkspaceAction(app, "app.start", func(_ *r.Context, in actionAppStartInput) (r.Result, error) {
		sid := inputSID(in.SID)
		if project, ok := inputField(in.AutolaunchProject); ok {
			state := sm.Get(sid)
			if state.ActiveProject != project || slices.ContainsFunc(state.Apps, isAgentApp) || state.thread(project) != nil && projectAutolaunchPlugin(state) == nil {
				return r.Result{}, nil
			}
		}
		appType := in.Type
		name := in.Name
		side := in.Side
		pluginID := in.Plugin
		if pluginID == "" && appType == "terminal" {
			command := in.Command

			candidate := pluginForApp(Application{Type: AppTypeTerminal, Command: command})
			if candidate.Dock == "center" && strings.TrimSpace(command) == candidate.Command {
				pluginID = candidate.ID
			}
		}
		dock := in.Dock
		if pluginID != "" {
			var plugin *Plugin
			for _, candidate := range plugins() {
				if candidate.ID == pluginID {
					matched := candidate
					plugin = &matched
					break
				}
			}
			if plugin == nil {
				return r.Result{}.Run(r.Notify("error", "Plugin not found")), nil
			}
			if plugin.Disabled || plugin.Removed {
				return r.Result{}.Run(r.Notify("error", "This agent is disabled in Settings")), nil
			}
			plugin.Command = agentCommand(*plugin)
			if plugin.Type == AppTypeTerminal {
				in.Command = plugin.Command
			}
			if plugin.Command != "" {
				if _, err := exec.LookPath(extractBaseCmd(plugin.Command)); err != nil {
					return showToastJS(plugin.Name+" is not installed", "Install "+extractBaseCmd(plugin.Command)+" and try again.", "error"), nil //nolint:nilerr // a missing command is shown to the user
				}
			}
		}
		command := in.Command
		threadState := sm.Get(sid)
		candidate := Application{Type: AppType(appType), Command: command, PluginID: pluginID, Dock: dock}
		var replacedJS r.Result
		autolaunch := in.AutolaunchProject != nil
		replaceAgent := in.ReplaceAgent
		addAgent := in.AddAgent
		replaceIndex := -1
		thread := threadState.thread(threadState.ActiveProject)
		inThread := thread != nil
		keepTitle := false
		if !autolaunch && isAgentApp(candidate) && replaceAgent {
			if inThread && thread.Managed && slices.ContainsFunc(threadState.Apps, isAgentApp) {
				return r.Result{}.Run(r.Notify("error", "The parent agent controls the agent in this child thread")), nil
			}
			// Replacing one of several agent panels, or an agent outside a
			// thread, closes only that panel. A thread's only agent starts a
			// fresh thread session below instead.
			if in.ReplaceID != "" {
				index := slices.IndexFunc(threadState.Apps, func(app Application) bool { return app.ID == in.ReplaceID && isAgentApp(app) })
				if index < 0 {
					return r.Result{}.Run(r.Notify("error", "That agent panel is no longer open")), nil
				}
				primary := slices.IndexFunc(threadState.Apps, isAgentApp) == index
				others := slices.ContainsFunc(threadState.Apps, func(app Application) bool { return app.ID != in.ReplaceID && isAgentApp(app) })
				if !inThread || others {
					apps, _, err := sm.CloseThreadAgent(sid, in.ReplaceID)
					if err != nil {
						return r.Result{}.Run(r.Notify("error", "Could not replace agent")), nil //nolint:nilerr // the error is shown to the user
					}
					if apps == nil {
						if removed := sm.RemoveAppByID(sid, in.ReplaceID); removed != nil {
							apps = []Application{*removed}
						}
					}
					for _, existing := range apps {
						tm.Stop(existing.ID)
						replacedJS = replacedJS.Add(removeAppJS(existing.ID))
					}
					// The new panel takes the old one's place. A thread's primary
					// panel goes last instead, so the new agent does not resume the
					// thread session that moved to the next agent.
					if !inThread || !primary {
						replaceIndex = index
					}
					// The primary agent's description stays with a replaced secondary.
					keepTitle = !primary
					addAgent = addAgent || inThread
					replaceAgent = false
				}
			}
		}
		if !autolaunch && isAgentApp(candidate) && inThread && (replaceAgent || !slices.ContainsFunc(threadState.Apps, isAgentApp)) {
			removed, err := sm.ReplaceThreadAgent(sid, pluginID, command)
			if err != nil {
				return r.Result{}.Run(r.Notify("error", "Could not replace agent")), nil //nolint:nilerr // the error is shown to the user
			}
			for _, existing := range removed {
				tm.Stop(existing.ID)
				replacedJS = replacedJS.Add(removeAppJS(existing.ID))
			}
		}
		// A new agent in a project checkout or worktree starts a fresh
		// conversation, so it drops the previous agent's description.
		if !in.AddAgent && !keepTitle && isAgentApp(candidate) && !inThread {
			if _, path := threadProjectContext(threadState, threadState.ActiveProject); path != "" {
				_ = clearAgentTitle(path)
			}
		}
		if threadState.thread(threadState.ActiveProject) != nil {
			if !threadState.canStartThreadApp(candidate, addAgent) {
				return r.Result{}, nil
			}
		}
		width := DBDefaultPanelWidth()
		if w, ok := sm.ToolWidth(sid); ok && appDock(candidate) == "right" {
			width = w
		}
		if val, ok := inputField(in.Width); ok && val != "" {
			width = Width(val)
		}
		if dock == "center" && !isAgentApp(Application{Type: AppType(appType), Command: command, PluginID: pluginID}) {
			return r.Result{}.Run(r.Notify("error", "The main area is only for agents. Add other agents as agent plugins.")), nil
		}
		if dock == "bottom" {
			width = WidthFull
			if appType != "terminal" || (pluginID != "" && pluginID != "terminal") {
				return r.Result{}.Run(r.Notify("error", "The bottom panel only supports a shell terminal")), nil
			}
			in.Command = ""
			name = "Terminal"
			for _, existing := range sm.Get(sid).Apps {
				if appDock(existing) == "bottom" {
					return clientScript("if(window.libroWorkspace)libroWorkspace.select(props[0]);", existing.ID), nil
				}
			}
		}
		// Compute insertion index relative to currently selected app
		insertIdx := -1 // default: append
		switch side {
		case "left":
			insertIdx = sm.SelectedIndex(sid)
		case "right":
			insertIdx = sm.SelectedIndex(sid) + 1
		}
		if replaceIndex >= 0 {
			insertIdx = replaceIndex
		}
		pwd := sm.GetActiveProjectPath(sid)
		if appType == "terminal" {
			command := in.Command

			command = strings.TrimSpace(command)
			if command == "" {
				command = components.UserShellBase()
			}
			command = withProjectDir(command, pwd)

			writable := true
			if val, ok := inputField(in.Writable); ok {
				writable = val
			}

			iconURL := in.IconUrl

			// Check if strip already exists
			stateBefore := sm.Get(sid)
			hadApps := len(stateBefore.Apps)

			appID := sm.NextAppID()
			sm.InsertTerminalPlaceholder(sid, appID, width, command, writable, name, iconURL, insertIdx)
			sm.SetAppPlugin(sid, appID, pluginID, dock)

			state := sm.Get(sid)
			newApp := &state.Apps[state.SelectedIndex]

			topBarJS := r.Result{}.Morph(TopBarID, renderTopBar(state, sid))
			projJS := projectsJS(state)
			hydrateJS := hydrateAppAfterScrollJS(actionAppHydrateInput{SID: sid, ID: newApp.ID})
			if hadApps > 0 {
				frame := renderAppFramePlaceholder(*newApp, state.SelectedIndex, true, sid)
				return r.Merge(replacedJS, insertAppJS(frame, false, state.ActiveProject), navigateJS(state, sid), topBarJS, projJS, hydrateJS), nil
			}

			return r.Merge(replacedJS, r.Result{}.Morph(projectMainID(state.ActiveProject), renderMainAreaWithPlaceholder(state, sid, newApp.ID)), topBarJS, projJS, navigateJS(state, sid), hydrateJS), nil
		}

		// URL app
		url := in.Url
		url = strings.TrimSpace(url)
		if url != "" {
			url = strings.ReplaceAll(url, "__dir__", pwd)
			url = ensureScheme(url)
		}

		return insertURLPanel(sid, url, name, pluginID, dock, width, insertIdx), nil
	})
	registerWorkspaceAction(app, "app.hydrate", func(_ *r.Context, in actionAppHydrateInput) (r.Result, error) {
		return hydrateApp(inputSID(in.SID), in.ID, in.OpenURL), nil
	})
	// Close/remove application
	actionAppClose = registerWorkspaceAction(app, "app.close", func(_ *r.Context, in actionAppCloseInput) (r.Result, error) {
		sid := inputSID(in.SID)
		appID := in.ID
		if appID == "" {
			return r.Result{}, nil
		}
		return closeWorkspaceApp(sid, appID), nil
	})
	// Close every panel except the selected one (thread agents and shared panels stay).
	registerWorkspaceAction(app, "app.close.others", func(_ *r.Context, in actionAppCloseOthersInput) (r.Result, error) {
		sid := inputSID(in.SID)
		keepID := in.ID
		return closeOtherPanels(sid, keepID), nil
	})
	registerWorkspaceAction(app, "project.close.check", func(_ *r.Context, in sessionInput) (r.Result, error) {
		sid := inputSID(in.SID)
		state := sm.Get(sid)
		return showCloseDialogJS([]ProjectApps{{Name: workspaceProjectLabel(state), Apps: state.Apps}},
			"Close project?", "Close project", "project.close", sid), nil
	})
	// Close current (selected) app — no app ID needed from client
	registerWorkspaceAction(app, "app.close.current", func(_ *r.Context, in sessionInput) (r.Result, error) {
		sid := inputSID(in.SID)
		state := sm.Get(sid)
		if len(state.Apps) == 0 {
			return r.Result{}, nil
		}
		appID := state.Apps[state.SelectedIndex].ID
		return closeWorkspaceApp(sid, appID), nil
	})
	// Emergency restart for a terminal app's native PTY session.
	registerWorkspaceAction(app, "app.terminal.restart", func(_ *r.Context, in actionAppTerminalRestartInput) (r.Result, error) {
		sid := inputSID(in.SID)
		appID := in.ID
		if appID == "" {
			return r.Result{}.Run(r.Notify("error", "No terminal app selected")), nil
		}
		generation := tm.Generation()
		state := sm.Get(sid)
		var term *Application
		for i := range state.Apps {
			if state.Apps[i].ID == appID {
				term = &state.Apps[i]
				break
			}
		}
		if term == nil || term.Type != AppTypeTerminal || term.Command == "" || !term.TerminalReady {
			return r.Result{}.Run(r.Notify("error", "Selected app is not a running terminal")), nil
		}
		if term.PluginID == "project-command" {
			path := term.ApplicationPath
			if path == "" {
				path = sm.GetActiveProjectPath(sid)
			}
			js, _, err := controlApplication(sid, path, "restart")
			if err != nil {
				return r.Merge(js, r.Result{}.Run(r.Notify("error", err.Error()))), nil
			}
			return js, nil
		}
		pwd := sm.GetActiveProjectPath(sid)
		var environment []string
		if isAgentApp(*term) {
			environment = append(agentEnvironmentList(), "LIBRO_APPLICATION_PATH="+pwd, "LIBRO_PANEL_ID="+term.ID)
		}
		// Stopping saves the final session ID, which the resume command needs.
		tm.Stop(term.ID)
		command, reportSession := agentLaunch(sid, *term)
		if _, err := tm.StartWithSessionReporter(generation, term.ID, command, pwd, term.Writable, environment, reportSession); err != nil {
			return r.Result{}.Run(r.Notify("error", "Failed to restart terminal: "+err.Error())), nil //nolint:nilerr // the error is shown to the user
		}
		// Keep a resumed project's description; only fresh agents clear it.
		var js r.Result
		if state.workspaceAgent(state.ActiveProject, term.ID) && term.SessionID == "" && state.thread(state.ActiveProject) == nil && clearAgentTitle(pwd) == nil {
			js = projectsJS(state)
		}
		return r.Merge(js, clientScript("(function(){if(window.__libroRestartTerminal)window.__libroRestartTerminal(props[0]);})();", term.ID), settleAppFrameJS(term.ID), r.Result{}.Run(r.Notify("success", "Terminal restarted"))), nil
	})
	// Navigate left - JS-only update to preserve iframes
	registerWorkspaceAction(app, "app.navigate.left", func(_ *r.Context, in sessionInput) (r.Result, error) {
		sid := inputSID(in.SID)
		sm.NavigateLeft(sid)
		state := sm.Get(sid)
		return r.Merge(navigateJS(state, sid), updateAppPreviewJS(state)), nil
	})
	// Navigate right - JS-only update to preserve iframes
	registerWorkspaceAction(app, "app.navigate.right", func(_ *r.Context, in sessionInput) (r.Result, error) {
		sid := inputSID(in.SID)
		sm.NavigateRight(sid)
		state := sm.Get(sid)
		return r.Merge(navigateJS(state, sid), updateAppPreviewJS(state)), nil
	})
	// Move app left — swap with neighbor, JS-only DOM swap to preserve iframes
	registerWorkspaceAction(app, "app.move.left", func(_ *r.Context, in sessionInput) (r.Result, error) {
		sid := inputSID(in.SID)
		if !sm.MoveAppLeft(sid) {
			return r.Result{}, nil
		}
		state := sm.Get(sid)
		return r.Merge(moveAppJS(state, sid, "left"), r.Result{}.Morph(TopBarID, renderTopBar(state, sid))), nil
	})
	// Move app right — swap with neighbor, JS-only DOM swap to preserve iframes
	registerWorkspaceAction(app, "app.move.right", func(_ *r.Context, in sessionInput) (r.Result, error) {
		sid := inputSID(in.SID)
		if !sm.MoveAppRight(sid) {
			return r.Result{}, nil
		}
		state := sm.Get(sid)
		return r.Merge(moveAppJS(state, sid, "right"), r.Result{}.Morph(TopBarID, renderTopBar(state, sid))), nil
	})
	// Move selected app to another project, then activate that project.
	registerWorkspaceAction(app, "app.move.to.project", func(_ *r.Context, in actionAppMoveToProjectInput) (r.Result, error) {
		sid := inputSID(in.SID)
		target := in.Target
		kind := in.Kind
		parentProject := in.Project
		wtPath := in.Path
		branch := in.Branch
		if target == "" {
			return r.Result{}.Run(r.Notify("error", "Project not found")), nil
		}
		if kind == "worktree" && parentProject != "" && wtPath != "" && branch != "" {
			sm.AddVirtualProject(sid, target, wtPath, parentProject)
		}
		prevState := sm.Get(sid)
		if len(prevState.Apps) == 0 || prevState.SelectedIndex < 0 || prevState.SelectedIndex >= len(prevState.Apps) {
			return r.Result{}.Run(r.Notify("error", "No selected app")), nil
		}
		sourceProject := prevState.ActiveProject
		appID := prevState.Apps[prevState.SelectedIndex].ID
		targetHadApps := projectHasRunningApps(prevState, target)
		sm.NoteProjectRendered(sid, target, in.Rendered)
		targetRenderedBefore := sm.IsProjectRendered(sid, target)
		if sourceProject == target {
			return focusSelectedAppJS(prevState), nil
		}
		moved, ok := sm.MoveSelectedAppToProject(sid, target)
		if !ok || moved == nil {
			return r.Result{}.Run(r.Notify("error", "Project not found")), nil
		}
		state := sm.Get(sid)
		var js r.Result
		js = js.Add(closeDevtoolsForAppJS(appID))
		if sourceSnap, ok := state.snapshots[sourceProject]; ok && sourceSnap != nil && len(sourceSnap.Apps) > 0 {
			js = js.Add(removeAppJS(appID))
			js = js.Add(navigateProjectJS(sourceProject, sourceSnap.Apps, sourceSnap.SelectedIndex, sid))
		} else {
			js = js.Add(trustedResponse(parkFloatingPopupsJS()))
			js = js.Add(r.Result{}.Morph(projectMainID(sourceProject), renderMainAreaForProject(state, sid, sourceProject)))
		}
		if targetRenderedBefore {
			if targetHadApps {
				frame := renderAppFrame(*moved, state.SelectedIndex, true, sid)
				js = js.Add(insertAppJS(frame, false, target))
				js = js.Add(switchProjectJS(target, nil))
				js = js.Add(navigateJS(state, sid))
			} else {
				js = js.Add(r.Result{}.Morph(projectMainID(target), renderMainArea(state, sid)))
				js = js.Add(switchProjectJS(target, nil))
			}
		} else {
			js = js.Add(switchProjectJS(target, renderMainArea(state, sid)))
		}
		return r.Result{}.
			Add(projectsJS(state)).
			Morph(TopBarID, renderTopBar(state, sid)).
			Add(js).
			Add(pendingTerminalsJS(state, sid)).
			Add(updateHashJS(target)).
			Add(focusSelectedAppJS(state)), nil
	})
	// Resize app to specific width — JS-only update to preserve iframes
	registerWorkspaceAction(app, "app.resize", func(_ *r.Context, in actionAppResizeInput) (r.Result, error) {
		sid := inputSID(in.SID)
		appID := in.ID
		if appID == "" {
			return r.Result{}, nil
		}
		width := WidthLG
		if v, ok := inputField(in.Width); ok && v != "" {
			width = Width(v)
		}
		maxPixels := 0
		if v, ok := inputField(in.MaxPixel); ok {
			maxPixels = int(v)
		}
		width = width.ClampFixedPixel(maxPixels)
		if sm.SetAppWidthByID(sid, appID, width) < 0 {
			return r.Result{}, nil
		}
		return resizeJS(sm.Get(sid), width, appID, sm.SyncToolWidth(sid, appID)...), nil
	})
	// Toggle full width while keeping the other panels visible.
	registerWorkspaceAction(app, "app.resize.max.toggle", func(_ *r.Context, in actionAppResizeMaxToggleInput) (r.Result, error) {
		sid := inputSID(in.SID)
		maxPixels := 0
		if v, ok := inputField(in.MaxPixel); ok {
			maxPixels = int(v)
		}
		width, appID := sm.ToggleMaxWidth(sid, maxPixels)
		if appID == "" {
			return r.Result{}, nil
		}
		return resizeJS(sm.Get(sid), width, appID, sm.SyncToolWidth(sid, appID)...), nil
	})
	// Toggle maximize — switch selected app between full width and previous width
	registerWorkspaceAction(app, "app.maximize.toggle", func(_ *r.Context, in sessionInput) (r.Result, error) {
		sid := inputSID(in.SID)
		state := sm.Get(sid)
		if len(state.Apps) == 0 {
			return r.Result{}, nil
		}
		return clientScript("if(window.libroWorkspace)libroWorkspace.maximize(props[0]);", selectedAppID(state)), nil
	})
	// Step selected app width by one tier up/down.
	registerWorkspaceAction(app, "app.resize.step", func(_ *r.Context, in actionAppResizeStepInput) (r.Result, error) {
		sid := inputSID(in.SID)
		delta := 0
		if v, ok := inputField(in.Delta); ok {
			delta = int(v)
		}
		if delta == 0 {
			return r.Result{}, nil
		}
		maxPixels := 0
		if v, ok := inputField(in.MaxPixel); ok {
			maxPixels = int(v)
		}
		newWidth, appID := sm.StepSelectedAppWidth(sid, delta, maxPixels)
		if appID == "" {
			return r.Result{}, nil
		}
		return resizeJS(sm.Get(sid), newWidth, appID, sm.SyncToolWidth(sid, appID)...), nil
	})
	// Select specific app - JS-only update to preserve iframes
	actionAppSelect = registerWorkspaceAction(app, "app.select", func(_ *r.Context, in actionAppSelectInput) (r.Result, error) {
		sid := inputSID(in.SID)
		idx := 0
		if v, ok := inputField(in.Index); ok {
			idx = int(v)
		}
		sm.SelectApp(sid, idx)
		state := sm.Get(sid)
		if focus, ok := inputField(in.Focus); ok && !focus {
			return r.Result{}, nil
		}
		return r.Merge(navigateJS(state, sid), updateAppPreviewJS(state)), nil
	})
	// Open an empty browser panel
	registerWorkspaceAction(app, "app.browse.open", func(_ *r.Context, in actionAppBrowseOpenInput) (r.Result, error) {
		sid := inputSID(in.SID)
		side := in.Side

		// Compute insertion index relative to currently selected app
		insertIdx := -1 // default: append
		switch side {
		case "left":
			insertIdx = sm.SelectedIndex(sid)
		case "right":
			insertIdx = sm.SelectedIndex(sid) + 1
		}
		width := DBDefaultPanelWidth()
		if w, ok := sm.ToolWidth(sid); ok {
			width = w
		}
		return insertURLPanel(sid, "", "New Tab", "", "", width, insertIdx), nil
	})
	// Quick open - show the app search dialog
	registerWorkspaceAction(app, "plugin.launcher.open", func(_ *r.Context, _ sessionInput) (r.Result, error) {
		return trustedResponse(`if(window.libroWorkspace)libroWorkspace.launcher();`), nil
	})
	// Execute a terminal command directly (called from search dialog)

	// Set URL for a running app — navigates the iframe and updates session state only.
	registerWorkspaceAction(app, "app.url.set", func(_ *r.Context, in actionAppUrlSetInput) (r.Result, error) {
		sid := inputSID(in.SID)
		appID := in.ID
		newURL := in.Url
		newURL = strings.TrimSpace(newURL)
		if appID == "" || newURL == "" {
			return r.Result{}, nil
		}
		// Ensure URL has a scheme
		newURL = ensureScheme(newURL)
		idx := sm.SetAppURLByID(sid, appID, newURL)
		if idx < 0 {
			return r.Result{}, nil
		}
		if observed := in.Observed; observed {
			return r.Result{}, nil
		}
		// Navigate the running browser instance.
		return r.Merge(clientScript("window.__libroWvNavigate(props[0],props[1]);", appID, newURL), r.Result{}.Run(r.SetValue("urlinput-"+appID, newURL))), nil
	})

	// Lookup directories for the unified project dialog. Bare terms search common
	// code roots recursively; absolute paths list matching child directories.
	app.GET("/project/lookup", func(w http.ResponseWriter, req *http.Request) {
		if !authorizeVoice(w, req) {
			return
		}
		ctx, cancel := context.WithTimeout(req.Context(), 5*time.Second)
		defer cancel()
		matches := projectDirLookup(ctx, req.URL.Query().Get("query"))
		if req.Context().Err() != nil {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(matches)
	})
	// Open the unified project dialog in folder-browse mode.
	registerWorkspaceAction(app, "project.dialog.open", func(_ *r.Context, _ sessionInput) (r.Result, error) {
		return trustedResponse(`if(window.__libroOpenProjectDialog)window.__libroOpenProjectDialog();`), nil
	})
	// Close project dialog
	registerWorkspaceAction(app, "project.dialog.close", func(_ *r.Context, in sessionInput) (r.Result, error) {
		sid := inputSID(in.SID)
		sm.CloseProjectDialog(sid)
		return r.Result{}.Run(r.Hide(ProjectDialogID)), nil
	})
	// Create a new project
	registerSwitchAction(app, "project.create", func(_ *r.Context, in actionProjectCreateInput) (r.Result, error) {
		sid := inputSID(in.SID)
		path := in.ProjectPath
		path = strings.TrimSpace(path)
		if path == "" {
			return r.Result{}.Run(r.Notify("error", "Folder path is required")), nil
		}
		path = filepath.Clean(expandUserPath(path))
		if !filepath.IsAbs(path) {
			return r.Result{}.Run(r.Notify("error", "Path must be absolute")), nil
		}
		name, ok := projectNameForPath(sid, path)
		if !ok {
			return r.Result{}.Run(r.Notify("error", "Invalid folder selected")), nil
		}

		// If the folder doesn't exist, surface the inline confirm bar instead
		// of failing — the user can either confirm creation or cancel.
		if info, statErr := os.Stat(path); statErr != nil || !info.IsDir() {
			msg := "Folder does not exist: " + path
			return r.Result{}.Run(r.Seq(r.SetText("project-path-confirm-msg", msg+" — Create it?"), r.SetAttr("project-path-confirm", "data-path", path), r.Show("project-path-confirm"))), nil //nolint:nilerr // a missing folder is offered for creation

		}
		return finalizeProjectCreate(sid, path, name, false), nil
	})
	// Open a folder as a session-only project. This sets the active working
	// directory for newly opened apps without persisting it to the project list.
	registerWorkspaceAction(app, "project.open.folder", func(_ *r.Context, in actionProjectOpenFolderInput) (r.Result, error) {
		sid := inputSID(in.SID)
		path := in.ProjectPath
		path = strings.TrimSpace(path)
		if path == "" {
			return r.Result{}.Run(r.Notify("error", "Folder path is required")), nil
		}
		path = filepath.Clean(expandUserPath(path))
		if !filepath.IsAbs(path) {
			return r.Result{}.Run(r.Notify("error", "Path must be absolute")), nil
		}
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			return r.Result{}.Run(r.Notify("error", "Folder does not exist")), nil //nolint:nilerr // the error is shown to the user
		}
		name, ok := projectNameForPath(sid, path)
		if !ok {
			return r.Result{}.Run(r.Notify("error", "Invalid folder selected")), nil
		}
		return finalizeProjectCreate(sid, path, name, true), nil
	})
	// Confirm creating a missing project folder, then create the project.
	registerSwitchAction(app, "project.create.confirm", func(_ *r.Context, in actionProjectCreateConfirmInput) (r.Result, error) {
		sid := inputSID(in.SID)
		path := in.Path
		path = strings.TrimSpace(path)
		if path == "" {
			return r.Result{}.Run(r.Notify("error", "Folder path is required")), nil
		}
		path = filepath.Clean(expandUserPath(path))
		if !filepath.IsAbs(path) {
			return r.Result{}.Run(r.Notify("error", "Path must be absolute")), nil
		}
		if err := os.MkdirAll(path, 0o755); err != nil {
			return r.Result{}.Run(r.Notify("error", "Failed to create folder: "+err.Error())), nil //nolint:nilerr // the error is shown to the user
		}
		name, ok := projectNameForPath(sid, path)
		if !ok {
			return r.Result{}.Run(r.Notify("error", "Invalid folder selected")), nil
		}
		return finalizeProjectCreate(sid, path, name, false), nil
	})
	// Close every panel and terminal in the requested workspace (active by default).
	actionProjectClose = registerWorkspaceAction(app, "project.close", func(_ *r.Context, in actionProjectCloseInput) (r.Result, error) {
		response, err := closeWorkspace(inputSID(in.SID), in.Name)
		if err != nil {
			return r.Result{}.Run(r.Notify("error", "Could not close workspace: "+err.Error())), nil //nolint:nilerr // the error is shown to the user
		}
		return response, nil
	})

	registerWorkspaceAction(app, "thread.discard", func(_ *r.Context, in actionThreadDiscardInput) (r.Result, error) {
		js, err := discardAgentThread(inputSID(in.SID), in.ID)
		if err != nil {
			return r.Merge(js, r.Result{}.Run(r.Notify("error", "Could not discard thread: "+err.Error()))), nil //nolint:nilerr // the error is shown to the user
		}
		return js, nil
	})
	registerThreadActions(app, switchToProjectWithAgent)
	registerFinishThreadActions(app)
	// Switch active project
	registerSwitchAction(app, "project.switch", func(_ *r.Context, in actionProjectSwitchInput) (r.Result, error) {
		sid := inputSID(in.SID)
		name := in.Name
		sm.NoteProjectRendered(sid, name, in.Rendered)
		resp, ok := switchToProjectWithAgent(sid, name, "")
		if !ok {
			return r.Result{}.Run(r.Notify("error", "Project not found")), nil
		}
		id := in.AppId
		if focusAgent := in.FocusAgent; focusAgent && id == "" {
			for _, panel := range sm.Get(sid).Apps {
				if panel.Dock == "center" {
					id = panel.ID
					break
				}
			}
		}
		if id != "" {
			for index, panel := range sm.Get(sid).Apps {
				if panel.ID == id {
					sm.SelectApp(sid, index)
					resp = r.Merge(resp, navigateJS(sm.Get(sid), sid))
					resp = r.Merge(resp, clientScript("libroWorkspace.select(props[0], false);", id))
					break
				}
			}
		}
		return resp, nil
	})
	// Rename a project inside Libro; its folder and key stay the same.
	registerWorkspaceAction(app, "project.rename", func(_ *r.Context, in actionProjectRenameInput) (r.Result, error) {
		sid := inputSID(in.SID)
		label := strings.TrimSpace(in.Label)
		if !sm.RenameProject(sid, in.Name, label) {
			return r.Result{}.Run(r.Notify("error", "Project not found")), nil
		}
		DBRenameProject(in.Name, label)
		return projectsJS(sm.Get(sid)), nil
	})
	// Reorder projects in the sidebar
	registerWorkspaceAction(app, "project.reorder", func(_ *r.Context, in actionProjectReorderInput) (r.Result, error) {
		sid := inputSID(in.SID)
		DBReorderProjects(sm.ReorderProjects(sid, in.Names))
		return projectsJS(sm.Get(sid)), nil
	})
	// Remove a project
	registerWorkspaceAction(app, "project.remove", func(_ *r.Context, in actionProjectRemoveInput) (r.Result, error) {
		sid := inputSID(in.SID)
		name := in.Name
		if name == "" {
			return r.Result{}, nil
		}

		// Check if we're removing the active project
		stateBefore := sm.Get(sid)
		wasActive := stateBefore.ActiveProject == name
		apps, ok := sm.RemoveProject(sid, name)
		if !ok {
			return r.Result{}.Run(r.Notify("error", "Cannot remove project")), nil
		}

		// Cleanup apps from the removed project's snapshot
		for _, a := range apps {
			if a.Type == AppTypeTerminal {
				tm.Stop(a.ID)
			}
		}
		state := sm.Get(sid)

		// Remove project from DB
		DBRemoveProject(name)
		resp := r.Result{}.
			Add(trustedResponse(parkFloatingPopupsJS())).
			Add(projectsJS(state)).
			Morph(TopBarID, renderTopBar(state, sid)).
			Add(r.Result{}.Run(r.Remove(projectMainID(name))))
		if wasActive {
			var content *r.Node
			if !sm.IsProjectRendered(sid, state.ActiveProject) {
				content = renderMainArea(state, sid)
			}
			resp = resp.Add(switchProjectJS(state.ActiveProject, content)).
				Add(pendingTerminalsJS(state, sid)).
				Add(updateHashJS(state.ActiveProject)).
				Add(focusSelectedAppJS(state))
		}
		return resp, nil
	})
	// Check if there are running apps before closing — returns JS to show dialog or force close
	registerWorkspaceAction(app, "app.close.check", func(_ *r.Context, in sessionInput) (r.Result, error) {
		sid := inputSID(in.SID)
		sm.mu.RLock()
		sessionIDs := make([]string, 0, len(sm.states))
		for id := range sm.states {
			sessionIDs = append(sessionIDs, id)
		}
		sm.mu.RUnlock()
		var projectApps []ProjectApps
		for _, id := range sessionIDs {
			projectApps = append(projectApps, sm.GetAllRunningApps(id)...)
		}

		// No running apps — close immediately
		if len(projectApps) == 0 {
			return r.Result{}.Run(actionAppCloseAll.Call(sessionInput{SID: sid})), nil
		}
		return showCloseDialogJS(projectApps, "Quit Libro?", "Quit", "app.close.all", sid), nil
	})
	// Finish cleanup before allowing the renderer to close the desktop window.
	// Without a desktop process the server keeps running, so the next page restores again.
	actionAppCloseAll = registerWorkspaceAction(app, "app.close.all", func(_ *r.Context, _ sessionInput) (r.Result, error) {
		stopRuntime()
		sm.backendMu.Lock()
		sm.backendSID = ""
		sm.backendMu.Unlock()
		sm.mu.Lock()
		sm.states = make(map[string]*AppState)
		sm.mu.Unlock()
		sm.reopenLayout()
		tm.Resume()
		return trustedResponse(`if(window.libroElectron)window.libroElectron.forceClose();else window.close();`), nil
	})
	// Switch to a worktree (creates virtual project if needed)
	registerSwitchAction(app, "worktree.switch", func(_ *r.Context, in actionWorktreeSwitchInput) (r.Result, error) {
		sid := inputSID(in.SID)
		parentProject := in.Project
		wtPath := in.Path
		branch := in.Branch
		if parentProject == "" || wtPath == "" || branch == "" {
			return r.Result{}, nil
		}
		prevState := sm.Get(sid)
		closeDevtoolsJS := closeDevtoolsForAppsJS(prevState.Apps)
		vtName := parentProject + "/" + branch
		sm.NoteProjectRendered(sid, vtName, in.Rendered)

		// Add virtual project if it doesn't exist
		sm.AddVirtualProject(sid, vtName, wtPath, parentProject)
		if !sm.SwitchProject(sid, vtName) {
			return r.Result{}.Run(r.Notify("error", "Failed to switch to worktree")), nil
		}
		state := sm.Get(sid)
		var jsSwitch r.Result
		if sm.IsProjectRendered(sid, vtName) {
			jsSwitch = switchProjectJS(vtName, nil)
		} else {
			jsSwitch = switchProjectJS(vtName, renderMainArea(state, sid))
		}
		resp := r.Result{}.
			Add(projectsJS(state)).
			Morph(TopBarID, renderTopBar(state, sid)).
			Add(closeDevtoolsJS).
			Add(jsSwitch).
			Add(pendingTerminalsJS(state, sid)).
			Add(updateHashJS(vtName)).
			Add(projectAutolaunchJS(state, sid)).
			Add(focusSelectedAppJS(state))
		return resp, nil
	})
	// Create a new worktree from the active project's current branch and switch to it.
	registerSwitchAction(app, "worktree.create", func(_ *r.Context, in actionWorktreeCreateInput) (r.Result, error) {
		sid := inputSID(in.SID)
		branch := in.Branch
		branch = strings.TrimSpace(branch)
		if branch == "" {
			return r.Result{}.Run(r.Notify("error", "Branch name cannot be empty")), nil
		}
		if strings.ContainsAny(branch, " \t\n\r~^:?*[\\") {
			return r.Result{}.Run(r.Notify("error", "Branch name contains invalid characters")), nil
		}
		state := sm.Get(sid)
		if state == nil {
			return r.Result{}, nil
		}
		vtName, err := sm.createProjectWorktree(sid, state.ActiveProject, branch)
		if err != nil {
			return r.Result{}.Run(r.Notify("error", "Failed to create worktree: "+err.Error())), nil //nolint:nilerr // the error is shown to the user
		}
		prevState := sm.Get(sid)
		closeDevtoolsJS := closeDevtoolsForAppsJS(prevState.Apps)
		if !sm.SwitchProject(sid, vtName) {
			return r.Result{}.Run(r.Notify("error", "Worktree created but failed to switch")), nil
		}
		state = sm.Get(sid)
		var jsSwitch r.Result
		if sm.IsProjectRendered(sid, vtName) {
			jsSwitch = switchProjectJS(vtName, nil)
		} else {
			jsSwitch = switchProjectJS(vtName, renderMainArea(state, sid))
		}
		resp := r.Result{}.
			Add(projectsJS(state)).
			Morph(TopBarID, renderTopBar(state, sid)).
			Add(closeDevtoolsJS).
			Add(jsSwitch).
			Add(pendingTerminalsJS(state, sid)).
			Add(updateHashJS(vtName)).
			Add(projectAutolaunchJS(state, sid)).
			Add(focusSelectedAppJS(state))
		return resp, nil
	})

	components.RegisterTerminalRoutes(app, func(sid, terminalID string) bool {
		return sm.TerminalBelongsToSession(sid, terminalID)
	})

	// Live-switch native xterm themes when GNOME's color-scheme flips.
	var themeMu sync.Mutex
	// Frontend loads and readiness probes attach to the workspace already
	// restored by the backend. They never create another set of processes.
	app.Page("/", func(_ *r.Context) *r.Node {
		backendActionMu.Lock()
		defer backendActionMu.Unlock()
		sid := backendSessionID()
		sm.ReopenSession(sid)
		state := sm.Get(sid)

		return renderPage(state, sid)
	})

	stopThemeWatch := components.WatchGnomeTheme(func() {
		themeMu.Lock()
		defer themeMu.Unlock()
		if err := app.Broadcast(trustedResponse(`(function(){if(window.__libroRefreshTerminalThemes)window.__libroRefreshTerminalThemes();})();`)); err != nil {
			log.Printf("libro: broadcast terminal theme: %v", err)
		}
	})

	// Agents update once per start of Libro, not when the server is replaced.
	stopUpdates := func() {}
	if start == "start" {
		stopUpdates = startAgentUpdates(app)
	}
	stopGitRefresh := startProjectGitRefresh(app)
	stopAgentEvents := startAgentEvents(app)
	backendCleanupMu.Lock()
	backendCleanup = func() { stopUpdates(); stopGitRefresh(); stopAgentEvents(); stopThemeWatch() }
	backendCleanupMu.Unlock()
	defer stopBackend()
	// Terminals that kept running while the server was replaced are adopted.
	backendActionMu.Lock()
	stopOrphanTerminals(backendSessionID())
	resumeBackendTerminals(backendSessionID())
	backendActionMu.Unlock()
	go terminals.watchEvents(func() {
		log.Printf("libro: the holder ended; quitting")
		stopBackend()
		sm.flushLayout()
		CloseDB()
		os.Exit(1)
	})
	mux := http.NewServeMux()
	mux.Handle("/_libro/control/", http.StripPrefix("/_libro/control", backendControlHandler(app, token, backendSessionID())))
	mux.Handle("/_libro/holder", holderCommandHandler(token))
	mux.Handle("/", fromHolder(token, loopbackHostOnly(frameGuard(phoneRedirect(app.Handler())))))
	if err := terminals.call("ready", listener.Addr().String(), nil); err != nil {
		return err
	}
	// Panel pages for the phone never reach Libro's own routes.
	return http.Serve(listener, phoneWebHosts(fromHolder(token, http.HandlerFunc(servePhoneWeb)), mux))
}

// holderCommandHandler ends this server when the holder asks: detach for a
// newer server, which keeps the terminals, or shutdown, which stops them.
func holderCommandHandler(token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !authorized(req, token) || req.Method != http.MethodPost {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		action, err := decodeHolderArgs[string](req)
		switch {
		case err == nil && action == "detach":
			// Stop new actions and wait for every running action (including unlocked
			// Git/archive/file work) before flushing state and exiting.
			drainActions()
			backendActionMu.Lock()
			repoActionsMu.Lock()
			stopBackend()
			// Events not yet delivered stay with the holder for the next server.
			if terminals, ok := tm.(*holderTerminals); ok {
				terminals.dispatchMu.Lock()
			}
			sm.flushLayout()
			closeNavigationServers()
		case err == nil && action == "shutdown":
			CleanupRuntime()
		default:
			http.Error(w, "unknown command", http.StatusBadRequest)
			return
		}
		CloseDB()
		w.WriteHeader(http.StatusNoContent)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		os.Exit(0)
	})
}

// ensureScheme adds http:// for local URLs and https:// for everything else.
func ensureScheme(u string) string {
	lower := strings.ToLower(u)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "file://") {
		return u
	}
	if strings.HasPrefix(u, "localhost") || strings.HasPrefix(u, "127.0.0.1") || strings.HasPrefix(u, "0.0.0.0") ||
		strings.HasPrefix(u, "[::1]") || strings.HasPrefix(u, "[::0]") || strings.HasPrefix(u, "[::]") {
		return "http://" + u
	}
	return "https://" + u
}

func inputSID(sid string) string {
	sm.backendMu.Lock()
	backendSID := sm.backendSID
	sm.backendMu.Unlock()
	if backendSID != "" {
		return backendSID
	}
	if sid != "" {
		return sid
	}
	return "default"
}
func inputField[T any](value *T) (T, bool) {
	if value != nil {
		return *value, true
	}
	var zero T
	return zero, false
}

// restoreWorktreeProject resolves complete names; both project and branch names
// may contain slashes, so splitting on a slash loses part of the parent name.
func restoreWorktreeProject(manager *StateManager, sid, name string) {
	state := manager.Get(sid)
	for _, project := range state.Projects {
		if project.Name == name {
			return
		}
	}
	for _, project := range state.Projects {
		if project.Virtual || !strings.HasPrefix(name, project.Name+"/") {
			continue
		}
		worktrees, err := GitListWorktrees(project.Path)
		if err != nil {
			continue
		}
		for _, worktree := range worktrees {
			if !worktree.IsBare && !agentWorktree(worktree.Path) && project.Name+"/"+worktree.Branch == name {
				manager.AddVirtualProject(sid, name, worktree.Path, project.Name)
				return
			}
		}
	}
}

// discardAgentThread removes a thread without a project from the list for good
// and returns what the desktop shows instead.
func discardAgentThread(sid, id string) (r.Result, error) {
	if thread := sm.Get(sid).thread(id); thread == nil || thread.Project != "" {
		return r.Result{}, errors.New("thread not found")
	}
	js, err := closeWorkspace(sid, id)
	if err != nil {
		return js, err
	}
	// With no other open thread to land on, the first project takes over.
	active := sm.Get(sid).ActiveProject == id
	if projects := sm.Get(sid).Projects; active && len(projects) > 0 {
		js = r.Merge(js, switchToProjectName(sid, projects[0].Name))
	}
	if err := sm.DiscardThread(sid, id); err != nil {
		return js, err
	}
	js = r.Merge(js, r.Result{}.Run(r.Remove(projectMainID(id))), projectsJS(sm.Get(sid)))
	// Without any project left, the empty workspace takes the thread's place.
	if state := sm.Get(sid); active && state.ActiveProject == "" {
		js = r.Merge(js, switchProjectJS("", renderMainArea(state, sid)), r.Result{}.Morph(TopBarID, renderTopBar(state, sid)))
	}
	if active {
		js = r.Merge(js, trustedResponse("if(window.libroWorkspace)libroWorkspace.threadRemoved();"))
	}
	return js, nil
}

// closeWorkspace closes every panel and terminal in the named workspace (active by default).
func closeWorkspace(sid, name string) (r.Result, error) {
	// A worktree thread not opened since the start has no project yet.
	restoreWorktreeProject(sm, sid, name)
	state := sm.Get(sid)
	if name == "" {
		name = state.ActiveProject
	}
	viewing := state.ActiveProject
	target := ""
	if name == viewing {
		target = state.adjacentProjectThread()
	}
	// Shared panels outlive the thread, so they move out before its panels stop.
	moved := r.Result{}
	home := state.projectScope(name)
	if home == name {
		home = state.parentProjectScope(name)
	}
	if home != "" && home != name && workspaceSharesApp(sid, name, home) {
		// Through the thread, because shared panels cannot move into the active workspace.
		moved = r.Merge(switchToProjectName(sid, name), switchToProjectName(sid, home))
	}
	active := name == sm.Get(sid).ActiveProject
	apps, err := sm.CloseProject(sid, name)
	if err != nil {
		return moved, err
	}
	for _, a := range apps {
		if a.Type == AppTypeTerminal {
			tm.Stop(a.ID)
		}
	}
	state = sm.Get(sid)
	resp := r.Result{}.Add(closeDevtoolsForAppsJS(apps))
	if active {
		resp = resp.Add(trustedResponse(parkFloatingPopupsJS())).
			Morph(projectMainID(state.ActiveProject), renderMainArea(state, sid)).
			Morph(TopBarID, renderTopBar(state, sid))
	} else {
		for _, a := range apps {
			resp = resp.Add(removeAppJS(a.ID))
		}
	}
	response := r.Merge(moved, resp.Add(projectsJS(state)))
	if target != "" {
		response = r.Merge(response, switchToProjectName(sid, target))
	} else if name != viewing && state.ActiveProject != viewing {
		// Keep the user on the workspace they were viewing.
		response = r.Merge(response, switchToProjectName(sid, viewing))
	}
	return response, nil
}

func workspaceSharesApp(sid, name, target string) bool {
	state := sm.Get(sid)
	for _, workspace := range sm.GetAllRunningApps(sid) {
		if workspace.Name == name && slices.ContainsFunc(workspace.Apps, func(app Application) bool { return state.sharesApp(app, name, target) }) {
			return true
		}
	}
	return false
}

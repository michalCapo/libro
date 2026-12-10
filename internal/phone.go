package libro

import (
	"cmp"
	"embed"
	"errors"
	"log"
	"net/http"
	"os/exec"
	"slices"
	"strings"

	r "github.com/michalCapo/g-sui/ui"
)

// The phone page shows the desktop's threads without changing what the desktop
// window shows: it only reads the workspace state and attaches to running terminals.
//
//go:embed phone.js phone.css
var phoneAssets embed.FS

const phonePath = "/m"

type phonePanel struct {
	ID       string `json:"id"`
	Terminal string `json:"terminal,omitempty"` // set while the terminal runs
	Name     string `json:"name"`
	Kind     string `json:"kind"` // agent, tool, terminal, browser or other
	Status   string `json:"status,omitempty"`
	URL      string `json:"url,omitempty"`   // the page a Browser panel shows on the desktop
	Local    bool   `json:"local,omitempty"` // the phone shows it through Libro
}

type phoneThread struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Project string `json:"project,omitempty"`
	Branch  string `json:"branch,omitempty"`
	Kind    string `json:"kind,omitempty"` // base, worktree or thread, as the desktop's cards
	// Actions are what the desktop's thread menu offers for it: close, merge and discard.
	Actions []string     `json:"actions,omitempty"`
	Panels  []phonePanel `json:"panels"`
}

// phoneProject is a project the new thread picker offers, as the desktop's picker does.
type phoneProject struct {
	Name   string `json:"name"`
	Label  string `json:"label"`
	Git    bool   `json:"git,omitempty"`
	Branch string `json:"branch,omitempty"`
	Recent bool   `json:"recent,omitempty"`
}

type phoneThreadInput struct {
	SID     string `json:"sid"`
	Project string `json:"project"`
	Folder  bool   `json:"folder"`
}

func registerPhone(app *r.App) {
	script, _ := phoneAssets.ReadFile("phone.js")
	css, _ := phoneAssets.ReadFile("phone.css")
	app.Widget("phone", "function(el, props){"+terminalFrameSetupJS()+string(script)+"}")
	app.Page(phonePath, func(_ *r.Context) *r.Node {
		backendActionMu.Lock()
		defer backendActionMu.Unlock()
		sid := backendSessionID()
		return r.Div("").Render(
			r.Widget("phone", map[string]any{"sid": sid, "css": string(css), "threads": phoneThreads(sm.Get(sid)), "projects": phoneProjects(sm.Get(sid))}, "ph-root").ID("libro-phone"),
			r.Div("hidden").ID(ActionEffectsID).Attr("aria-hidden", "true"),
		)
	})
	registerWorkspaceAction(app, "phone.list", func(_ *r.Context, _ sessionInput) (r.Result, error) {
		// Branches change in terminals too; the refresh reads them in the background, as for the desktop sidebar.
		requestProjectGitRefresh()
		state := sm.Get(backendSessionID())
		return clientScript("if(window.libroPhone)libroPhone.update(props[0],props[1]);", phoneThreads(state), phoneProjects(state)), nil
	})
	registerWorkspaceAction(app, "phone.thread.create", func(_ *r.Context, in phoneThreadInput) (r.Result, error) {
		sid := backendSessionID()
		workspace, desktop, err := phoneNewThread(sid, in.Project, in.Folder)
		if err != nil {
			return clientScript("if(window.libroPhone)libroPhone.failed(props[0]);", err.Error()), nil //nolint:nilerr // the error is shown on the phone
		}
		state := sm.Get(sid)
		// The desktop lists the new thread and holds its panel, but stays where it is.
		if err := app.Broadcast(r.Merge(desktop, projectsJS(state))); err != nil {
			log.Printf("libro: phone thread update: %v", err)
		}
		return clientScript("if(window.libroPhone)libroPhone.created(props[0],props[1],props[2]);", phoneThreads(state), phoneProjects(state), workspace), nil
	})
	// A Browser panel's local page opens on the phone through Libro (see phone_web.go).
	registerWorkspaceAction(app, "phone.web.open", func(_ *r.Context, in phoneWebInput) (r.Result, error) {
		return clientScript("if(window.libroPhone)libroPhone.web(props[0],props[1]);", in.Request, phoneWebOpen(in.Panel)), nil
	})
	// Close, discard and merge do what the desktop's thread menu does; the desktop stays on its workspace.
	registerWorkspaceAction(app, "phone.thread.close", func(_ *r.Context, in actionProjectCloseInput) (r.Result, error) {
		if in.Name == "" {
			return phoneFinished(app, r.Result{}, errors.New("this thread cannot be closed"), "", "", nil), nil
		}
		desktop, err := closeWorkspace(backendSessionID(), in.Name)
		return phoneFinished(app, desktop, err, "", "Thread closed", nil), nil
	})
	registerWorkspaceAction(app, "phone.thread.discard", func(_ *r.Context, in actionThreadDiscardInput) (r.Result, error) {
		desktop, err := discardAgentThread(backendSessionID(), in.ID)
		return phoneFinished(app, desktop, err, "", "Thread discarded", nil), nil
	})
	registerWorkspaceAction(app, "phone.thread.finish.preview", func(_ *r.Context, in actionThreadFinishPreviewInput) (r.Result, error) {
		return clientScript("if(window.libroPhone)libroPhone.preview(props[0],props[1]);", in.Request, finishPreviewReply(backendSessionID(), in.Name, in.Base)), nil
	})
	registerSerialAction(app, "phone.thread.finish", &worktreeFinishMu, func(_ *r.Context, in actionThreadFinishInput) (r.Result, error) {
		sid := backendSessionID()
		if !slices.Contains([]string{"merge", "discard", "cleanup"}, in.Method) {
			return phoneFinished(app, r.Result{}, errors.New("unknown action"), "", "", nil), nil
		}
		info, err := inspectThreadUnlocked(sid, in.Name, in.Base)
		var desktop r.Result
		var agentMerge map[string]string
		warning, conflict := "", false
		if err == nil {
			desktop, warning, _, conflict, err = finishThreadMode(sid, info, in.Method, in.SourceHead, in.TargetHead, "", "", false, true)
		}
		// A failed merge is offered to the thread's agent, as on the desktop.
		if conflict {
			agentMerge = mergeAgentRequest(sid, info, in.Method)
		}
		done := "Thread removed"
		if info.Checkout {
			done = "Changes discarded and thread closed"
		}
		return phoneFinished(app, desktop, err, warning, done, agentMerge), nil
	})
}

// phoneFinished sends the desktop its changes and gives the phone the thread
// lists and the outcome: an error, with the agent's fix for a failed merge, a warning or what was done.
func phoneFinished(app *r.App, desktop r.Result, err error, warning, done string, agentMerge map[string]string) r.Result {
	if err := app.Broadcast(desktop); err != nil {
		log.Printf("libro: phone thread update: %v", err)
	}
	reply := map[string]any{"message": cmp.Or(warning, done)}
	if err != nil {
		reply = map[string]any{"error": err.Error(), "agentMerge": agentMerge}
	}
	state := sm.Get(backendSessionID())
	return clientScript("if(window.libroPhone)libroPhone.finished(props[0],props[1],props[2]);", phoneThreads(state), phoneProjects(state), reply)
}

// phoneNewThread makes a thread as the desktop's new thread picker does, an own
// worktree, the project folder or a thread without a folder, and starts an agent
// in it. Unlike the desktop, it does not switch the desktop to the thread.
func phoneNewThread(sid, projectID string, folder bool) (string, r.Result, error) {
	state := sm.Get(sid)
	if folder && projectID != "" {
		if !slices.ContainsFunc(state.Projects, func(p Project) bool { return p.Name == projectID && !p.Virtual }) {
			return "", r.Result{}, noticeError("Project not found")
		}
		// A project folder with an agent opens it, whichever agent it is.
		sm.mu.Lock()
		agent := primaryAgentID(state.workspaceApps(projectID)) != ""
		if agent {
			delete(state.closedWorkspaces, projectID)
		}
		sm.mu.Unlock()
		if agent {
			return projectID, r.Result{}, nil
		}
	}
	plugin := phoneAgent()
	if plugin == nil {
		return "", r.Result{}, noticeError("Enable an agent in the desktop app's settings first.")
	}
	command := agentCommand(*plugin)
	if _, err := exec.LookPath(extractBaseCmd(command)); err != nil {
		return "", r.Result{}, noticeError(plugin.Name + " is not installed.")
	}
	workspace := projectID
	if !folder || projectID == "" {
		var err error
		if workspace, err = newThreadWorkspace(sid, projectID, "New thread", plugin.ID); err != nil {
			return "", r.Result{}, err
		}
	}
	desktop, err := startWorkspaceAgent(sid, workspace, *plugin, command)
	return workspace, desktop, err
}

// phoneAgent is the agent new threads start with: the default one, otherwise the first enabled agent.
func phoneAgent() *Plugin {
	agents := slices.DeleteFunc(plugins(), func(plugin Plugin) bool {
		return plugin.Disabled || plugin.Removed || plugin.Dock != "center" || plugin.Type != AppTypeTerminal
	})
	if len(agents) == 0 {
		return nil
	}
	id := defaultThreadAgent()
	index := max(0, slices.IndexFunc(agents, func(plugin Plugin) bool { return plugin.ID == id }))
	return &agents[index]
}

// startWorkspaceAgent starts an agent in a workspace without switching the
// desktop to it, and returns what the desktop shows of the new panel. A
// workspace that has an agent keeps it.
func startWorkspaceAgent(sid, workspace string, plugin Plugin, command string) (r.Result, error) {
	state := sm.Get(sid)
	_, path := threadProjectContext(state, workspace)
	if path == "" {
		path = generalDir()
	}
	width := DBDefaultPanelWidth()
	id := sm.NextAppID()
	panel := Application{ID: id, TerminalID: id, Type: AppTypeTerminal, PluginID: plugin.ID, Dock: "center", Command: withProjectDir(command, path), Name: plugin.Name, Width: width, Writable: true}
	sm.mu.Lock()
	apps := &state.Apps
	if workspace != state.ActiveProject {
		if state.snapshots == nil {
			state.snapshots = map[string]*projectSnapshot{}
		}
		if state.snapshots[workspace] == nil {
			state.snapshots[workspace] = &projectSnapshot{}
		}
		apps = &state.snapshots[workspace].Apps
	}
	delete(state.closedWorkspaces, workspace)
	if primaryAgentID(*apps) != "" {
		sm.mu.Unlock()
		return r.Result{}, nil
	}
	index := len(*apps)
	*apps = append(*apps, panel)
	sm.mu.Unlock()
	sm.scheduleLayoutSave(sid)
	// A new agent in a project checkout or worktree starts a fresh conversation, as on the desktop.
	if state.thread(workspace) == nil {
		_ = clearAgentTitle(path)
	}
	hydrateApp(sid, id, false)
	panel, _, _, found := sm.workspaceApp(sid, id)
	if !found || !panel.TerminalReady {
		// A workspace left without panels is not open.
		sm.mu.Lock()
		if snapshot := state.snapshots[workspace]; snapshot != nil && len(snapshot.Apps) == 0 && workspace != state.ActiveProject {
			delete(state.snapshots, workspace)
		}
		sm.mu.Unlock()
		return r.Result{}, noticeError("Could not start " + plugin.Name + ".")
	}
	// A desktop that already shows the workspace gets the panel; one that does not renders it when it opens the workspace.
	desktop := insertAppJS(renderAppFrame(panel, index, false, sid), false, workspace)
	// The first panel of the desktop's open workspace is its selected one.
	if workspace == state.ActiveProject && index == 0 {
		desktop = desktop.Add(navigateJS(state, sid))
	}
	return desktop, nil
}

// phoneProjects lists the projects for the new thread picker. As on the
// desktop, recent ones are open or hold an open thread, and the desktop's
// current project leads.
func phoneProjects(state *AppState) []phoneProject {
	sm.mu.RLock()
	open := workspacesWithPanels(state)
	open = append(open, state.ActiveProject)
	projects := slices.DeleteFunc(slices.Clone(state.Projects), func(p Project) bool { return p.Virtual })
	sm.mu.RUnlock()
	current := state.parentProjectScope(state.ActiveProject)
	recent := map[string]bool{}
	for _, workspace := range open {
		recent[state.parentProjectScope(workspace)] = true
	}
	items := []phoneProject{}
	for _, p := range projects {
		item := phoneProject{Name: p.Name, Label: p.displayName(), Git: p.IsGitRepo && GitAvailable(), Recent: recent[p.Name]}
		if item.Git {
			item.Branch = cachedProjectGitInfo(p.Path).Current
		}
		items = append(items, item)
	}
	slices.SortStableFunc(items, func(a, b phoneProject) int {
		switch current {
		case a.Name:
			return -1
		case b.Name:
			return 1
		}
		return 0
	})
	return items
}

// phoneRedirect sends phones that open Libro's address to the phone page.
// The desktop page shares one workspace state with the desktop window.
func phoneRedirect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodGet && req.URL.Path == "/" && strings.Contains(req.UserAgent(), "Mobile") {
			http.Redirect(w, req, phonePath, http.StatusFound)
			return
		}
		next.ServeHTTP(w, req)
	})
}

// phoneOpenWorkspaces lists open workspaces with panels: the general one,
// projects, then threads, in the order the desktop keeps them. The caller holds sm.mu.
func phoneOpenWorkspaces(state *AppState) []string {
	var open []string
	add := func(id string) {
		if len(state.workspaceApps(id)) > 0 && !state.closedWorkspaces[id] {
			open = append(open, id)
		}
	}
	add("") // agents started outside a project run in ~/general
	for _, project := range state.Projects {
		add(project.Name)
	}
	for _, thread := range state.Threads {
		add(thread.ID)
	}
	return open
}

// phoneThreads lists the open workspaces and their panels.
func phoneThreads(state *AppState) []phoneThread {
	type workspace struct {
		id   string
		apps []Application
	}
	var open []workspace
	sm.mu.RLock()
	for _, id := range phoneOpenWorkspaces(state) {
		open = append(open, workspace{id, append([]Application(nil), state.workspaceApps(id)...)})
	}
	sm.mu.RUnlock()

	running := tm.Statuses()
	threads := []phoneThread{}
	for _, ws := range open {
		item := phoneThread{ID: ws.id, Panels: []phonePanel{}}
		phoneThreadLabel(state, &item, ws.apps)
		for _, app := range ws.apps {
			panel := phonePanel{ID: app.ID, Name: workspaceAppName(app), Kind: "other"}
			if isPhoneBrowser(app) {
				panel.Kind, panel.URL, panel.Local = "browser", app.URL, phoneWebTarget(app.URL) != nil
			}
			// Managed child agents run without a saved command, so the running PTY decides.
			if app.Type == AppTypeTerminal {
				switch appDock(app) {
				case "center":
					panel.Kind = "agent"
				case "bottom":
					panel.Kind = "terminal"
				default:
					panel.Kind = "tool"
				}
				terminal := app.TerminalID
				if terminal == "" {
					terminal = app.ID
				}
				if status, live := running[terminal]; live {
					panel.Terminal = terminal
					panel.Status = status
				}
			}
			item.Panels = append(item.Panels, panel)
		}
		threads = append(threads, item)
	}
	return threads
}

// phoneThreadLabel sets the thread's description, or its name, and the project,
// branch and kind its card shows, as the desktop sidebar does. A card without a
// description goes by its branch.
// apps is a copy of the workspace's panels, which terminal goroutines may change.
func phoneThreadLabel(state *AppState, item *phoneThread, apps []Application) {
	if item.ID == "" {
		item.Title = "General"
		return
	}
	item.Actions = []string{"close"}
	if thread := state.thread(item.ID); thread != nil {
		item.Title, item.Project, item.Kind = thread.Name, cmp.Or(thread.Project, "general"), "thread"
		// Child threads belong to a project and leave with it.
		if thread.Project == "" {
			item.Actions = append(item.Actions, "discard")
		}
		for _, project := range state.Projects {
			if project.Name == thread.Project && !project.Virtual {
				item.Project = project.displayName()
			}
		}
		return
	}
	for _, project := range state.Projects {
		if project.Name != item.ID {
			continue
		}
		// As workspaceTitle: an empty checkout shows no description left by an earlier agent.
		if primaryAgentID(apps) != "" || threadDescriptionSession(applicationPath(project.Path)) == handDescription {
			item.Title = worktreeTitle(project.Path)
		}
		item.Project = project.displayName()
		switch {
		case project.Virtual:
			item.Kind = "worktree"
			item.Actions = append(item.Actions, "merge", "discard")
			item.Branch = strings.TrimPrefix(project.Name, project.ParentProject+"/")
			for _, parent := range state.Projects {
				if parent.Name == project.ParentProject {
					item.Project = parent.displayName()
				}
			}
		case project.IsGitRepo && GitAvailable():
			item.Kind = "base"
			item.Branch = cachedProjectGitInfo(project.Path).Current
			// A checkout on a branch can drop its uncommitted changes; the branch stays.
			if item.Branch != "" {
				item.Actions = append(item.Actions, "discard")
			}
		}
		return
	}
	item.Title = item.ID
}

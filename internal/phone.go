package libro

import (
	"cmp"
	"embed"
	"net/http"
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
	Kind     string `json:"kind"` // agent, tool, terminal or other
	Status   string `json:"status,omitempty"`
}

type phoneThread struct {
	ID      string       `json:"id"`
	Title   string       `json:"title"`
	Project string       `json:"project,omitempty"`
	Branch  string       `json:"branch,omitempty"`
	Kind    string       `json:"kind,omitempty"` // base, worktree or thread, as the desktop's cards
	Panels  []phonePanel `json:"panels"`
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
			r.Widget("phone", map[string]any{"sid": sid, "css": string(css), "threads": phoneThreads(sm.Get(sid))}, "ph-root").ID("libro-phone"),
			r.Div("hidden").ID(ActionEffectsID).Attr("aria-hidden", "true"),
		)
	})
	registerWorkspaceAction(app, "phone.list", func(_ *r.Context, _ sessionInput) (r.Result, error) {
		// Branches change in terminals too; the refresh reads them in the background, as for the desktop sidebar.
		requestProjectGitRefresh()
		return clientScript("if(window.libroPhone)libroPhone.update(props[0]);", phoneThreads(sm.Get(backendSessionID()))), nil
	})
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

// phoneThreads lists open workspaces with panels: the general one, projects,
// then threads, in the order the desktop keeps them.
func phoneThreads(state *AppState) []phoneThread {
	type workspace struct {
		id   string
		apps []Application
	}
	var open []workspace
	sm.mu.RLock()
	add := func(id string) {
		if apps := state.workspaceApps(id); len(apps) > 0 && !state.closedWorkspaces[id] {
			open = append(open, workspace{id, append([]Application(nil), apps...)})
		}
	}
	add("") // agents started outside a project run in ~/general
	for _, project := range state.Projects {
		add(project.Name)
	}
	for _, thread := range state.Threads {
		add(thread.ID)
	}
	sm.mu.RUnlock()

	threads := []phoneThread{}
	for _, ws := range open {
		item := phoneThread{ID: ws.id, Panels: []phonePanel{}}
		phoneThreadLabel(state, &item, ws.apps)
		for _, app := range ws.apps {
			panel := phonePanel{ID: app.ID, Name: workspaceAppName(app), Kind: "other"}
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
				if tm.IsRunning(terminal) {
					panel.Terminal = terminal
					panel.Status = tm.AgentStatus(terminal)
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
	if thread := state.thread(item.ID); thread != nil {
		item.Title, item.Project, item.Kind = thread.Name, cmp.Or(thread.Project, "general"), "thread"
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
			item.Branch = strings.TrimPrefix(project.Name, project.ParentProject+"/")
			for _, parent := range state.Projects {
				if parent.Name == project.ParentProject {
					item.Project = parent.displayName()
				}
			}
		case project.IsGitRepo && GitAvailable():
			item.Kind = "base"
			item.Branch = cachedProjectGitInfo(project.Path).Current
		}
		return
	}
	item.Title = item.ID
}

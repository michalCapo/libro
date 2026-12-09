package libro

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"syscall"
	"time"

	"libro/internal/components"
)

// Application mode belongs to the project; port overrides belong to a worktree.
type applicationSettings struct {
	Mode string `json:"mode"`
	Port int    `json:"port,omitempty"`
}

func loadApplicationSettings(path string) applicationSettings {
	settings := applicationSettings{Mode: "thread"}
	dbMu.Lock()
	defer dbMu.Unlock()
	if db != nil {
		var value string
		if db.QueryRow(`SELECT value FROM settings WHERE key = ?`, "application:"+path).Scan(&value) == nil {
			_ = json.Unmarshal([]byte(value), &settings)
		}
	}
	return settings
}

func saveApplicationSettings(path string, settings applicationSettings) error {
	if settings.Mode != "shared" && settings.Mode != "thread" {
		return fmt.Errorf("choose shared or per-thread application mode")
	}
	if settings.Port < 0 || settings.Port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535, or blank for automatic")
	}
	data, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	dbMu.Lock()
	defer dbMu.Unlock()
	if db == nil {
		return fmt.Errorf("settings database is unavailable")
	}
	_, err = db.Exec(`INSERT INTO settings (key,value) VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, "application:"+path, string(data))
	return err
}

func applicationRoot(state *AppState, workspace string) string {
	project, path := threadProjectContext(state, workspace)
	for _, p := range state.Projects {
		if p.Name == project && p.Virtual {
			project = p.ParentProject
			break
		}
	}
	for _, p := range state.Projects {
		if p.Name == project {
			return p.Path
		}
	}
	return path
}

func applicationConfiguration(state *AppState, workspace string) (string, string, applicationSettings) {
	_, path := threadProjectContext(state, workspace)
	root := applicationRoot(state, workspace)
	settings := loadApplicationSettings(root)
	if settings.Mode == "shared" {
		path = root
	} else {
		settings.Port = loadApplicationSettings(path).Port
	}
	command := projectCommand(path)
	if command == "" {
		command = projectCommand(root)
	}
	return path, command, settings
}

func applicationURL(port int) string {
	if port == 0 {
		return ""
	}
	return "http://localhost:" + strconv.Itoa(port)
}

// Pending panels reserve ports within Libro, before their processes bind them.
// The OS availability check is necessarily advisory for arbitrary start commands.
func allocateApplicationPort(requested int) (int, error) {
	// Asked before sm.mu, which must never wait on the holder.
	running := tm.Statuses()
	sm.mu.RLock()
	used := map[int]bool{}
	collect := func(apps []Application) {
		for _, app := range apps {
			if _, live := running[app.ID]; app.ApplicationPort != 0 && (!app.TerminalReady || live) {
				used[app.ApplicationPort] = true
			}
		}
	}
	for _, state := range sm.states {
		collect(state.Apps)
		for _, snapshot := range state.snapshots {
			if snapshot != nil {
				collect(snapshot.Apps)
			}
		}
	}
	sm.mu.RUnlock()
	if requested != 0 && used[requested] {
		return 0, fmt.Errorf("port %d is already assigned to another application", requested)
	}
	for range 100 {
		listener, err := net.Listen("tcp", ":"+strconv.Itoa(requested))
		if requested != 0 && errors.Is(err, syscall.EADDRINUSE) {
			if err := killApplicationPort(requested); err != nil {
				return 0, fmt.Errorf("free application port %d: %w", requested, err)
			}
			// Killing a process is asynchronous; wait for its sockets to close.
			deadline := time.Now().Add(2 * time.Second)
			for errors.Is(err, syscall.EADDRINUSE) && time.Now().Before(deadline) {
				listener, err = net.Listen("tcp", ":"+strconv.Itoa(requested))
				if errors.Is(err, syscall.EADDRINUSE) {
					time.Sleep(time.Millisecond)
				}
			}
		}
		if err != nil {
			return 0, fmt.Errorf("application port unavailable: %w", err)
		}
		port := listener.Addr().(*net.TCPAddr).Port
		_ = listener.Close()
		if !used[port] {
			return port, nil
		}
	}
	return 0, fmt.Errorf("could not allocate an application port")
}

// applicationLiveURL uses running from tm.Statuses, asked once for a whole list.
func applicationLiveURL(state *AppState, path string, running map[string]string) string {
	find := func(apps []Application) string {
		for _, panel := range apps {
			if _, live := running[panel.ID]; panel.PluginID == "project-command" && panel.ApplicationPath == path && (!panel.TerminalReady || live) {
				return applicationURL(panel.ApplicationPort)
			}
		}
		return ""
	}
	if url := find(state.Apps); url != "" {
		return url
	}
	for _, snapshot := range state.snapshots {
		if snapshot != nil {
			if url := find(snapshot.Apps); url != "" {
				return url
			}
		}
	}
	return ""
}

func applicationBrowserURLs(state *AppState) []string {
	path, _, settings := applicationConfiguration(state, state.ActiveProject)
	urls := []string{}
	assigned := applicationURL(settings.Port)
	running := tm.Statuses()
	collect := func(workspace string, apps []Application) {
		for _, panel := range apps {
			_, live := running[panel.ID]
			if panel.PluginID == "project-command" {
				if panel.ApplicationPath != path || panel.TerminalReady && !live {
					continue
				}
				assigned = applicationURL(panel.ApplicationPort)
			} else {
				// Agent output quotes old addresses and redraws text, so only application terminals count.
				if panel.Type != AppTypeTerminal || isAgentApp(panel) || !live {
					continue
				}
				if workspace != state.ActiveProject && (!isSharedProjectApp(panel) || state.projectScope(workspace) != state.projectScope(state.ActiveProject)) {
					continue
				}
			}
			for _, address := range tm.LocalURLs(panel.ID) {
				if !slices.Contains(urls, address) {
					urls = append(urls, address)
				}
			}
		}
	}
	collect(state.ActiveProject, state.Apps)
	for workspace, snapshot := range state.snapshots {
		if snapshot != nil {
			collect(workspace, snapshot.Apps)
		}
	}
	// Prefer the application's advertised path over a second entry for its root.
	if assigned != "" && !slices.ContainsFunc(urls, func(address string) bool {
		parsed, err := url.Parse(address)
		return err == nil && parsed.Scheme+"://"+parsed.Host == assigned
	}) {
		urls = append([]string{assigned}, urls...)
	}
	return urls
}

// Worktree threads have no thread record, so agent titles are kept by path.
// An empty title removes the entry.
func worktreeTitle(path string) string {
	dbMu.Lock()
	var title string
	if db != nil {
		_ = db.QueryRow(`SELECT value FROM settings WHERE key = ?`, "thread-title:"+applicationPath(path)).Scan(&title)
	}
	dbMu.Unlock()
	// Text the user typed is never a saved session ID, whatever it looks like.
	if recovered := components.RecoverCodexTitle(title, agentEnvironment()["CODEX_HOME"]); recovered != title && threadDescriptionSession(applicationPath(path)) != handDescription {
		title = recovered
		_ = saveWorktreeTitle(path, title)
	}
	return title
}

// An agent's description outranks the titles its CLI generates. This entry names
// the session that wrote it, so a new conversation gets its own title again.
// Threads are keyed by ID, checkouts and worktrees by path.
// handDescription replaces the session when the user typed the text. It stays
// until they change it, whatever the agents do.
const handDescription = "hand"

func threadDescriptionKey(id string) string {
	return "thread-description:" + id
}

func saveThreadDescriptionSession(id, session string) error {
	dbMu.Lock()
	defer dbMu.Unlock()
	if db == nil {
		return fmt.Errorf("settings database is unavailable")
	}
	if session == "" {
		_, err := db.Exec(`DELETE FROM settings WHERE key = ?`, threadDescriptionKey(id))
		return err
	}
	_, err := db.Exec(`INSERT INTO settings (key,value) VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, threadDescriptionKey(id), session)
	return err
}

func threadDescriptionSession(id string) string {
	dbMu.Lock()
	defer dbMu.Unlock()
	var session string
	if db != nil {
		_ = db.QueryRow(`SELECT value FROM settings WHERE key = ?`, threadDescriptionKey(id)).Scan(&session)
	}
	return session
}

// clearAgentTitle drops a checkout's description and task for a new
// conversation. Text the user typed stays.
func clearAgentTitle(path string) error {
	removeThreadTask(applicationPath(path))
	if threadDescriptionSession(applicationPath(path)) == handDescription {
		return nil
	}
	return saveWorktreeTitle(path, "")
}

func saveWorktreeTitle(path, title string) error {
	dbMu.Lock()
	defer dbMu.Unlock()
	if db == nil {
		return fmt.Errorf("settings database is unavailable")
	}
	key := "thread-title:" + applicationPath(path)
	// Any other title ends a description the agent wrote.
	if _, err := db.Exec(`DELETE FROM settings WHERE key = ?`, threadDescriptionKey(applicationPath(path))); err != nil {
		return err
	}
	if title == "" {
		_, err := db.Exec(`DELETE FROM settings WHERE key = ?`, key)
		return err
	}
	_, err := db.Exec(`INSERT INTO settings (key,value) VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, title)
	return err
}

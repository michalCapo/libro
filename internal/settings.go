package libro

import (
	"encoding/json"
	"fmt"
	r "github.com/michalCapo/g-sui/ui"
	"regexp"
	"slices"
	"sort"
	"strings"
)

var environmentNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type environmentInput struct {
	Name         string `json:"name"`
	Value        string `json:"value"`
	OriginalName string `json:"originalName"`
}

func agentEnvironment() map[string]string {
	result := map[string]string{}
	dbMu.Lock()
	defer dbMu.Unlock()
	if db == nil {
		return result
	}
	var raw string
	if db.QueryRow(`SELECT value FROM settings WHERE key = 'agent_environment'`).Scan(&raw) == nil {
		_ = json.Unmarshal([]byte(raw), &result)
	}
	return result
}

func agentEnvironmentNames() []string {
	environment := agentEnvironment()
	names := make([]string, 0, len(environment))
	for name := range environment {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func agentEnvironmentList() []string {
	environment := agentEnvironment()
	result := make([]string, 0, len(environment))
	for name, value := range environment {
		result = append(result, name+"="+value)
	}
	sort.Strings(result)
	// Libro updates agents itself, so Claude's own update notice is redundant; user values still win.
	if enabled := agentAutoUpdate(); enabled != nil && *enabled {
		result = append([]string{"DISABLE_AUTOUPDATER=1"}, result...)
	}
	return result
}

func setAgentEnvironment(inputs []environmentInput) error {
	existing := agentEnvironment()
	next := make(map[string]string, len(inputs))
	for _, input := range inputs {
		name := strings.TrimSpace(input.Name)
		if !environmentNamePattern.MatchString(name) {
			return fmt.Errorf("invalid environment variable name: %s", name)
		}
		if _, duplicate := next[name]; duplicate {
			return fmt.Errorf("duplicate environment variable: %s", name)
		}
		value := input.Value
		if value == "" && input.OriginalName != "" && name == input.OriginalName {
			value = existing[input.OriginalName]
		}
		if value == "" || strings.ContainsRune(value, 0) {
			return fmt.Errorf("enter a value for %s", name)
		}
		next[name] = value
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	dbMu.Lock()
	defer dbMu.Unlock()
	if db == nil {
		return fmt.Errorf("settings database is unavailable")
	}
	_, err = db.Exec(`INSERT INTO settings (key,value) VALUES ('agent_environment',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(raw))
	return err
}

func defaultPanelWidths() []Width {
	return []Width{WidthXS, WidthSM, WidthMD, WidthLG, WidthXL, Width2XL, WidthFull}
}

func validDefaultPanelWidth(width Width) bool {
	return slices.Contains(defaultPanelWidths(), width)
}

func DBDefaultPanelWidth() Width {
	return dbPanelWidth("default_panel_width", WidthMD)
}

func dbPanelWidth(key string, fallback Width) Width {
	dbMu.Lock()
	defer dbMu.Unlock()
	if db == nil {
		return fallback
	}
	var value string
	if err := db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&value); err != nil || !validDefaultPanelWidth(Width(value)) {
		return fallback
	}
	return Width(value)
}

func DBSetDefaultPanelWidth(width Width) error {
	return dbSetPanelWidth("default_panel_width", width)
}

func browserPageToolsAutoExecute() bool {
	dbMu.Lock()
	defer dbMu.Unlock()
	if db == nil {
		return false
	}
	var value string
	if err := db.QueryRow(`SELECT value FROM settings WHERE key = 'browser_page_tools_autoexecute'`).Scan(&value); err != nil {
		return false
	}
	return value == "1" || strings.EqualFold(value, "true")
}

func setBrowserPageToolsAutoExecute(enabled bool) error {
	dbMu.Lock()
	defer dbMu.Unlock()
	if db == nil {
		return fmt.Errorf("settings database is unavailable")
	}
	value := "0"
	if enabled {
		value = "1"
	}
	_, err := db.Exec(`INSERT INTO settings (key,value) VALUES ('browser_page_tools_autoexecute',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, value)
	return err
}

func dbSetPanelWidth(key string, width Width) error {
	if !validDefaultPanelWidth(width) {
		return fmt.Errorf("invalid default panel width: %s", width)
	}
	dbMu.Lock()
	defer dbMu.Unlock()
	if db == nil {
		return fmt.Errorf("settings database is unavailable")
	}
	_, err := db.Exec(`INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, string(width))
	return err
}

// Agent command overrides are global and apply only to new sessions.
func agentCommand(plugin Plugin) string {
	dbMu.Lock()
	defer dbMu.Unlock()
	if db != nil && plugin.Dock == "center" {
		var command string
		if err := db.QueryRow(`SELECT value FROM settings WHERE key = ?`, "agent_command."+plugin.ID).Scan(&command); err == nil && strings.TrimSpace(command) != "" {
			return command
		}
	}
	return plugin.Command
}

func saveAgentSettings(commands map[string]string, disabled map[string]bool, custom []Plugin, names map[string]string, removed map[string]bool, order []string) error {
	defer invalidatePlugins()
	agents := map[string]bool{}
	for _, plugin := range plugins() {
		if plugin.Dock == "center" && plugin.Type == AppTypeTerminal {
			agents[plugin.ID] = true
			if removed[plugin.ID] && plugin.Custom {
				found := false
				for _, entry := range custom {
					if entry.ID == plugin.ID {
						found = true
					}
				}
				if !found {
					custom = append(custom, plugin)
				}
			}
		}
	}
	for _, plugin := range custom {
		if !strings.HasPrefix(plugin.ID, "custom-") || !pluginIDPattern.MatchString(plugin.ID) || strings.TrimSpace(plugin.Name) == "" || plugin.Type != AppTypeTerminal || plugin.Dock != "center" || !plugin.Custom {
			return fmt.Errorf("invalid custom agent")
		}
		agents[plugin.ID] = true
	}
	for id, drop := range removed {
		if drop && (!agents[id] || (disabled != nil && !disabled[id])) {
			return fmt.Errorf("only disabled agents can be removed")
		}
	}
	for id, name := range names {
		if !agents[id] || strings.TrimSpace(name) == "" || strings.ContainsRune(name, 0) {
			return fmt.Errorf("enter a valid agent name")
		}
	}
	for id := range disabled {
		if !agents[id] {
			return fmt.Errorf("unknown agent")
		}
	}
	for id, command := range commands {
		if !agents[id] {
			return fmt.Errorf("unknown agent")
		}
		if strings.TrimSpace(command) == "" || strings.ContainsRune(command, 0) {
			return fmt.Errorf("enter a CLI command")
		}
	}
	seen := map[string]bool{}
	for _, id := range order {
		if !agents[id] || removed[id] || seen[id] {
			return fmt.Errorf("invalid agent order")
		}
		seen[id] = true
	}
	dbMu.Lock()
	defer dbMu.Unlock()
	if db == nil {
		return fmt.Errorf("settings database is unavailable")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for id, command := range commands {
		if _, err := tx.Exec(`INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, "agent_command."+id, strings.TrimSpace(command)); err != nil {
			return err
		}
	}
	if disabled != nil {
		raw, err := json.Marshal(disabled)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO settings (key,value) VALUES ('disabled_agents',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(raw)); err != nil {
			return err
		}
	}
	if custom != nil {
		raw, err := json.Marshal(custom)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO settings (key,value) VALUES ('custom_agents',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(raw)); err != nil {
			return err
		}
	}
	if names != nil {
		raw, err := json.Marshal(names)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO settings (key,value) VALUES ('agent_names',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(raw)); err != nil {
			return err
		}
	}
	if removed != nil {
		raw, err := json.Marshal(removed)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO settings (key,value) VALUES ('removed_agents',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(raw)); err != nil {
			return err
		}
		for id, drop := range removed {
			if drop {
				if _, err := tx.Exec(`DELETE FROM settings WHERE key = ?`, "agent_command."+id); err != nil {
					return err
				}
			}
		}
	}
	if order != nil {
		raw, err := json.Marshal(order)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO settings (key,value) VALUES ('agent_order',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(raw)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func defaultThreadAgent() string {
	dbMu.Lock()
	defer dbMu.Unlock()
	var id string
	if db != nil {
		_ = db.QueryRow(`SELECT value FROM settings WHERE key = 'default_thread_agent'`).Scan(&id)
	}
	return id
}

func setDefaultThreadAgent(id string) error {
	if id != "" {
		valid := false
		for _, plugin := range plugins() {
			if plugin.ID == id && plugin.Dock == "center" && plugin.Type == AppTypeTerminal && !plugin.Disabled && !plugin.Removed {
				valid = true
			}
		}
		if !valid {
			return fmt.Errorf("choose an enabled agent")
		}
	}
	dbMu.Lock()
	defer dbMu.Unlock()
	if db == nil {
		return fmt.Errorf("settings database is unavailable")
	}
	_, err := db.Exec(`INSERT INTO settings (key,value) VALUES ('default_thread_agent',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, id)
	return err
}

func renderAgentCommands() *r.Node {
	return r.El("form", "").ID("agent-commands-form").OnSubmit(r.UnsafeJS("libroWorkspace.saveAllSettings()")).Render(
		r.Div("ws-settings-group").Render(
			r.Div("").ID("agent-command-rows"),
			r.Div("ws-settings-row").Render(
				r.Button("ws-launch").Attr("type", "button").OnClick(r.UnsafeJS("libroWorkspace.addCustomAgent()")).Text("Add custom agent"),
			),
		),
		r.P("ws-settings-status").Attr("role", "status"),
	)
}

func registerSettingsActions(app *r.App) {
	registerWorkspaceAction(app, "settings.agent-updates", func(_ *r.Context, in actionSettingsAgentUpdatesInput) (r.Result, error) {
		err := setAgentAutoUpdate(in.Enabled, in.Initialize)
		return clientScript("libroWorkspace.agentUpdatesSaved(props[0],props[1],props[2]);", err == nil, agentAutoUpdate(), in.Initialize), nil
	})
	registerWorkspaceAction(app, "settings.voice", func(_ *r.Context, in actionSettingsVoiceInput) (r.Result, error) {
		saved := setVoiceSettings(in.Key, in.ClearKey) == nil
		return clientScript("libroWorkspace.voiceSaved(props[0],props[1]);", saved, voiceSettingsState()), nil
	})
	registerWorkspaceAction(app, "settings.agent-environment", func(_ *r.Context, in actionSettingsAgentEnvironmentInput) (r.Result, error) {
		err := setAgentEnvironment(in.Entries)
		message := "Saved. Applies to new agent sessions."
		if err != nil {
			message = "Could not save: " + err.Error()
		}
		return clientScript("libroWorkspace.agentEnvironmentSaved(props[0],props[1],props[2]);", err == nil, message, agentEnvironmentNames()), nil
	})
	registerWorkspaceAction(app, "settings.thread-agent", func(_ *r.Context, in actionSettingsThreadAgentInput) (r.Result, error) {
		id, ok := inputField(in.Agent)
		saved := ok && setDefaultThreadAgent(id) == nil
		return clientScript("libroWorkspace.threadAgentSaved(props[0],props[1]);", saved, defaultThreadAgent()), nil
	})
	registerWorkspaceAction(app, "settings.page-tools", func(_ *r.Context, in actionSettingsPageToolsInput) (r.Result, error) {
		enabled, ok := inputField(in.Autoexecute)
		saved := ok && setBrowserPageToolsAutoExecute(enabled) == nil
		return clientScript("libroWorkspace.pageToolsSaved(props[0],props[1]);", saved, browserPageToolsAutoExecute()), nil
	})
	registerKeybindingActions(app)
	registerProjectCommandActions(app)
	registerToolSettings(app)
	registerWorkspaceAction(app, "settings.agent-command", func(_ *r.Context, in actionSettingsAgentCommandInput) (r.Result, error) {
		err := saveAgentSettings(in.Commands, in.Disabled, in.Custom, in.Names, in.Removed, in.Order)
		message := "Saved. Applies to new sessions."
		if err != nil {
			message = "Could not save: " + err.Error()
		}
		return clientScript("libroWorkspace.agentCommandSaved(props[0],props[1],props[2]);", message, plugins(), err == nil), nil
	})
	registerWorkspaceAction(app, "settings.open", func(_ *r.Context, _ sessionInput) (r.Result, error) {
		commands := map[string]string{}
		for _, plugin := range plugins() {
			if plugin.Dock == "center" && plugin.Type == AppTypeTerminal {
				commands[plugin.ID] = agentCommand(plugin)
			}
		}
		return clientScript("window.__libroPlugins=props[0];libroWorkspace.showSettings(props[1],props[2],props[3],props[4],props[5],props[6],props[7],props[8]);", plugins(), string(DBDefaultPanelWidth()), commands, toolKeybindings(), defaultThreadAgent(), browserPageToolsAutoExecute(), agentEnvironmentNames(), voiceSettingsState(), agentAutoUpdate()), nil
	})
	registerWorkspaceAction(app, "settings.width", func(_ *r.Context, in actionSettingsWidthInput) (r.Result, error) {
		if err := DBSetDefaultPanelWidth(Width(in.Width)); err != nil {
			return clientScript("libroWorkspace.settingsSaved(false);"), nil //nolint:nilerr // the failed save is shown to the user
		}
		return clientScript("libroWorkspace.settingsSaved(true);"), nil
	})
}

func renderWorkspaceSettings() *r.Node {
	options := []*r.Node{}
	for _, width := range defaultPanelWidths() {
		options = append(options, r.El("option", "").Attr("value", string(width)).Text(width.Label()))
	}
	return r.El("section", "ws-settings").ID("workspace-settings").Attr("hidden", "").Attr("aria-labelledby", "workspace-settings-title").Render(
		r.Div("ws-settings-header").Render(
			r.El("h1", "").ID("workspace-settings-title").Attr("tabindex", "-1").Text("Settings"),
		),
		r.Div("ws-settings-content").Render(
			r.El("h2", "ws-shortcut-heading").Text("Appearance"),
			r.Div("ws-settings-group").Render(
				r.Div("ws-settings-row").Render(
					r.Div("ws-settings-copy").Render(
						r.El("label", "").Attr("for", "workspace-theme").Text("Theme"),
						r.P("").ID("workspace-theme-help").Text("Auto follows your operating system."),
					),
					r.El("select", "ws-settings-select").ID("workspace-theme").Attr("aria-describedby", "workspace-theme-help").Render(
						r.El("option", "").Attr("value", "system").Text("Auto"),
						r.El("option", "").Attr("value", "light").Text("Light"),
						r.El("option", "").Attr("value", "dark").Text("Dark"),
					),
				),
			),
			r.P("ws-settings-status").ID("workspace-theme-status").Attr("role", "status"),
			r.El("h2", "ws-shortcut-heading").Text("Notifications"),
			r.Div("ws-settings-group").Render(
				r.Div("ws-settings-row").Render(
					r.Div("ws-settings-copy").Render(
						r.El("label", "").Attr("for", "notification-sound").Text("Agent done sound"),
						r.P("").ID("notification-sound-help").Text("Play a short sound whenever an agent finishes a task, in any project."),
					),
					r.El("select", "ws-settings-select").ID("notification-sound").Attr("aria-describedby", "notification-sound-help").Render(
						r.El("option", "").Attr("value", "on").Text("On"),
						r.El("option", "").Attr("value", "off").Text("Off"),
					),
				),
			),
			r.P("ws-settings-status").ID("notification-sound-status").Attr("role", "status"),
			renderVoiceSettings(),
			r.P("ws-settings-status").ID("voice-status").Attr("role", "status"),
			r.El("h2", "ws-shortcut-heading").Text("Agent updates"),
			r.Div("ws-settings-group").Render(
				r.Div("ws-settings-row").Render(
					r.Div("ws-settings-copy").Render(
						r.El("label", "").Attr("for", "agent-auto-update").Text("Automatic updates"),
						r.P("").ID("agent-auto-update-help").Text("Update agent CLIs and Pi extensions when Libro starts. Changes apply on the next launch."),
					),
					r.El("select", "ws-settings-select").ID("agent-auto-update").Attr("aria-describedby", "agent-auto-update-help").Render(
						r.El("option", "").Attr("value", "on").Text("On"),
						r.El("option", "").Attr("value", "off").Text("Off"),
					),
				),
			),
			r.P("ws-settings-status").ID("agent-auto-update-status").Attr("role", "status"),
			r.El("h2", "ws-shortcut-heading").Text("Page tools"),
			r.Div("ws-settings-group").Render(
				r.Div("ws-settings-row").Render(
					r.Div("ws-settings-copy").Render(
						r.El("label", "").Attr("for", "page-tools-autoexecute").Text("Autoexecute page tool prompts"),
						r.P("").ID("page-tools-autoexecute-help").Text("Use A to annotate an element, D to annotate an area, or P to send the whole page or draw on it, then send the prompt to the active agent. When on, it is submitted immediately."),
					),
					r.El("select", "ws-settings-select").ID("page-tools-autoexecute").Attr("aria-describedby", "page-tools-autoexecute-help").Render(
						r.El("option", "").Attr("value", "off").Text("Off — paste only"),
						r.El("option", "").Attr("value", "on").Text("On — send and run"),
					),
				),
			),
			r.P("ws-settings-status").ID("page-tools-autoexecute-status").Attr("role", "status"),
			r.El("h2", "ws-shortcut-heading").Text("Agent environment"),
			r.P("ws-settings-status").Text("Environment variables passed to new agent sessions. Saved values stay hidden in Settings."),
			r.El("form", "").ID("agent-environment-form").OnSubmit(r.UnsafeJS("libroWorkspace.saveAllSettings()")).Render(
				r.Div("ws-settings-group").Render(
					r.Div("").ID("agent-environment-rows"),
					r.Div("ws-settings-row").Render(
						r.Button("ws-launch").Attr("type", "button").OnClick(r.UnsafeJS("libroWorkspace.addAgentEnvironment()")).Text("Add variable"),
					),
				),
				r.P("ws-settings-status").Attr("role", "status"),
			),
			r.El("h2", "ws-shortcut-heading").Text("Panels"),
			r.Div("ws-settings-group").Render(
				r.Div("ws-settings-row").Render(
					r.Div("ws-settings-copy").Render(
						r.El("label", "").Attr("for", "agent-width").Text("Agent panel width"),
						r.P("").ID("agent-width-help").Text("Tool panels do not change this width. With less than 800px beside the agent panel, the agent panel fills the main area and tool panels open over it from the right."),
					),
					r.El("select", "ws-settings-select").ID("agent-width").Attr("aria-describedby", "agent-width-help").Render(
						r.El("option", "").Attr("value", "720").Text("720 px"),
						r.El("option", "").Attr("value", "840").Text("840 px"),
						r.El("option", "").Attr("value", "960").Text("960 px"),
						r.El("option", "").Attr("value", "1080").Text("1080 px"),
						r.El("option", "").Attr("value", "1200").Text("1200 px"),
					),
				),
				r.Div("ws-settings-row").Render(
					r.Div("ws-settings-copy").Render(
						r.El("label", "").Attr("for", "default-panel-width").Text("Tool panel width"),
						r.P("").ID("default-panel-width-help").Text("Default width for new tool panels, such as Files and Browser. Beside the agent panel, a tool panel never exceeds the remaining space."),
					),
					r.El("select", "ws-settings-select").ID("default-panel-width").Attr("aria-describedby", "default-panel-width-help").Render(options...),
				),
			),
			r.P("ws-settings-status").Text("Existing panels keep their current width."),
			r.P("ws-settings-status").ID("workspace-settings-status").Attr("role", "status").Attr("aria-live", "polite"),
			r.El("h2", "ws-shortcut-heading").Text("Threads"),
			r.Div("ws-settings-group").Render(
				r.Div("ws-settings-row").Render(
					r.Div("ws-settings-copy").Render(
						r.El("label", "").Attr("for", "default-thread-agent").Text("Default agent"),
						r.P("").ID("default-thread-agent-help").Text("Start this agent when opening a project or thread without an agent panel."),
					),
					r.El("select", "ws-settings-select").ID("default-thread-agent").Attr("aria-describedby", "default-thread-agent-help"),
				),
				r.Div("ws-settings-row").Render(
					r.Div("ws-settings-copy").Render(
						r.El("label", "").Attr("for", "move-working-threads").Text("Move working threads down"),
						r.P("").ID("move-working-threads-help").Text("Move threads with a working agent to the bottom of the list."),
					),
					r.El("select", "ws-settings-select").ID("move-working-threads").Attr("aria-describedby", "move-working-threads-help").Render(
						r.El("option", "").Attr("value", "on").Text("On"),
						r.El("option", "").Attr("value", "off").Text("Off"),
					),
				),
				r.Div("ws-settings-row").Render(
					r.Div("ws-settings-copy").Render(
						r.El("label", "").Attr("for", "thread-tabs").Text("Threads in the tab row"),
						r.P("").ID("thread-tabs-help").Text("Show threads as short labels before the panel tabs and fold the sidebar. Narrow windows always show them this way."),
					),
					r.El("select", "ws-settings-select").ID("thread-tabs").Attr("aria-describedby", "thread-tabs-help").Render(
						r.El("option", "").Attr("value", "off").Text("Narrow windows only"),
						r.El("option", "").Attr("value", "on").Text("Always"),
					),
				),
			),
			r.P("ws-settings-status").ID("default-thread-agent-status").Attr("role", "status"),
			r.El("h2", "ws-shortcut-heading").Text("Agent commands"),
			r.P("ws-settings-status").Text("CLI commands used to start agents in new threads. Drag the handles or use the arrows to reorder agents, then save. The first three enabled agents appear on the welcome screen. Include any flags you need. Running sessions are unchanged."),
			renderAgentCommands(),
			renderToolSettings(),
			renderToolKeybindings(),
		),
		r.Div("ws-settings-footer").Render(
			r.P("ws-settings-status").ID("settings-save-status").Attr("role", "status").Attr("aria-live", "polite"),
			r.Button("ws-launch").ID("settings-cancel").Attr("type", "button").OnClick(r.UnsafeJS("libroWorkspace.closeSettings()")).Text("Cancel"),
			r.Button("ws-launch").ID("settings-save").Attr("type", "button").OnClick(r.UnsafeJS("libroWorkspace.saveAllSettings()")).Text("Save"),
		),
	)
}

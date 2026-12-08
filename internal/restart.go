package libro

import (
	"encoding/json"
	"fmt"
	"io"
	"time"
)

const restartHelp = `Restart the Libro desktop app. After installing a new Libro build use reload instead, which keeps terminals and agents running; restart only when reload asks for it.
It restarts Libro itself, not the project application; use the application tool for that.
Every terminal and agent in Libro stops, including the caller, so finish and report your work first.
It works only while the Libro desktop window is open.
CLI: libro restart.
`

const reloadHelp = `Load a newly installed Libro build without stopping terminals, agents or project applications.
Open Libro pages reload with the new version; terminals and agents, including the caller, keep running.
A build that cannot replace the running one, for example one with changed desktop files, asks for restart.
CLI: libro reload.
`

func reloadTool() map[string]any {
	return map[string]any{"name": "reload", "description": reloadHelp, "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}}
}

// reloadCommand waits for the new server, which restores the workspace first.
func reloadCommand() (json.RawMessage, error) {
	return agentControlRequest(json.RawMessage(`{"action":"reload"}`), 3*time.Minute)
}

// RunReloadCLI replaces the running Libro server with the installed build.
func RunReloadCLI(args []string, out io.Writer) error {
	if len(args) > 0 {
		_, err := io.WriteString(out, reloadHelp)
		return err
	}
	result, err := reloadCommand()
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, string(result))
	return err
}

func restartTool() map[string]any {
	return map[string]any{"name": "restart", "description": restartHelp, "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}}
}

// RunRestartCLI restarts Libro for agents without MCP support.
func RunRestartCLI(args []string, out io.Writer) error {
	if len(args) > 0 {
		_, err := io.WriteString(out, restartHelp)
		return err
	}
	result, err := agentControlCommand(json.RawMessage(`{"action":"restart"}`))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, string(result))
	return err
}

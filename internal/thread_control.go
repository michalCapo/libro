package libro

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"libro/internal/components"

	r "github.com/michalCapo/g-sui/ui"
)

const threadHelp = `Describe your own Libro thread in the sidebar, or finish it: merge or squash it into its destination branch, close it, or discard it.
Use this tool whenever the user asks to merge, squash, finish, close or discard this thread. Do not run git merge,
git worktree remove or git branch -D yourself for that; Libro also closes the thread's panels and updates the sidebar.
CLI: libro thread '<JSON command>'; MCP: thread with the same fields.
Actions: preview (base), close, merge (base, sourceHead, targetHead), squash (base, sourceHead, targetHead, message),
discard (sourceHead), describe (description), task (file, url).
Describe sets the sidebar line for this conversation: what the work is, at most 60 characters. It replaces the title
the agent CLI generated. Only the thread's first agent can set it. QA child threads keep the name their parent chose.
Text the user typed in the sidebar stays; describe then changes nothing.
Task keeps the full email, card or issue the user linked, with its images, and it stays readable after the link
expires. It does not open by itself; the user opens it beside the agent with the Task button. Download all of it first, unchanged and not summarized: the page HTML as served when it holds the whole
content, otherwise the full text with every comment, for example from the service's API. Pass file, the absolute path of that download, and url, the link the user gave. Calling it again
replaces the task.
Close only closes the thread's panels, including this agent. Files, branch and worktree stay; the user can reopen it.
To merge or squash:
1. Commit your work first. Merge and squash need a clean thread.
2. Call preview. It returns the branch, destination base, commits and diff summary, sourceHead, targetHead and a blocker.
   Base defaults to the branch the thread was created from. Pass base only when the user names another branch.
3. If blocker is set, fix it or report it to the user. Then call merge or squash with the sourceHead and
   targetHead from the latest preview. Merge is the default when the user does not say squash.
4. The thread and this agent stay open, and the result names the destination checkout (targetPath). To push, install
   or release, work there. New commits in this thread need another merge. Preview reports mergedBase when the current
   commit is already merged into that branch.
5. Do not close or remove the thread afterwards; the user does that. End your last message with what was done and
   that the user can remove this thread.
Close or discard only when the user asks for exactly that.
To discard, do not commit. Call preview, then discard with its sourceHead. The blocker does not apply to discard.
Discard deletes the worktree, its uncommitted changes and its unmerged commits. Use it only when the user asks to
discard, delete or throw away the thread. On the project's own checkout, discard only drops uncommitted changes;
commits stay.
Close and discard stop the thread's panels, including this agent, so report what you are about to do before the
final call. If preview lists conflicts, merge leaves the destination unchanged and fails: first merge the
destination branch into this thread, resolve the conflicts, commit, then preview and merge again.
If a merge fails with conflicts and left an unfinished merge in the destination checkout, abort only that
(git merge --abort, or git reset --merge after a squash), then do the same in this thread.
`

type threadCommand struct {
	Action     string `json:"action"`
	Base       string `json:"base,omitempty"`
	SourceHead string `json:"sourceHead,omitempty"`
	TargetHead string `json:"targetHead,omitempty"`
	Message    string `json:"message,omitempty"`
	// KeepOpen is ignored. Agents started with the older tool description still send it.
	KeepOpen bool `json:"keepOpen,omitempty"`
	// Description is the sidebar line set by the describe action.
	Description string `json:"description,omitempty"`
	// File and URL are the downloaded task and the link it came from.
	File string `json:"file,omitempty"`
	URL  string `json:"url,omitempty"`
}

func threadTool() map[string]any {
	properties := map[string]any{}
	for _, key := range []string{"base", "sourceHead", "targetHead", "message", "description", "file", "url"} {
		properties[key] = map[string]any{"type": "string"}
	}
	properties["action"] = map[string]any{"type": "string", "enum": []string{"preview", "close", "merge", "squash", "discard", "describe", "task"}}
	return map[string]any{"name": "thread", "description": threadHelp, "inputSchema": map[string]any{"type": "object", "properties": properties, "required": []string{"action"}, "additionalProperties": false}}
}

// ThreadCommand always uses the caller's Libro binding, never a target path.
func ThreadCommand(command json.RawMessage) (json.RawMessage, error) {
	scope := os.Getenv("LIBRO_APPLICATION_PATH")
	if scope == "" {
		var err error
		scope, err = os.Getwd()
		if err != nil {
			return nil, err
		}
	}
	return scopedThreadCommand(command, scope)
}
func scopedThreadCommand(command json.RawMessage, scope string) (json.RawMessage, error) {
	var args threadCommand
	decoder := json.NewDecoder(bytes.NewReader(command))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&args); err != nil {
		return nil, err
	}
	if scope == "" {
		return nil, errors.New("thread workspace binding unavailable")
	}
	// Libro reads the file itself, so a relative path is the caller's.
	if args.File != "" && !filepath.IsAbs(args.File) {
		file, err := filepath.Abs(args.File)
		if err != nil {
			return nil, err
		}
		args.File = file
	}
	payload, err := json.Marshal(map[string]any{"action": "thread", "project": scope, "thread": args, "panel": os.Getenv("LIBRO_PANEL_ID")})
	if err != nil {
		return nil, err
	}
	return agentControlCommand(payload)
}
func RunThreadCLI(args []string, out io.Writer) error {
	if len(args) == 0 || args[0] == "--help" {
		_, err := io.WriteString(out, threadHelp)
		return err
	}
	if len(args) != 1 {
		return errors.New("expected one JSON command; see libro thread --help")
	}
	result, err := ThreadCommand(json.RawMessage(args[0]))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, string(result))
	return err
}

var descriptionKept = map[string]string{"result": "Description not changed: the user wrote it by hand"}

// describeThread sets the sidebar line of the workspace that owns the calling panel.
func describeThread(sid, panel, description string) (r.Result, any, error) {
	description = components.CleanAgentTitle(description)
	if description == "" {
		return r.Result{}, nil, errors.New("a description is required")
	}
	if panel == "" {
		return r.Result{}, nil, errors.New("only an agent panel started by Libro can describe a thread")
	}
	_, workspace, _, found := sm.workspaceApp(sid, panel)
	if !found {
		return r.Result{}, nil, errors.New("this agent panel is no longer open")
	}
	state := sm.Get(sid)
	if !state.workspaceAgent(workspace, panel) {
		return r.Result{}, nil, errors.New("only the thread's first agent can describe it")
	}
	session := state.primaryAgentSession(workspace)
	// After Codex /new the panel still holds the old session until the new ID resolves.
	if current, running := tm.AgentSession(panel); running {
		session = current
	}
	if session == "" {
		return r.Result{}, nil, errors.New("this agent's session is not known yet; try again shortly")
	}
	thread := state.thread(workspace)
	if thread != nil && thread.Managed {
		return r.Result{}, nil, errors.New("a QA child thread keeps the name its parent chose")
	}
	if thread != nil {
		if threadDescriptionSession(thread.ID) == handDescription {
			return r.Result{}, descriptionKept, nil
		}
		if _, err := db.Exec("UPDATE threads SET name = ? WHERE id = ?", description, thread.ID); err != nil {
			return r.Result{}, nil, err
		}
		if err := saveThreadDescriptionSession(thread.ID, session); err != nil {
			return r.Result{}, nil, err
		}
		sm.mu.Lock()
		thread.Name = description
		sm.mu.Unlock()
		return projectsJS(state), map[string]string{"result": "Description set"}, nil
	}
	_, path := threadProjectContext(state, workspace)
	if path == "" {
		return r.Result{}, nil, errors.New("this workspace has no sidebar description")
	}
	if threadDescriptionSession(applicationPath(path)) == handDescription {
		return r.Result{}, descriptionKept, nil
	}
	if err := saveWorktreeTitle(path, description); err != nil {
		return r.Result{}, nil, err
	}
	if err := saveThreadDescriptionSession(applicationPath(path), session); err != nil {
		return r.Result{}, nil, err
	}
	return projectsJS(state), map[string]string{"result": "Description set"}, nil
}

// describeThreadByHand saves the sidebar line the user typed. Blank gives it back to the agent.
func describeThreadByHand(sid, workspace, description string) r.Result {
	description = strings.Join(strings.Fields(description), " ")
	if runes := []rune(description); len(runes) > 200 {
		description = string(runes[:200])
	}
	owner := handDescription
	if description == "" {
		owner = ""
	}
	failed := func(message string) r.Result { return r.Result{}.Run(r.Notify("error", message)) }
	restoreWorktreeProject(sm, sid, workspace)
	state := sm.Get(sid)
	if thread := state.thread(workspace); thread != nil {
		if thread.Managed {
			return failed("A QA child thread keeps the name its parent chose")
		}
		name := description
		if name == "" {
			name = "New thread"
		}
		_, err := db.Exec("UPDATE threads SET name = ? WHERE id = ?", name, thread.ID)
		if err == nil {
			err = saveThreadDescriptionSession(thread.ID, owner)
		}
		if err != nil {
			return failed("Could not save the description")
		}
		sm.mu.Lock()
		thread.Name = name
		sm.mu.Unlock()
		return projectsJS(state)
	}
	_, path := threadProjectContext(state, workspace)
	if path == "" {
		return failed("Thread not found")
	}
	err := saveWorktreeTitle(path, description)
	if err == nil {
		err = saveThreadDescriptionSession(applicationPath(path), owner)
	}
	if err != nil {
		return failed("Could not save the description")
	}
	return projectsJS(state)
}

// controlThread finishes only the thread whose checkout is the caller's workspace.
// The caller holds worktreeFinishMu, then backendActionMu.
func controlThread(sid, scope string, args threadCommand) (r.Result, any, error) {
	// Agents started with the older instructions still try to clean up after a merge.
	if args.Action == "cleanup" {
		return r.Result{}, nil, errors.New("agents cannot remove a merged thread; tell the user the work is done and they can remove this thread")
	}
	if !slices.Contains([]string{"preview", "close", "merge", "squash", "discard"}, args.Action) {
		return r.Result{}, nil, errors.New("unknown thread action")
	}
	state := sm.Get(sid)
	workspace, path, err := applicationProject(state, scope)
	if err != nil {
		return r.Result{}, nil, err
	}
	info, err := inspectThreadUnlocked(sid, state.projectScope(workspace), args.Base)
	if err != nil {
		return r.Result{}, nil, err
	}
	// QA children and plain folders resolve to a parent project; never finish that instead.
	if applicationPath(info.Path) != applicationPath(path) {
		return r.Result{}, nil, errors.New("this workspace is not a Libro thread that can be finished")
	}
	switch args.Action {
	case "preview":
		return r.Result{}, info, nil
	case "close":
		js, err := closeWorkspace(sid, info.Name)
		if err != nil {
			return js, nil, err
		}
		return js, map[string]string{"result": "Thread closed"}, nil
	}
	active := state.ActiveProject
	if args.Action == "merge" || args.Action == "squash" {
		// Only the user removes a merged thread. Repeating a squash could conflict with later destination commits.
		if info.MergedBase != info.Base {
			if _, _, _, _, err := finishThread(sid, info, args.Action, args.SourceHead, args.TargetHead, args.Message, "", true); err != nil {
				return r.Result{}, nil, err
			}
		}
		// The agent keeps working and reports to the user, so no toast.
		return r.Result{}, map[string]string{
			"result":     "Thread is in " + info.Base + " and stays open. Do not close or remove it. End your last message with what was done and that the user can remove this thread.",
			"base":       info.Base,
			"targetPath": info.TargetPath,
		}, nil
	}
	js, warning, _, _, err := finishThread(sid, info, args.Action, args.SourceHead, args.TargetHead, args.Message, "", false)
	done := "Thread discarded"
	if info.Checkout {
		done = "Changes discarded and thread closed"
	}
	kind := "success"
	if err != nil {
		// A failed cleanup may already have stopped this agent, so tell the user too.
		done, kind = err.Error(), "error"
	} else if warning != "" {
		done, kind = warning, "error"
	}
	if err == nil && active == info.Name {
		js = r.Merge(js, clientScript("window.libroWorkspace?.threadRemoved();"))
	} else if sm.Get(sid).ActiveProject != active {
		// Keep the user on the thread they were viewing.
		js = r.Merge(js, switchToProjectName(sid, active))
	}
	js = r.Merge(js, clientScript("window.__libroShowToast?.(props[0],'',props[1]);", done, kind))
	if err != nil {
		return js, nil, err
	}
	return js, map[string]string{"result": done, "warning": warning}, nil
}

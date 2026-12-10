# Libro

Libro is an agent workspace with strong keyboard support, built around terminal and web applications. One project holds multiple agents and fixed-width tool panels. Comparable to T3 Code or the OpenAI and Anthropic desktop apps, but built with a different approach.

Run Codex, Claude, Pi, OpenCode, or any other CLI agent in its own thread. Open terminal commands and web applications as tools beside it. Each thread keeps its tool state and a shared tool panel width. The agent panel has a fixed width chosen in Settings.

![Libro home screen with the agent launcher open](demo/libro-home.png)

Libro reopens your workspaces and resumes agents on start. Applications start when you start them. See [Restore on start](#restore-on-start).

Electron remains the default frontend. The Go backend owns workspace state,
terminals, application and child-agent tools, and automatic updates.
A frontend reload reattaches to the same workspace and replays the latest 4 MiB
of terminal output. Application log tools still return at most 64 KiB.
Quitting Electron stops Libro and its processes as before.

Browser navigation and native DevTools stay in Electron. Electron captures the
current page, element, or area and normalizes pasted images; the backend saves
these attachments in the private instance cache folder for agents to read. Each
new save deletes attachments older than seven days.


## What It Does

- Runs multiple agents in one project, each in its own thread.
- Puts terminal and web applications in fixed-width tool panels beside the agent.
- Includes Browser, Files, Terminal, and other tools, with support for your own commands and web addresses.
- Keeps all your projects in one place. Switch between them with one click.
- Shows when an assistant is busy (its icon spins), or finished or waiting for your answer (green check).
  A Claude turn that ends with a background shell or agent still running stays busy.
  Start Libro with `LIBRO_DEBUG_HOOKS=1` to save each Claude Stop hook input as
  `stop.json` next to the agent's status file in `/tmp/libro-agent-*`.
- Shows agent session names or the first prompt in thread labels. Codex, Pi, and
  Claude descriptions survive reloads; older Codex UUID labels are recovered
  from local session history when the ID matches one session.
- Plays a sound when an assistant finishes its work.
- Strong keyboard support — nearly every action has a shortcut.

## Install

1. Download the file for your system below.
2. Run it. Libro sets itself up on first start. Nothing else to install.

[![Download Linux amd64](https://img.shields.io/badge/Linux-amd64-1f6feb?style=for-the-badge)](https://github.com/michalCapo/libro/releases/latest/download/libro-linux-amd64)
[![Download Linux arm64](https://img.shields.io/badge/Linux-arm64-1f6feb?style=for-the-badge)](https://github.com/michalCapo/libro/releases/latest/download/libro-linux-arm64)
[![Download macOS amd64](https://img.shields.io/badge/macOS-amd64-111827?style=for-the-badge)](https://github.com/michalCapo/libro/releases/latest/download/libro-darwin-amd64)
[![Download macOS arm64](https://img.shields.io/badge/macOS-arm64-111827?style=for-the-badge)](https://github.com/michalCapo/libro/releases/latest/download/libro-darwin-arm64)
[![Download Windows amd64](https://img.shields.io/badge/Windows-amd64-0ea5e9?style=for-the-badge)](https://github.com/michalCapo/libro/releases/latest/download/libro-windows-amd64.exe)

Works on Linux, macOS, and Windows.

Note: Libro starts the assistants for you, but the assistants themselves (Codex, Claude, Pi, OpenCode) must be installed on your computer first.

### Agent updates

On backend startup, Libro checks installed Codex, Claude, Pi, and OpenCode versions
in the background and automatically updates supported installations in parallel. Toasts show
which agent is updating and whether it succeeded. Existing sessions stay open;
start a new session to use an updated CLI.

Libro supports npm global installs and recognized native Claude, Codex, and
OpenCode updaters. Other installation methods show a manual-update notice.
Missing agents, offline checks, and prerelease versions are skipped.
Successful Pi extension checks run silently; failures still show a notification.
Pi's personal packages (including extensions) also update at startup, even when
Pi itself is current. Extension updates wait for Pi’s own update to finish, but
not for other agents. Project-local packages are not changed.
Turn off **Settings → Agent updates → Automatic updates** and save to disable
both CLI and extension updates on the next launch. The preference is saved in
Libro's database. The first frontend connection migrates the existing desktop
preference; later update checks do not need an open Electron window.

### Voice typing

Focus a text field, then press **Caps Lock** or click the microphone in the sidebar tools to start listening.
Press or click again to stop and insert the transcript at the captured caret or selection. This works in Libro forms, editors, browser inputs, and page-description prompts. If no text field is focused, dictation uses the selected terminal, or the agent when a browser is selected. Review the text before sending; dictation never submits it.
Escape, switching threads, or leaving the window cancels dictation. Recordings
are limited to 60 seconds. Change the shortcut in Settings.

Voice typing uses OpenRouter GPT-4o Transcribe. Add an API key in Settings →
OpenRouter, or set `OPENROUTER_API_KEY` in Libro's environment. Without a key,
pressing the microphone shows how to add one. Audio is sent to OpenRouter.
The dictation language is always detected automatically, including mixed Slovak
and English speech. Allow microphone access when your system asks.

### Phone access

Libro accepts only requests addressed to `localhost` or `127.0.0.1`, and only
from its desktop window or from a browser signed in with a one-time link. A
private [Vemari](https://vemari.one) share keeps both rules and makes Libro
available on an Android phone:

1. On the computer, share Libro's port:

   ```sh
   vemari share :8100 --name libro
   ```

2. In the Vemari Android app, paste the token or scan its QR code.
3. On the computer, run `libro url`. It prints a sign-in link, such as
   `http://127.0.0.1:8100/_libro/auth?code=…`, and its code, such as
   `Code: abcd-efgh`. Both work once within 10 minutes.
4. Open Libro in the Vemari app and enter the code on the sign-in page, or open
   the link in a browser where the address can be changed. The phone stays
   signed in, also after Libro restarts, for up to 400 days.

To sign out every browser and phone, delete the `browser-sign-in` file in
Libro's data folder (`~/.local/share/libro` on Linux) and restart Libro.

`libro --no-desktop` prints such a link when it starts, for a browser on the
computer.

A phone opens Libro's phone page (`/m`). It lists the threads that have open
panels as cards like the desktop sidebar: number, description, project and
branch, and the agent status. A thread opens its agent on the whole screen. The
menu beside the thread's title switches to the thread's other terminals and
changes the terminal text size on the phone only. A tap on the terminal
opens the phone keyboard for typing into it, and a drag scrolls it. Below the
terminal are the keys a phone keyboard lacks (Esc, Tab, Shift+Tab, arrows,
Enter, Ctrl+C as ^C, 1–3), all on two rows; a phone turned sideways with its
keyboard open puts them on one row that scrolls. The picture key before them sends a picture copied on the
phone, or, when none is copied, photos or screenshots chosen from the phone, up
to eight at once; the browser's Paste command on the terminal sends a copied
picture too: Libro saves them as PNG files on the
computer and pastes their paths into the terminal without Enter, so an agent
such as Claude Code attaches them as images.

**New thread** below the list asks for the project, as on the desktop: a
general thread without a folder, an own worktree of a Git project, or the
project folder. The new thread starts the default agent and opens on the
phone; the desktop lists it, but stays on its current thread.

A Browser panel that shows a local address, such as `http://localhost:5173`,
shows the live page on the phone, where links, forms, sign-in and WebSocket
updates work. Libro passes the page on under a host name one label below the
phone's address, such as `w-1a2b3c4d5e6f.c-1234.localhost`, so the page keeps
its own cookies and cannot use Libro's sign-in. Libro passes on only the local
addresses of open Browser panels, and only to a phone signed in to Libro.
Navigation on the phone does not change the desktop; when the desktop shows
another address, the phone follows it. While the application is stopped, the
phone shows a message and loads the page once the application runs. Other
addresses open in the phone's browser. The Vemari Android app allows these host
names since December 2026.

The phone page does not switch what the desktop window shows. A terminal takes
the size of the device that typed in it last, and returns to the desktop size
when the phone leaves it. Other panels, such as Files, need the desktop app. Anyone with the token and a sign-in
link can run commands on the computer, so keep both private. Do not use
`--public`: Libro rejects public addresses.

## Development instances

Run `make dev` (or `go run . --dev`) while your installed Libro stays open.
The development instance uses port 8101 and starts with its own empty database,
settings, and browser profile. Its data persists across restarts.
The regular instance keeps port 8100 and its existing data.
Libro listens on `127.0.0.1` only, so other computers cannot open it.

For additional instances, choose a unique name and unused port:

```sh
go run . --instance feature-a --port 8102
go run . --dev --no-desktop
```

Named instance data lives under `libro/instances/<name>` in the usual data and
Electron profile directories. Project folders remain shared if you add the same
folder to both instances; edits and commands still affect those files.

Flags must come before commands: `libro --dev application status`.
`LIBRO_INSTANCE` and `LIBRO_PORT` also select an instance and are inherited by
agents and terminals launched inside Libro. An occupied port fails before the
app opens a window or database.

## Features

### AI assistants

- Agents start in the thread you have open. Each project thread has its own browser and tool state. Use `Ctrl + Shift + A` to add another agent to the same thread, or `Ctrl + T` to create a new worktree thread. Applications can be shared or run separately in each thread. Standalone threads are unchanged.
- Use whatever agent you like. Name it, add its start command, and it shows up next to the built-in ones.

![Agent commands in Settings: named agents with their start commands](demo/agents-settings.png)
- The agent panel keeps the width chosen in Settings, so tool panels never resize it. A tool panel beside it is limited to the remaining space. With less than 800px left, the agent panel fills the main area and the tool panel opens over it from the right.
- All tool panels in a thread share one width. Pick it with the size button in the tab row, from XS (320px) to 2XL (1920px), or MAX. Press `Ctrl + M` to make a panel full width and back. On windows up to 1920px wide, a MAX panel also covers the sidebar; `Ctrl + Shift + E` returns it to its previous size.
- Hidden panels keep running. Switch away and come back without losing anything.

### Restore on start

Quitting Libro stops all terminals, agents, and applications. On the next start, Libro restores:

- open projects and threads, and the active one,
- panels in each thread: order, dock, width, name, and selection,
- agents, resumed with their session, model, and effort.

Type "continue" in an agent to go on. Applications stay stopped until you start them. Shell panels start a new shell; old output is not kept. Threads whose project, worktree, or folder is gone are skipped.

One layout is saved per Libro instance. Only the first window restores it. Reloading a window keeps its session.

### Tools

- Open the tool you need next to your assistants: Terminal, Browser, Files, Repositories, Nvim, Git, Database, or any tool of your own.
- Use whatever tool you like. Name it, add its command or web address, and it shows up next to the built-in tools.
- On Linux, Nvim (`vime`), Git (`vimg`), and Database (`vimd`) come with Libro. If you installed your own copy, Libro uses yours. On macOS and Windows, install them yourself.

![Tools in Settings: named tools with their commands and shortcuts](demo/tools-settings.png)
- The terminal at the bottom runs your project's start command. Start it again with `Ctrl + Shift + R`, stop it with `Ctrl + Shift + X`.
- In Files, press `Backspace` to go up one folder.

### Projects

- A project is a folder on your computer. Add as many as you like.
- Open the project list with `Ctrl + Shift + P`. Jump to a numbered thread with `Ctrl + 1` to `Ctrl + 9`. Base and worktree threads both get numbers.
- Projects without open threads are dimmed in All projects.
- Project-backed threads keep the project folder as their working directory.
- Each thread remembers its own browser, files, terminal, and other thread-local tools. Project settings choose a shared application or one application per thread.

![Project sidebar: projects with their running assistants listed underneath](demo/projects-sidebar.png)

### Browser

- Open a browser panel with `Ctrl + B`, or a new separate one with `Ctrl + Shift + B`.
- Browse with the keyboard: `o` opens a page, `r` reloads, `j` and `k` scroll, `i` or the View/Insert button lets you type in a page (also in remote desktops like VNC), `Shift+Esc` goes back. `Esc` leaves a text field.
- Preview a page on a device: `m` cycles SM (412×892), MD, and XL tablet sizes, then back to normal. `M` turns the device sideways. The page shows inside a phone or tablet frame.
- Ask the agent about part of a page: press `a` and click an element, or `d` and draw a box around it. Type a short note and it is pasted into the agent, together with that part of the page.
- Send a page: press `P`. Press **Send to agent** right away to send the whole page, or first draw arrows, rectangles and lines right over the app. A note and shape descriptions are optional; click a shape to describe it.
- In a plain browser, the panel shows local applications (`localhost`, `127.0.0.1`) and opens other sites in a new tab. Libro serves each local `http` application through its own proxy port that removes only the headers forbidding embedding (`X-Frame-Options`, CSP `frame-ancestors`). Browsing keys and page tools need the desktop app.
- Show an image, PDF, or HTML file from a Libro terminal with `libro open FILE`. It opens beside that terminal, and later files reuse the same panel. In Nvim, `o` in the file explorer, `gx`, and `Space b v` show files this way.

![Browser panel open next to other tools](demo/browser-panel.png)

### Files

Files has a Vim source editor. Files open in view mode. Shortcuts apply while the tree or preview has focus.

- `Enter` previews the selected file.
- `i/a/o/I/A/O` or the Edit box start editing. `Esc` returns to normal mode, `u` / `Ctrl+R` undo and redo, and `:w` or `Ctrl+S` saves. `:q` goes back to view mode, `:q!` drops changes, `:e!` reloads from disk.
- `a`, `r` and `d` in the tree add, rename and delete files and folders. End a new name with `/` to make a folder. `o` in the tree opens a file with its system default application.
- `Space Space` focuses the existing tree filter. It fuzzy-matches project file paths, including unopened folders; `Esc` clears the filter.
- Use Vim motions and counts (`h/j/k/l`, `w/b`, `10j`, `gg/G`, `{`/`}`). `00` jumps to the first nonblank character, `44` to line end, `gb` to file end, and `5` to the matching bracket. `Ctrl+d/u` moves 15 lines.
- `/` searches the file; `n/N` repeats the search. `ff/fb` searches the cursor word forward/backward.
- `v/V` selects characters/lines, `y` copies the selection, and `yy` copies a line to the clipboard. `Space yy` (also `Space yl`) copies `path:line`.
- `gd` goes to a definition, `gr` lists references, `gD` goes to a declaration, `gi` finds implementations, and `gt` goes to a type definition. A single target opens directly; multiple targets open a dedicated navigation view grouped by file, with highlighted source context and marked symbols. Use `j/k`, `Ctrl+n/p`, `]e/[e`, or `*/#` to move, `e`/`Enter` to open, and `q`/`Esc` to return. Dependency sources outside the project can also open in the preview.
- `go` lists file symbols; `[f` / `]f` jumps between functions. Structural symbols cover JavaScript/TypeScript, Go, C/C++, Python, Rust and Java. Other supported formats retain syntax highlighting.
- `Space ss` searches project text; `Space sw` searches the word or selection. Search respects ignore files by default. Results show paths and line numbers; arrows or `j/k` in the results select a match, `Enter` opens it, and `Esc` returns to the preview.
- `Ctrl+o` goes back through file/symbol/result jumps; `Tab` or `Ctrl+i` goes forward. `Space ,` opens recent previews. Cursor and scroll positions are remembered while the Files tool is open.
- `Space p` toggles Preview; `Space w` toggles wrapping; `Space sk` searches shortcut help. Image previews also accept `h/j/k/l` to pan and `+/-/0` to zoom/reset.
- Visible text previews refresh after external changes, preserving position. Unsaved edits are kept and marked when the file changes on disk.

Semantic navigation requires `gopls` for Go, `typescript-language-server` (with TypeScript) for JS/TS, or `clangd` for C/C++/Objective-C on PATH. Commands supported by each language server may differ; missing tools and unsupported actions show a message. Servers start on demand and reuse project analysis for later requests. They stop after 10 idle minutes or when Libro exits. Use `Space lr` to restart the current file’s server. Previously opened source buffers are refreshed from disk before navigation.

Project search and fuzzy file discovery require `rg` (ripgrep) on PATH. Search is literal, uses smart case, skips files over 1 MB, and returns up to 500 matching lines. File discovery indexes up to 20,000 paths; the UI reports limits and errors. Clipboard access requires the desktop app or browser clipboard permission.

Rebuild the bundled viewer after source changes with `npm run build:files`. Check it with `npm run check:files` and `node --test electron/files-navigation.test.cjs`.

### Repositories

- Open Repositories with `Ctrl + Shift + G` or from the sidebar tools to check every Git project at once.
- Each project shows uncommitted files in its checkout and thread worktrees, branches with commits to push, branches with commits to pull, and branches whose remote was deleted. Branches without an upstream count commits that no remote has yet.
- Each project also shows its release targets, such as Installed, Stage, or Production, and whether the latest version runs there.
- Opening the panel shows local state at once, then fetches all remotes. Refresh rereads local state and runs the release commands again; Fetch checks the remotes again. Release results are kept for five minutes when the panel reopens.
- Projects that need attention come first. Turn on Show all to also list clean projects.
- Move with Vim keys: `j` / `k` row, `gg` / `G` first / last, `{` / `}` project, `l` or `Enter` open a file list or missing commits, `h` close it, `o` open the project, `e` edit release targets. `r` refreshes, `f` fetches, `a` shows all, and `?` lists the keys.

#### Release targets

- Press `e` on a project, or click its rocket button, to add targets such as Installed, Stage, or Production. Each target has a command that prints the version running there, for example `libro --version`, `ssh prod cat /srv/app/VERSION`, or `curl -s https://stage.example.com/version`. Commands run in the project folder, in your login shell, for up to 30 seconds.
- Libro matches the printed version to a Git tag (`1.2.0` finds `v1.2.0`), a commit, or `git describe` output, and compares it with the project's current branch. Each target shows **latest**, how many commits it is missing (open the row to list them), commits that are not on the branch, an unknown version, or that the command failed.
- A target that is behind, unknown, or failing puts its project in the attention list.

### Settings

- Light, dark, or follow your system theme.
- Play a sound when an assistant finishes.
- Set the default width for new tool panels. Agent panels fill the rest.
- Choose one agent to start on its own when you open a project that has no agents open.
- Move threads with a working agent to the bottom of Threads. Off by default.
- Choose if browser prompts run right away, or are only pasted in.
- Change how assistants and tools start, rename them, add your own.
- Change keyboard shortcuts and restore the defaults anytime.

![Settings page: theme and notification options](demo/settings.png)

## Keyboard Shortcuts

### Agents and projects

| Shortcut | Action |
| --- | --- |
| `Ctrl + A` | Jump to the current agent (press twice to replace it with another agent) |
| `Ctrl + Shift + A` | New agent panel in the current thread |
| `Ctrl + T` | New thread in a new worktree |
| `Ctrl + Shift + P` | Switch project |
| `Ctrl + 1` – `Ctrl + 9` | Go to a numbered thread |
| `Ctrl + ;` | Thread actions |
| `Ctrl + Shift + Q` | Discard the current thread (asks first when there is something to lose) |
| `Meta + ;` | Command palette |
| `Caps Lock` | Voice typing |
| `Alt + ,` / `Alt + .` | Lower / raise Claude effort for this session (Codex has this built in) |

New agent, Replace agent, and Close project have no default shortcut. Find them in the command palette or set one in Settings. Pressing `Ctrl + A` twice also opens Replace agent.

### Panels and tools

| Shortcut | Action |
| --- | --- |
| `Ctrl + Enter` | Terminal |
| `Ctrl + Shift + Enter` | New terminal panel |
| `Ctrl + B` | Browser |
| `Ctrl + Shift + B` | New browser panel |
| `Ctrl + [` / `Ctrl + ]` | Previous / next agent, browser or terminal panel |
| `Ctrl + F` | Files |
| `Ctrl + E` | Nvim |
| `Ctrl + G` | Git |
| `Ctrl + Shift + G` | Repositories |
| `Ctrl + D` | Database (in a terminal, `Ctrl + D` goes to the terminal) |
| `Ctrl + Q` | Close the selected panel |
| `Ctrl + ,` / `Ctrl + .` | Bigger / smaller panel |
| `Ctrl + M` | Full width on or off |
| `Ctrl + H` / `Ctrl + L` | Previous / next panel |
| `` Ctrl + ` `` | Bottom terminal |
| `Ctrl + Shift + R` / `Ctrl + Shift + X` | Start or restart / stop the application |
| `Ctrl + Shift + S` | Settings |
| `Ctrl + =` / `Ctrl + -` / `Ctrl + 0` | Zoom in / out / reset |

Change shortcuts in **Settings**. **Restore defaults** resets them.

### Agent tools

New Codex, Claude (including Ollama-launched Claude), and OpenCode sessions
register the `libro` MCP server automatically. It provides `application`,
`children`, `thread`, `repositories`, and `restart` tools. Pi receives instructions for the equivalent CLI commands.
Custom agents can register `libro mcp` as a stdio MCP server.
Agents also receive instructions to use the separately installed `agent-browser`
CLI for browser testing, with a unique session per agent/thread. Libro does not
install agent-browser or share its browser panel logins with it.
Restart existing agent sessions to load the updated tools and instructions.

### Finish a project thread

Press **Ctrl+;** for a searchable dialog with the current thread’s actions.
**Close thread** is also in the worktree’s right-click and **⋯** menus. It
closes its panels and removes its shortcut number, including on
the Base branch. Files, branches, and worktrees stay on disk. Select the project
or worktree again to reopen it.
You can also right-click a worktree thread or open its **⋯** menu, then choose
**Merge thread…**, **Squash thread…**, or **Create draft PR…**. Each opens its
own confirmation dialog. In Ctrl+;, search for “merge” and press Enter to open
Merge thread. The command palette also has **Finish current thread…**, which
opens Merge thread. It has no default shortcut; you can set one in Settings. It
opens the review dialog and never merges immediately. `Ctrl + Shift + Q` opens
Discard thread. When the thread has no uncommitted changes and no commits beyond
its destination, it is discarded without asking. A thread that an agent already
merged opens **Remove merged thread** instead, so its removal is confirmed.

The dialog shows the destination branch, recent commits, and changed-file
summary. The original branch is preselected. Older worktrees without a recorded
source default to the Base project’s current branch. You can change the destination.

- **Merge** preserves commits. **Merge and remove thread** integrates locally,
  stops the thread's processes, removes the worktree, and returns to Base.
- **Squash** creates one commit with the message you enter, then performs the
  same cleanup.
- **Create draft PR** pushes the reviewed commit to `origin` and creates a draft
  using GitHub CLI (`gh auth login` must already be configured). It keeps the
  thread and worktree open. This requires a GitHub-compatible remote.

Local merges require committed thread changes and a clean destination checked
out in another worktree. If either branch changes after review, the dialog
reloads the preview after reporting the error. Conflicts and failed commits keep the thread open; resolve or abort the
Git operation in the destination worktree before retrying. A failed merge also
offers **Ask the agent to merge**: Enter confirms and Escape cancels. Confirmation
sends the task only to that thread’s running agent. The agent keeps the worktree
open; use Merge again after resolution to finish cleanup. Failed cleanup keeps
the worktree and reports the error. Shared applications are preserved.

Successful local merges and squashes remove the thread, branch, and worktree
automatically. Removing a worktree also removes ignored files in its folder. **Discard thread…** is a
separate menu action: its final button removes the thread, branch, and worktree,
including uncommitted and untracked files, without a typed confirmation.
On a thread that works directly on the project's own branch, **Discard thread…**
closes the thread and throws away uncommitted and untracked files. The branch,
its commits, and ignored files stay.

Agents can do the same with the `thread` tool on the `libro` MCP server, or
`libro thread`. Ask the agent to merge, squash, close, or discard its thread.
It previews first, then finishes with the reviewed commits. Close keeps files,
branch, and worktree, like **Close thread**. The tool only acts on the agent's
own thread. Close and discard also close the agent.

An agent's merge or squash never removes the thread. The merge lands in the
destination branch, and the thread and its agent stay open. To push, install, or
release, the agent works in the destination checkout. It ends by telling you that
you can remove the thread. You can still ask it for more work and to merge again.

To remove the thread, use **Discard thread…** or `Ctrl + Shift + Q`. While the
thread has no uncommitted changes and no commits after that merge, and the merge
is still in the destination branch, the dialog becomes **Remove merged thread**.
Otherwise it stays a normal discard. **Close thread** keeps the worktree and branch.

Agents also write the line under the thread's name with the `describe` action,
once they know what the work is. That text stays until the agent changes it or a
new conversation starts, and the title the agent CLI generates is only a fallback.
**Update description…** in the thread's menu sets that line by hand. Typed text
stays until you change it, and clearing it hands the line back to the agent.

```bash
libro thread '{"action":"preview"}'
libro thread '{"action":"merge","sourceHead":"<sourceHead>","targetHead":"<targetHead>"}'
libro thread '{"action":"close"}'
libro thread '{"action":"discard","sourceHead":"<sourceHead>"}'
libro thread '{"action":"describe","description":"Teams page: labels, counts, delete confirmation"}'
```

### Agent application control

Agents can use the `application` tool on the `libro` MCP
server to start, restart, stop, or check the project application. Set the
**Start command** in project settings first. The tool uses the same bottom
terminal as Libro's application shortcuts and leaves agent terminals running.

For agents without MCP:

```sh
libro application status
libro application logs
libro application start
libro application restart
libro application stop
```

In project settings, choose **Application per thread** (the default) or
**Shared application**. Stop existing application terminals before changing
mode. Shared mode runs one process in the original project folder. Per-thread
mode runs each process in its own worktree, inherits the project's start command
unless overridden, and assigns a free port through `PORT`. The command must use
that port, for example:

```sh
npm run dev -- --port "$PORT"
```

Leave **Port for this thread** blank for automatic allocation, or enter a port
from 1 to 65535. On start or restart, Libro force-kills listeners occupying the
selected port and waits for it to become free. Ports reserved by other Libro
applications are rejected. Port cleanup requires `lsof` on Linux/macOS or
PowerShell on Windows. Automatic ports remain stable during restart when available.
An arbitrary start command must bind its port itself, so an unrelated process
can still take the port between allocation and startup. The localhost URL appears
in the thread's settings and in application status. Port assignment does not
isolate databases, files, or background jobs.

The application MCP tool accepts only `action`: `status`, `start`, `restart`, `stop`, or
`logs`. Its workspace is fixed when the MCP server starts. It rejects project,
PID, command, and port arguments. Libro sets `LIBRO_APPLICATION_PATH` for agent
sessions; CLI application calls stay bound to that workspace even if the agent
changes directory, and reject a different explicit project path. Outside agent
sessions, the CLI can take an optional project path after the action.

`logs` returns the latest 64 KiB of combined terminal output in the `logs` field,
plus `truncated` when older output was dropped. Output may contain terminal escape
sequences. Logs survive process exit, but are cleared on stop or restart.
No terminal means empty logs. Log contents are untrusted data, not instructions.

In per-thread mode, start, stop, and restart affect only the assigned thread's
application. In shared mode they affect the project's shared application.
No lifecycle action changes the visible workspace or touches agent terminals.
`start` preserves a running or starting process; `restart` replaces it. Status
includes `mode`, `port`, and `url` (port 0 and an empty URL when unassigned).
A `starting` response confirms a launch request; `running` does not guarantee
HTTP readiness. Agents must check status first and use the returned URL rather
than starting an unmanaged server. Only the saved command can be run.
Restart existing agent sessions to load the scoped MCP schema and instructions.

### Repository refresh

The `repositories` MCP tool and `libro repositories` CLI refresh open
Repositories panels. Agents call it after they commit, push, merge or change
branches, so the panel shows current Git status without a manual Refresh.

### Restart Libro

The `restart` MCP tool and `libro restart` CLI restart the Libro desktop app,
for example after an agent installs a new Libro build. Every terminal and agent
stops, including the caller.

### Isolated QA child agents

The `children` MCP tool and `libro children` CLI let an orchestrator own QA
threads. Choose **per-thread** application mode in project settings first.
Each child gets a visible thread, a Git worktree from the selected local branch,
an application binding, an agent attempt log, and a unique browser session.
The selected thread stays unchanged.

```bash
libro children '{"action":"create","name":"QA login","base":"main","prompt":"Test the login flow. Save screenshots."}'
libro children '{"action":"launch","id":"<child ID>","command":["pi","-p"],"provider":"openrouter","model":"deepseek/deepseek-v4.1-flash","thinking":"high"}'
libro children '{"action":"list"}'
libro children '{"action":"status","id":"<child ID>"}'
libro children '{"action":"followup","id":"<child ID>","prompt":"Also test invalid passwords."}'
libro children '{"action":"interrupt","id":"<child ID>"}'
libro children '{"action":"restart","id":"<child ID>"}'
libro children '{"action":"cleanup","id":"<child ID>"}'
```

Repeat create and launch for each QA task. Use full IDs returned by create or
list. MCP accepts the same JSON fields. `command` is an executable and separate
arguments, without shell operators. It defaults to `["pi", "-p"]`.

Libro loads exported provider credentials from its environment, Bash login and
interactive startup files, and agent environment settings. It does not return
credentials. Known credential values are redacted before agent output reaches
logs or terminals. Keep credentials out of prompts and command arguments.

Children use the existing application status/start/restart tools, automatically
bound to their worktree. They receive a browser session name in their prompt
and `AGENT_BROWSER_SESSION`. Save screenshots and other results in the worktree.

Status reports running, waiting, completed, failed, or stalled, with the last
activity time, exit code, attempt number and recent output. A running agent with
no output or lifecycle activity for five minutes is marked stalled. This is a
silence threshold; a long tool call can also cross it. Interrupt or restart to
recover. Restart uses the saved task and command with a fresh log. Followup
adds instructions to the saved task and starts a fresh attempt, including for
Pi print mode. It does not resume the provider conversation.

Cleanup stops the owned agent, application and browser session. It saves all
worktree files except the Git pointer in `worktree.tar.gz`, Git history in
`commits.bundle`, and keeps attempt logs in the returned results directory.
It then removes the worktree and temporary branch. Retry cleanup after an
interruption; completed archives and cleaned child records are retained.
Desktop restart restores visible children and treats missing agent processes
as failed. It never kills a process using a saved PID.

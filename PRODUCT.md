# Product

<!-- impeccable:product-schema 1 -->

## Platform

desktop (Go + Electron), with a browser fallback

## Product Purpose

Libro is an agent workspace with strong keyboard support, built around terminal and web applications. One project holds multiple agents and fixed-width tool panels. Comparable to T3 Code or the OpenAI and Anthropic desktop apps, but built with a different approach.

The Go and Electron desktop app runs Codex, Pi, Claude, OpenCode, or another CLI in a native terminal, with one agent per thread. Tools run terminal commands or open web addresses beside the agent. Projects retain their running apps when the user switches context.

## Capabilities and Constraints

Opening a project from the sidebar or project search creates its empty Base thread in the original directory. Unopened projects have no Base row or shortcut number. New project threads create Git worktrees from the original directory’s current committed branch; non-Git directories only support Base. Base and worktree rows share Ctrl+1–9 navigation, whether or not an agent is open. Pressing the same Ctrl+number twice quickly opens the project that owns that row. Project agents run in the selected workspace and never create a worktree on their own. Ctrl+A opens or focuses the agent in the current workspace. Ctrl+Shift+A, the plus button after the agent tab, or New agent panel opens more agent panels in the same workspace; they share one column and Ctrl+[ / Ctrl+] switches between them. The first agent panel names the workspace and owns its saved thread session. New thread (Ctrl+T) asks for the project, current project first, and creates a new worktree thread there without opening the agent picker. The sidebar shows only open threads until All projects is opened. Replace agent, or Ctrl+A pressed twice, picks another agent for the current agent panel and keeps the tools open. A thread’s only agent starts a fresh thread session; with several agent panels, or outside a thread, only the current panel closes and the new agent opens instead. Base workspaces start empty. New threads and worktrees start the default agent from Settings when one is set; otherwise they start empty. Standalone threads keep their existing behavior.

Project and thread navigation with one or more center agent panels per thread, a tabbed right tool dock, and a bottom project-terminal dock. Threads in the same project share bottom terminal processes without restarting them when switching threads. Application processes can be shared or per-thread. The agent panel has a fixed width chosen in Settings: 720, 840, 960 (default), 1080 or 1200px. Opening, switching, closing or resizing tool panels never changes it. All tool panels in a thread share one width, set with the size button or by dragging the panel edge. Beside the agent, a tool panel takes its own width or the remaining space, whichever is smaller. When less than 800px remains, the agent panel fills the main area and the selected tool panel opens over it from the right as a side sheet; clicking the agent closes it. A MAX tool covers the whole main area. Browser and terminal tools use a shared plugin manifest and host-managed lifecycle. Show running bottom terminal activity on the project row; standalone threads show their own activity. Project rows keep their folder icon; thread rows show agent activity. An agent that asks a question or waits for approval counts as done. Projects without open threads are dimmed. Shortcut numbers trail all row indicators and actions. Keep existing project and worktree workflows.

## Brand Commitments

Use a quiet desktop interface with strong keyboard support and the agent as the main content. T3 Code and the OpenAI and Anthropic desktop apps are comparable products. Libro's approach centers on terminal and web applications, multiple agents within a project, and fixed-width tool panels.

## Layout

Projects and agent threads stay on the left. Each thread has one or more center agents in one column, fixed-width right-dock tools switch through a shared tab row, and project terminals open below the main row. Use near-white content, a softly tinted sidebar, subtle dividers, rounded selected rows, muted icons, and compact bordered controls. Keep the existing Go-rendered UI and Electron runtime.

## Restore on start

Quitting stops all terminals, agents, and applications. Installing a new build (`make install`, or `libro reload` after installing) replaces only the server: terminals, agents and applications keep running, and open windows and phone pages reload with the new version. A build that fails to start is replaced by the previous one again. Changes to terminals, agent integration, the holder protocol or the desktop files need `libro restart`. On start, Libro restores the saved layout: open projects and threads, the active workspace, and panels with their dock, order, width, name, and selection. Agents resume their session with the saved model and effort; the user types "continue" to go on. Applications are not started again. One layout is saved per instance, and only the first window restores it. Reloading a window keeps its session. Workspaces whose project, thread, or path is gone are dropped.

## Application instances

Project settings choose Application per thread (default) or Shared application. Applications receive an automatic PORT. Per-thread applications inherit the project start command, run in their worktree, and allow an optional per-thread port override. Settings and application status expose the localhost URL. Agent MCP accepts only an action and binds to its launch workspace; agent CLI uses LIBRO_APPLICATION_PATH and rejects other workspace paths. Stop and restart affect only the assigned application scope.

## Finish threads

The original branch row has an overflow and right-click menu with Update description, Close thread, New thread, Thread settings, and Discard thread. Close thread keeps files and the Git branch, closes its panels and terminals, and hides the Base row until the project is reopened; closing an inactive branch preserves the active workspace. New thread is disabled without a committed Git branch. Discard thread closes the row and throws away uncommitted and untracked files; the branch, its commits, and ignored files stay.

Worktree threads have a right-click / overflow menu with Update description, Close thread, Merge thread, Squash thread, Create draft PR, Thread settings, and a separate Discard thread action. Finish thread is also in the command palette and supports an optional configurable shortcut. Merge, squash, and draft GitHub PR each have a dedicated review dialog showing the destination and changes. Successful local integration from these dialogs automatically removes the worktree, thread, and branch. A merge by an agent keeps the thread open; the agent says it is done, and the user removes the thread, where Discard becomes Remove merged thread. PR creation keeps the thread. New worktrees record their source branch. Dirty checkouts, stale previews, and conflicts block cleanup. Discard removes the thread, branch, and worktree together, without a typed confirmation.

## Prompt history

An agent panel shows the first prompt of its current session in a strip above the terminal. Clicking the strip, Agent prompts in the command palette, or Ctrl+Shift+H opens every prompt of that session in order across the panel. j/k or the arrow keys move between prompts, Enter expands one, and Esc closes the list. An expanded prompt can be copied or inserted into the agent without Enter, so it can be edited before sending. Libro reads the prompts from the agent's own session record: the Claude transcript, the Codex rollout, and the Pi and OpenCode plugins Libro already loads. Resumed Claude, Codex and Pi sessions list their earlier prompts; OpenCode lists prompts sent since the agent started. Custom agent commands have no prompt history. A new session (/clear, /new) starts an empty list.

## Thread task

When the user links an email, card or issue, the agent downloads all of it and passes the file and link to the Libro thread tool (action task). Libro keeps a copy for the thread: HTML without scripts, frames or external loads, with its images embedded, or text as written. Links lead only to the web, to email addresses or within the page. Images on local or private network addresses are embedded only from the link's own host. The copy stays readable after the link expires and does not open by itself. Images fit the panel; clicking a large image opens it over the page, where the mouse wheel zooms at the pointer, dragging moves the image, a double click switches between fit and zoom, and a click beside it or Esc closes it. A Task button in the strip above the agent, Agent task in the command palette, or Ctrl+Shift+Y opens it in a Browser panel beside the agent. A new task replaces the old one. A fresh agent in a checkout or worktree starts without a task, and removing a thread or worktree deletes it. The copy shows only in the Libro desktop window.

## Voice typing

Focus a text field, then press Caps Lock or click the shared microphone in the sidebar tools to dictate. Press again to insert the transcript at the captured caret or selection without submitting it. Libro forms, editors, browser inputs, and page-description prompts use the same control. With no text field focused, dictation uses the selected terminal, or the agent when a browser is selected. Escape, window blur, or switching threads cancels dictation. Removed inputs do not receive late transcripts. Libro transcribes with OpenRouter GPT-4o Transcribe, using the API key from Settings → OpenRouter (or `OPENROUTER_API_KEY`) and automatic language detection; audio is sent to OpenRouter. Without a key, pressing the microphone shows how to add one.

## Phone

Phones that open Libro's address get the phone page (`/m`). It lists open threads with panels as cards like the desktop sidebar, with their agent status, and opens one panel at a time on the whole screen; a menu beside the title switches panels and sets the phone's text size. A tap on a terminal opens the phone keyboard for typing into it, and a drag scrolls it; below it are the keys a phone keyboard lacks. New thread offers the desktop's project picker: a general thread, an own worktree or the project folder. It starts the default agent, or the first enabled one, and opens the thread on the phone. The desktop lists the new thread with its description and agent status, and holds its panel, but stays where it is: the phone page never switches the desktop window or closes anything in it, and otherwise only reads the workspace and attaches to running terminals. A terminal shown on both takes the size of the device that typed or resized last, and returns to the remaining device's size when the phone leaves it. Browser and other non-terminal panels say they open in the desktop app.

## Files and editor

Files provides a read-only Vim source preview. Press `e` with the tree or preview focused to open the selected tree file or current preview in the configured editor. Settings → Editor selects an enabled CLI tool from Tools, including custom tools; websites are excluded. Nvim is the default, and Off clears the selection. The choice persists across projects. Libro opens the tool in the right dock and passes the full file path as one argument to its command. In source previews, `e` replaces Vim’s end-of-word motion; navigation results keep `e` for opening the selected result. The tree’s `o` shortcut continues to open files with their system default application.

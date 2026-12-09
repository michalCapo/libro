package libro

import (
	"slices"
	"strings"
	"testing"
)

// Phone cards name the project and branch as the desktop sidebar does.
func TestPhoneThreadLabel(t *testing.T) {
	state := &AppState{
		Projects: []Project{
			{Name: "app", Path: "/code/app", Label: "My app"},
			{Name: "app/feature", Path: "/code/app-feature", Virtual: true, ParentProject: "app"},
		},
		Threads: []Thread{{ID: "thread:1", Name: "Fix login", Project: "app"}, {ID: "thread:2", Name: "Notes"}},
	}
	// The menu offers what the desktop's thread menu does: General has no actions, and a child thread leaves with its project.
	for _, tc := range []struct{ id, title, project, branch, kind, actions string }{
		{"", "General", "", "", "", ""},
		{"app", "", "My app", "", "", "close"},
		{"app/feature", "", "My app", "feature", "worktree", "close merge discard"},
		{"thread:1", "Fix login", "My app", "", "thread", "close"},
		{"thread:2", "Notes", "general", "", "thread", "close discard"},
	} {
		item := phoneThread{ID: tc.id}
		phoneThreadLabel(state, &item, nil)
		actions := strings.Join(item.Actions, " ")
		if item.Title != tc.title || item.Project != tc.project || item.Branch != tc.branch || item.Kind != tc.kind || actions != tc.actions {
			t.Errorf("%q: got %q %q %q %q %q, want %q %q %q %q %q", tc.id, item.Title, item.Project, item.Branch, item.Kind, actions, tc.title, tc.project, tc.branch, tc.kind, tc.actions)
		}
	}
}

// The new thread picker leads with the desktop's project, marks projects with
// an open thread as recent, and leaves out worktrees.
func TestPhoneProjects(t *testing.T) {
	state := &AppState{
		Projects: []Project{
			{Name: "a", Path: "/code/a"},
			{Name: "b", Path: "/code/b"},
			{Name: "c", Path: "/code/c", Label: "Cee"},
			{Name: "b/x", Path: "/code/b-x", Virtual: true, ParentProject: "b"},
		},
		ActiveProject: "c",
		snapshots:     map[string]*projectSnapshot{"b/x": {Apps: []Application{{ID: "app-1"}}}},
	}
	got := phoneProjects(state)
	want := []phoneProject{{Name: "c", Label: "Cee", Recent: true}, {Name: "a", Label: "a"}, {Name: "b", Label: "b", Recent: true}}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: got %+v, want %+v", i, got[i], want[i])
		}
	}
}

// A thread made on the phone gets its own worktree and a running agent, while
// the desktop stays on its workspace. A second start keeps the one agent.
func TestPhoneNewThreadKeepsDesktop(t *testing.T) {
	sid, _ := childFixture(t)
	state := sm.Get(sid)
	state.ActiveProject = "repo"
	plugin := *phoneAgent()
	workspace, err := newThreadWorkspace(sid, "repo", "New thread", plugin.ID)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err = startWorkspaceAgent(sid, workspace, plugin, "/bin/sh -c 'sleep 30'"); err != nil {
			t.Fatal(err)
		}
	}
	if state.ActiveProject != "repo" || len(state.Apps) != 0 {
		t.Fatalf("desktop moved: %q with %d panels", state.ActiveProject, len(state.Apps))
	}
	apps := state.workspaceApps(workspace)
	if len(apps) != 1 || !apps[0].TerminalReady || !isAgentApp(apps[0]) {
		t.Fatalf("new thread panels: %+v", apps)
	}
	if !slices.ContainsFunc(phoneThreads(state), func(thread phoneThread) bool { return thread.ID == workspace }) {
		t.Fatal("phone does not list the new thread")
	}
}

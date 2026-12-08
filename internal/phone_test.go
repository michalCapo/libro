package libro

import "testing"

// Phone cards name the project and branch as the desktop sidebar does.
func TestPhoneThreadLabel(t *testing.T) {
	state := &AppState{
		Projects: []Project{
			{Name: "app", Path: "/code/app", Label: "My app"},
			{Name: "app/feature", Path: "/code/app-feature", Virtual: true, ParentProject: "app"},
		},
		Threads: []Thread{{ID: "thread:1", Name: "Fix login", Project: "app"}, {ID: "thread:2", Name: "Notes"}},
	}
	for _, tc := range []struct{ id, title, project, branch, kind string }{
		{"", "General", "", "", ""},
		{"app/feature", "", "My app", "feature", "worktree"},
		{"thread:1", "Fix login", "My app", "", "thread"},
		{"thread:2", "Notes", "general", "", "thread"},
	} {
		item := phoneThread{ID: tc.id}
		phoneThreadLabel(state, &item, nil)
		if item.Title != tc.title || item.Project != tc.project || item.Branch != tc.branch || item.Kind != tc.kind {
			t.Errorf("%q: got %q %q %q %q, want %q %q %q %q", tc.id, item.Title, item.Project, item.Branch, item.Kind, tc.title, tc.project, tc.branch, tc.kind)
		}
	}
}

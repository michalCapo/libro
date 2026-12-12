package libro

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"libro/internal/components"
)

func finishFixture(t *testing.T) (*AppState, string, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(root, 0755); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		if _, err := worktreeGit(root, args...); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-b", "main")
	git("config", "user.name", "Test")
	git("config", "user.email", "test@example.invalid")
	git("config", "commit.gpgsign", "false")
	writeFinishFile(t, root, "file.txt", "original\n")
	git("add", ".")
	git("commit", "-m", "initial")
	branch := root + "-feature"
	if err := GitCreateWorktree(root, "feature", branch); err != nil {
		t.Fatal(err)
	}
	state := &AppState{ActiveProject: "repo/feature", Projects: []Project{{Name: "repo", Path: root, IsGitRepo: true}, {Name: "repo/feature", Path: branch, Virtual: true, ParentProject: "repo"}}}
	return state, root, branch
}

func writeFinishFile(t *testing.T, root, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}
func commitFinishFile(t *testing.T, root, name, content string) {
	t.Helper()
	writeFinishFile(t, root, name, content)
	if _, err := worktreeGit(root, "add", "--", name); err != nil {
		t.Fatal(err)
	}
	if _, err := worktreeGit(root, "commit", "-m", name); err != nil {
		t.Fatal(err)
	}
}

func TestFinishThreadMergeAndSquash(t *testing.T) {
	for _, method := range []string{"merge", "squash"} {
		t.Run(method, func(t *testing.T) {
			state, root, branch := finishFixture(t)
			commitFinishFile(t, branch, "one.txt", "one\n")
			commitFinishFile(t, branch, "two.txt", "two\n")
			info, err := inspectFinishThread(state, "repo/feature", "")
			if err != nil || info.Base != "main" || info.TargetPath != root || info.Blocker != "" || !strings.Contains(info.Summary, "one.txt") {
				t.Fatalf("preview: %+v %v", info, err)
			}
			if err := integrateFinishThread(info, method, "Combined change"); err != nil {
				t.Fatal(err)
			}
			if method == "squash" {
				count, err := worktreeGit(root, "rev-list", "--count", info.TargetHead+"..HEAD")
				if err != nil || count != "1" {
					t.Fatalf("squash created %q commits: %v", count, err)
				}
			}
			warning, err := removeFinishedWorktree(info, false)
			if err != nil || warning != "" {
				t.Fatalf("cleanup: %s %v", warning, err)
			}
			if _, err := os.Stat(branch); !os.IsNotExist(err) {
				t.Fatal("worktree remains")
			}
			if _, err := worktreeGit(root, "rev-parse", "--verify", "refs/heads/feature"); err == nil {
				t.Fatal("thread branch remains")
			}
			for _, name := range []string{"one.txt", "two.txt"} {
				if _, err := os.Stat(filepath.Join(root, name)); err != nil {
					t.Fatal("merged file missing", err)
				}
			}
		})
	}
}

func TestFinishThreadDirtyAndConflictPreserveWorktree(t *testing.T) {
	for _, kind := range []string{"source-dirty", "target-dirty", "conflict", "stale"} {
		t.Run(kind, func(t *testing.T) {
			state, root, branch := finishFixture(t)
			commitFinishFile(t, branch, "file.txt", "feature\n")
			if kind == "source-dirty" {
				writeFinishFile(t, branch, "untracked.txt", "unsaved")
			}
			if kind == "target-dirty" {
				writeFinishFile(t, root, "untracked.txt", "unsaved")
			}
			if kind == "conflict" {
				commitFinishFile(t, root, "file.txt", "main\n")
			}
			info, err := inspectFinishThread(state, "repo/feature", "")
			if err != nil {
				t.Fatal(err)
			}
			if kind == "target-dirty" && (len(info.TargetFiles) != 1 || info.TargetFiles[0].Path != "untracked.txt") {
				t.Fatalf("preview missed the destination's uncommitted file: %+v", info.TargetFiles)
			}
			if kind == "stale" {
				commitFinishFile(t, branch, "later.txt", "later\n")
			}
			if err := integrateFinishThread(info, "merge", ""); err == nil {
				t.Fatal("unsafe merge accepted")
			}
			if _, err := os.Stat(branch); err != nil {
				t.Fatal("thread removed on failure")
			}
			if kind == "conflict" && canMergeTree(root) {
				if !slices.Equal(info.Conflicts, []string{"file.txt"}) || !strings.HasPrefix(info.Summary, "Merge conflict expected in: file.txt") {
					t.Fatalf("preview missed the conflict: %+v", info)
				}
				// The conflict is found before the merge, so the destination stays untouched.
				if err := cleanFinishTarget(root); err != nil {
					t.Fatal("destination changed:", err)
				}
			} else if len(info.Conflicts) > 0 {
				t.Fatalf("unexpected conflicts: %v", info.Conflicts)
			}
		})
	}
}

func TestCleanFinishTargetFindsUnfinishedOperations(t *testing.T) {
	_, root, branch := finishFixture(t)
	for _, path := range []string{root, branch} {
		if err := cleanFinishTarget(path); err != nil {
			t.Fatal(err)
		}
		marker, err := worktreeGit(path, "rev-parse", "--git-path", "REVERT_HEAD")
		if err != nil {
			t.Fatal(err)
		}
		if !filepath.IsAbs(marker) {
			marker = filepath.Join(path, marker)
		}
		if err := os.WriteFile(marker, []byte("unfinished\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if cleanFinishTarget(path) == nil {
			t.Fatalf("an unfinished revert in %s was missed", path)
		}
	}
}

// canMergeTree reports whether Git can check a merge in memory (Git 2.38+).
func canMergeTree(root string) bool {
	_, err := worktreeGit(root, "merge-tree", "--write-tree", "HEAD", "HEAD")
	return err == nil
}

func TestFinishThreadConflictCheck(t *testing.T) {
	state, root, branch := finishFixture(t)
	if !canMergeTree(root) {
		t.Skip("git merge-tree --write-tree needs Git 2.38")
	}
	name := "súbor ä.txt"
	commitFinishFile(t, root, name, "base\n")
	if _, err := worktreeGit(branch, "merge", "--no-edit", "main"); err != nil {
		t.Fatal(err)
	}
	commitFinishFile(t, branch, name, "feature\n")
	commitFinishFile(t, root, name, "main\n")
	info, err := inspectFinishThread(state, "repo/feature", "")
	if err != nil || !slices.Equal(info.Conflicts, []string{name}) {
		t.Fatalf("conflicts %q: %v", info.Conflicts, err)
	}
	// A branch merge option can resolve the conflict, so the check steps aside.
	if _, err := worktreeGit(root, "config", "branch.main.mergeoptions", "-Xtheirs"); err != nil {
		t.Fatal(err)
	}
	if info, err = inspectFinishThread(state, "repo/feature", ""); err != nil || info.Conflicts != nil {
		t.Fatalf("conflicts with merge options %q: %v", info.Conflicts, err)
	}
}

func TestFinishThreadDefaultsExistingWorktreeToBaseBranch(t *testing.T) {
	state, root, _ := finishFixture(t)
	if _, err := worktreeGit(root, "config", "--unset", "branch.feature.libro-base"); err != nil {
		t.Fatal(err)
	}
	info, err := inspectFinishThread(state, "repo/feature", "")
	if err != nil || info.Base != "main" || info.Blocker != "" {
		t.Fatal("existing thread did not default to Base branch")
	}
	info, err = inspectFinishThread(state, "repo/feature", "main")
	if err != nil || info.Blocker != "" {
		t.Fatal("explicit destination rejected")
	}
	if info, err := inspectFinishThread(state, "repo", "main"); err != nil || !info.Checkout || info.Blocker == "" {
		t.Fatal("base project could be merged or removed")
	}
	state.Projects[0].Path = filepath.Join(root, "sub")
	if err := os.MkdirAll(state.Projects[0].Path, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := inspectFinishThread(state, "repo", ""); err == nil {
		t.Fatal("a project inside a repository could discard the whole repository")
	}
}

func TestFinishThreadCleanupRejectsNewChangesAndDiscardRemovesThem(t *testing.T) {
	state, _, branch := finishFixture(t)
	info, err := inspectFinishThread(state, "repo/feature", "")
	if err != nil {
		t.Fatal(err)
	}
	writeFinishFile(t, branch, "untracked.txt", "unsaved")
	if _, err := removeFinishedWorktree(info, false); err == nil {
		t.Fatal("cleanup removed new uncommitted files")
	}
	if _, err := removeFinishedWorktree(info, true); err != nil {
		t.Fatal(err)
	}
	if _, err := worktreeGit(info.Root, "rev-parse", "--verify", "refs/heads/feature"); err == nil {
		t.Fatal("discard kept the thread branch")
	}
}

func TestDiscardCheckoutThreadKeepsBranchCommitsAndIgnoredFiles(t *testing.T) {
	state, root, _ := finishFixture(t)
	oldSM, oldTM := sm, tm
	sm, tm = NewStateManager(), components.NewTerminalManager()
	t.Cleanup(func() { tm.StopAll(); sm, tm = oldSM, oldTM })
	sm.states["discard"] = state
	state.ActiveProject = "repo"
	commitFinishFile(t, root, ".gitignore", "ignored.txt\n")
	writeFinishFile(t, root, "file.txt", "changed\n")
	writeFinishFile(t, root, "new.txt", "new\n")
	writeFinishFile(t, root, "ignored.txt", "keep\n")
	writeFinishFile(t, root, ".gitignore", "ignored.txt\nlocal.txt\n")
	writeFinishFile(t, root, "local.txt", "keep\n")
	info, err := inspectFinishThread(state, "repo", "")
	if err != nil {
		t.Fatal(err)
	}
	if !info.Checkout || info.Branch != "main" || info.Dirty == "" {
		t.Fatalf("checkout thread preview = %+v", info)
	}
	if _, err := discardCheckoutThread("discard", info); err != nil {
		t.Fatal(err)
	}
	if status, _ := worktreeGit(root, "status", "--porcelain=v1", "--untracked-files=all"); status != "?? local.txt" {
		t.Fatalf("discard kept changes: %q", status)
	}
	for _, name := range []string{"ignored.txt", "local.txt"} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Fatal("discard removed an ignored file: " + name)
		}
	}
	if head, _ := worktreeGit(root, "rev-parse", "HEAD"); head != info.SourceHead || GitCurrentBranch(root) != "main" {
		t.Fatal("discard changed the branch or its commits")
	}
	if !state.closedWorkspaces["repo"] {
		t.Fatal("discard kept the thread open")
	}
}

func TestFinishThreadCleanupPreservesSharedApplication(t *testing.T) {
	state, root, branch := finishFixture(t)
	oldSM, oldTM := sm, tm
	sm, tm = NewStateManager(), components.NewTerminalManager()
	t.Cleanup(func() { tm.StopAll(); sm, tm = oldSM, oldTM })
	sm.states["finish"] = state
	state.Apps = []Application{{ID: "shared", PluginID: "project-command", Dock: "bottom", ApplicationPath: root}, {ID: "local", PluginID: "codex", Dock: "center"}}
	commitFinishFile(t, branch, "done.txt", "done\n")
	info, err := inspectFinishThread(state, "repo/feature", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := integrateFinishThread(info, "merge", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := cleanupFinishedThread("finish", info, false, false); err != nil {
		t.Fatal(err)
	}
	if state.ActiveProject != "repo" || len(state.Projects) != 1 || len(state.Apps) != 1 || state.Apps[0].ID != "shared" {
		t.Fatalf("cleanup lost shared process or kept thread: %+v", state)
	}
}

func TestThreadControlFinishesOnlyTheCallersThread(t *testing.T) {
	state, root, branch := finishFixture(t)
	oldSM, oldTM := sm, tm
	sm, tm = NewStateManager(), components.NewTerminalManager()
	t.Cleanup(func() { tm.StopAll(); sm, tm = oldSM, oldTM })
	sm.states["finish"] = state
	child := filepath.Join(t.TempDir(), "repo-qa")
	state.Threads = []Thread{{Managed: true, ID: "thread:qa", Project: "repo", Path: child}}
	if _, err := lockedControlThread(child, threadCommand{Action: "discard"}); err == nil {
		t.Fatal("a QA child finished its parent project")
	}
	commitFinishFile(t, branch, "done.txt", "done\n")
	preview, err := lockedControlThread(branch, threadCommand{Action: "preview"})
	if err != nil {
		t.Fatal(err)
	}
	info := preview.(worktreeFinishPreview)
	if _, err := lockedControlThread(branch, threadCommand{Action: "merge", SourceHead: info.SourceHead, TargetHead: "stale"}); err == nil {
		t.Fatal("merged without a current preview")
	}
	if _, err := lockedControlThread(branch, threadCommand{Action: "merge", SourceHead: info.SourceHead, TargetHead: info.TargetHead}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "done.txt")); err != nil {
		t.Fatal("merge did not land", err)
	}
}

func TestAgentMergeKeepsThreadUntilUserRemovesIt(t *testing.T) {
	state, root, branch := finishFixture(t)
	oldSM, oldTM := sm, tm
	sm, tm = NewStateManager(), components.NewTerminalManager()
	t.Cleanup(func() { tm.StopAll(); sm, tm = oldSM, oldTM })
	sm.states["finish"] = state
	commitFinishFile(t, branch, "done.txt", "done\n")
	preview := func() worktreeFinishPreview {
		t.Helper()
		info, err := lockedControlThread(branch, threadCommand{Action: "preview"})
		if err != nil {
			t.Fatal(err)
		}
		return info.(worktreeFinishPreview)
	}
	userRemoves := func() error {
		t.Helper()
		info := preview()
		worktreeFinishMu.Lock()
		defer worktreeFinishMu.Unlock()
		backendActionMu.Lock()
		defer backendActionMu.Unlock()
		_, _, _, _, err := finishThread("finish", info, "cleanup", info.SourceHead, "", "", "", false)
		return err
	}
	info := preview()
	if info.MergedBase != "" || userRemoves() == nil {
		t.Fatal("an unmerged thread could be removed as merged")
	}
	result, err := lockedControlThread(branch, threadCommand{Action: "merge", SourceHead: info.SourceHead, TargetHead: info.TargetHead})
	if err != nil || result.(map[string]string)["targetPath"] != root {
		t.Fatalf("merge: %v %v", result, err)
	}
	if _, err := os.Stat(filepath.Join(root, "done.txt")); err != nil {
		t.Fatal("merge did not land", err)
	}
	if _, err := os.Stat(branch); err != nil || state.ActiveProject != "repo/feature" {
		t.Fatalf("merge closed the thread: %v %s", err, state.ActiveProject)
	}
	if _, err := lockedControlThread(branch, threadCommand{Action: "cleanup", SourceHead: info.SourceHead}); err == nil {
		t.Fatal("an agent removed the merged thread")
	}
	if preview().MergedBase != "main" {
		t.Fatal("a merged thread was not reported as merged")
	}
	if _, err := worktreeGit(root, "worktree", "lock", branch); err != nil {
		t.Fatal(err)
	}
	if userRemoves() == nil || state.ActiveProject != "repo/feature" {
		t.Fatalf("a locked worktree still stopped the thread, on %s", state.ActiveProject)
	}
	if _, err := worktreeGit(root, "worktree", "unlock", branch); err != nil {
		t.Fatal(err)
	}
	merged, err := worktreeGit(root, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := worktreeGit(root, "reset", "--hard", info.TargetHead); err != nil {
		t.Fatal(err)
	}
	if preview().MergedBase != "" || userRemoves() == nil {
		t.Fatal("removal allowed after the destination dropped the merge")
	}
	if _, err := worktreeGit(root, "reset", "--hard", merged); err != nil {
		t.Fatal(err)
	}
	writeFinishFile(t, branch, "draft.txt", "draft\n")
	if preview().MergedBase != "" || userRemoves() == nil {
		t.Fatal("removal allowed with uncommitted changes")
	}
	if err := os.Remove(filepath.Join(branch, "draft.txt")); err != nil {
		t.Fatal(err)
	}
	// Delivery may commit on the destination, for example a release version bump.
	commitFinishFile(t, root, "VERSION", "1\n")
	commitFinishFile(t, branch, "later.txt", "later\n")
	if preview().MergedBase != "" || userRemoves() == nil {
		t.Fatal("removal dropped a commit made after the merge")
	}
	if _, err := worktreeGit(branch, "reset", "--hard", "HEAD~1"); err != nil {
		t.Fatal(err)
	}
	if err := userRemoves(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(branch); !os.IsNotExist(err) {
		t.Fatal("removal kept the worktree")
	}
	if _, err := worktreeGit(root, "rev-parse", "--verify", "refs/heads/feature"); err == nil {
		t.Fatal("removal kept the thread branch")
	}
}

func TestAgentRepeatedSquashIsNotMergedAgain(t *testing.T) {
	state, root, branch := finishFixture(t)
	oldSM, oldTM := sm, tm
	sm, tm = NewStateManager(), components.NewTerminalManager()
	t.Cleanup(func() { tm.StopAll(); sm, tm = oldSM, oldTM })
	sm.states["finish"] = state
	commitFinishFile(t, branch, "file.txt", "thread\n")
	squash := func() error {
		t.Helper()
		info, err := lockedControlThread(branch, threadCommand{Action: "preview"})
		if err != nil {
			t.Fatal(err)
		}
		preview := info.(worktreeFinishPreview)
		_, err = lockedControlThread(branch, threadCommand{Action: "squash", SourceHead: preview.SourceHead, TargetHead: preview.TargetHead})
		return err
	}
	if err := squash(); err != nil {
		t.Fatal(err)
	}
	// Repeating the squash would conflict with this change on the same line.
	commitFinishFile(t, root, "file.txt", "destination\n")
	if err := squash(); err != nil {
		t.Fatal(err)
	}
}

func TestAgentMergeRemembersItsDestination(t *testing.T) {
	state, root, branch := finishFixture(t)
	oldSM, oldTM := sm, tm
	sm, tm = NewStateManager(), components.NewTerminalManager()
	t.Cleanup(func() { tm.StopAll(); sm, tm = oldSM, oldTM })
	sm.states["finish"] = state
	if err := GitCreateWorktree(root, "release", root+"-release"); err != nil {
		t.Fatal(err)
	}
	commitFinishFile(t, branch, "done.txt", "done\n")
	merge := func(base string) worktreeFinishPreview {
		t.Helper()
		preview, err := lockedControlThread(branch, threadCommand{Action: "preview", Base: base})
		if err != nil {
			t.Fatal(err)
		}
		info := preview.(worktreeFinishPreview)
		if _, err := lockedControlThread(branch, threadCommand{Action: "merge", Base: base, SourceHead: info.SourceHead, TargetHead: info.TargetHead}); err != nil {
			t.Fatal(err)
		}
		preview, err = lockedControlThread(branch, threadCommand{Action: "preview"})
		if err != nil {
			t.Fatal(err)
		}
		return preview.(worktreeFinishPreview)
	}
	if info := merge("release"); info.Base != "main" || info.MergedBase != "release" {
		t.Fatalf("merge into release was forgotten: %+v", info)
	}
	if info := merge("main"); info.MergedBase != "main" {
		t.Fatalf("second destination: %+v", info)
	}
	if _, err := os.Stat(filepath.Join(root, "done.txt")); err != nil {
		t.Fatal("an earlier merge to another branch skipped this one", err)
	}
}

func TestCloseThreadKeepsSharedApplicationRunning(t *testing.T) {
	for _, hidden := range []bool{false, true} {
		state, root, _ := finishFixture(t)
		oldSM, oldTM := sm, tm
		sm, tm = NewStateManager(), components.NewTerminalManager()
		t.Cleanup(func() { tm.StopAll(); sm, tm = oldSM, oldTM })
		sm.states["finish"] = state
		apps := []Application{{ID: "shared", PluginID: "project-command", Dock: "bottom", ApplicationPath: root}, {ID: "local", PluginID: "codex", Dock: "center"}}
		if hidden {
			state.ActiveProject = "repo"
			state.snapshots = map[string]*projectSnapshot{"repo/feature": {Apps: apps}}
		} else {
			state.Apps = apps
		}
		if _, err := closeWorkspace("finish", "repo/feature"); err != nil {
			t.Fatal(err)
		}
		if !state.closedWorkspaces["repo/feature"] {
			t.Fatal("the thread stayed open")
		}
		if len(state.Apps) != 1 || state.Apps[0].ID != "shared" || state.ActiveProject != "repo" {
			t.Fatalf("hidden %v lost the shared application: %+v on %s", hidden, state.Apps, state.ActiveProject)
		}
	}
}

func TestCloseThreadWithOwnTerminalKeepsTheView(t *testing.T) {
	state, _, _ := finishFixture(t)
	oldSM, oldTM := sm, tm
	sm, tm = NewStateManager(), components.NewTerminalManager()
	t.Cleanup(func() { tm.StopAll(); sm, tm = oldSM, oldTM })
	sm.states["finish"] = state
	state.Apps = []Application{{ID: "terminal", Dock: "bottom"}, {ID: "local", PluginID: "codex", Dock: "center"}}
	if _, err := closeWorkspace("finish", "repo/feature"); err != nil {
		t.Fatal(err)
	}
	if len(state.Apps) != 0 || state.ActiveProject != "repo/feature" {
		t.Fatalf("a worktree's own terminal survived or moved the view: %+v on %s", state.Apps, state.ActiveProject)
	}
}

func TestThreadControlCloseKeepsWorktree(t *testing.T) {
	state, _, branch := finishFixture(t)
	oldSM, oldTM := sm, tm
	sm, tm = NewStateManager(), components.NewTerminalManager()
	t.Cleanup(func() { tm.StopAll(); sm, tm = oldSM, oldTM })
	sm.states["finish"] = state
	writeFinishFile(t, branch, "draft.txt", "draft\n")
	if _, err := lockedControlThread(branch, threadCommand{Action: "close"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(branch, "draft.txt")); err != nil || !state.closedWorkspaces["repo/feature"] {
		t.Fatalf("close lost work or kept the thread open: %v", err)
	}
}

func TestFinishPRRepositoryUsesOriginHostAndOwner(t *testing.T) {
	for _, remote := range []string{"git@github.com:owner/repo.git", "ssh://git@github.com/owner/repo.git", "https://github.com/owner/repo.git"} {
		got, err := finishPRRepository(remote)
		if err != nil || got != "github.com/owner/repo" {
			t.Fatalf("origin %q: %q %v", remote, got, err)
		}
	}
	for _, remote := range []string{"/local/repo", "file:///local/repo", "https://github.com/"} {
		if _, err := finishPRRepository(remote); err == nil {
			t.Fatal("accepted unsupported origin")
		}
	}
}

func TestFinishThreadFailedSquashCommitKeepsStagedChanges(t *testing.T) {
	state, root, branch := finishFixture(t)
	commitFinishFile(t, branch, "change.txt", "change\n")
	info, err := inspectFinishThread(state, "repo/feature", "")
	if err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(root, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := integrateFinishThread(info, "squash", "Combined change"); err == nil {
		t.Fatal("failed commit reported success")
	}
	head, err := worktreeGit(root, "rev-parse", "HEAD")
	if err != nil || head != info.TargetHead {
		t.Fatal("failed commit changed destination HEAD")
	}
	staged, err := worktreeGit(root, "diff", "--cached", "--name-only")
	if err != nil || !strings.Contains(staged, "change.txt") {
		t.Fatal("failed commit lost staged changes")
	}
	if _, err := os.Stat(branch); err != nil {
		t.Fatal("failed commit removed worktree")
	}
}

func TestFinishThreadLockedWorktreeSurvivesCleanupFailure(t *testing.T) {
	state, root, branch := finishFixture(t)
	info, err := inspectFinishThread(state, "repo/feature", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := worktreeGit(root, "worktree", "lock", branch); err != nil {
		t.Fatal(err)
	}
	if _, err := removeFinishedWorktree(info, false); err == nil {
		t.Fatal("locked worktree was removed")
	}
	if _, err := os.Stat(branch); err != nil {
		t.Fatal("cleanup failure removed worktree")
	}
	if _, err := worktreeGit(root, "rev-parse", "--verify", "refs/heads/feature"); err != nil {
		t.Fatal("cleanup failure deleted branch")
	}
}

func TestFinishPRPushesReviewedCommitAndKeepsThread(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX command stubs")
	}
	dir := t.TempDir()
	gitLog, ghLog := filepath.Join(dir, "git-args"), filepath.Join(dir, "gh-args")
	t.Setenv("LIBRO_TEST_GIT_ARGS", gitLog)
	t.Setenv("LIBRO_TEST_GH_ARGS", ghLog)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	gitStub := `#!/bin/sh
case "$3" in
 status) exit 0;;
 rev-parse) printf '%s\n' '/nonexistent-libro-test-operation';;
 remote) printf '%s\n' 'git@github.com:owner/repo.git';;
 push) printf '%s\n' "$@" > "$LIBRO_TEST_GIT_ARGS";;
 *) exit 1;;
esac
`
	ghStub := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$LIBRO_TEST_GH_ARGS\"\nprintf '%s\\n' 'https://github.com/owner/repo/pull/1'\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(gitStub), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(ghStub), 0755); err != nil {
		t.Fatal(err)
	}
	writeFinishFile(t, dir, "keep.txt", "keep")
	info := worktreeFinishPreview{Path: dir, Base: "main", Branch: "feature", SourceHead: "reviewed-commit", TargetHead: "target"}
	url, err := createFinishPR(info, "Review this", "Description")
	if err != nil || url != "https://github.com/owner/repo/pull/1" {
		t.Fatalf("PR result: %q %v", url, err)
	}
	args, err := os.ReadFile(gitLog)
	if err != nil || !strings.Contains(string(args), "origin\nreviewed-commit:refs/heads/feature") {
		t.Fatal("push did not use the reviewed commit")
	}
	args, err = os.ReadFile(ghLog)
	if err != nil || !strings.Contains(string(args), "--repo\ngithub.com/owner/repo\n--draft\n--base\nmain\n--head\nfeature") {
		t.Fatal("PR did not use the same origin and reviewed branches")
	}
	if _, err := os.Stat(filepath.Join(dir, "keep.txt")); err != nil {
		t.Fatal("PR removed thread files")
	}
}

func TestFinishThreadRecordedSourceTakesPrecedence(t *testing.T) {
	state, root, _ := finishFixture(t)
	if _, err := worktreeGit(root, "checkout", "-b", "other"); err != nil {
		t.Fatal(err)
	}
	info, err := inspectFinishThread(state, "repo/feature", "")
	if err != nil || info.Base != "main" {
		t.Fatal("original branch was replaced by Base's current branch")
	}
	info, err = inspectFinishThread(state, "repo/feature", "other")
	if err != nil || info.Base != "other" {
		t.Fatal("explicit destination was ignored")
	}
}

// lockedControlThread takes the locks the backend control command holds.
func lockedControlThread(scope string, args threadCommand) (any, error) {
	worktreeFinishMu.Lock()
	defer worktreeFinishMu.Unlock()
	backendActionMu.Lock()
	defer backendActionMu.Unlock()
	_, result, err := controlThread("finish", scope, args)
	return result, err
}

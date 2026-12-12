package libro

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	r "github.com/michalCapo/g-sui/ui"
)

var worktreeFinishMu sync.Mutex

func worktreeGit(path string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", path}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_EDITOR=true")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %s (%w)", args[0], strings.TrimSpace(string(out)), err)
	}
	return strings.TrimSpace(string(out)), nil
}

type worktreeFinishPreview struct {
	Name       string   `json:"name"`
	Branch     string   `json:"branch"`
	Base       string   `json:"base"`
	Branches   []string `json:"branches"`
	SourceHead string   `json:"sourceHead"`
	TargetHead string   `json:"targetHead"`
	TargetPath string   `json:"targetPath"`
	Summary    string   `json:"summary"`
	Dirty      string   `json:"dirty"`
	// DirtyFiles and TargetFiles list the uncommitted files of the thread and of the destination checkout.
	DirtyFiles  []repoChange `json:"dirtyFiles,omitempty"`
	TargetFiles []repoChange `json:"targetFiles,omitempty"`
	Blocker     string       `json:"blocker"`
	// Conflicts lists the files a merge of the two heads would leave conflicted.
	Conflicts []string `json:"conflicts,omitempty"`
	Path      string   `json:"-"`
	Root      string   `json:"-"`
	Parent    string   `json:"-"`
	// Checkout marks a thread on the project's own checkout; it can only discard changes.
	Checkout bool `json:"checkout"`
	// MergedBase names the branch holding this clean thread's current commit after
	// an agent merged it; nothing is lost by removing the thread. Otherwise empty.
	MergedBase string `json:"mergedBase"`
}

func inspectFinishThread(state *AppState, name, base string) (worktreeFinishPreview, error) {
	info := worktreeFinishPreview{Name: name}
	// Resolve from Git's worktree list, never from a client-supplied disk path.
	for _, project := range state.Projects {
		if project.Virtual {
			continue
		}
		trees, err := GitListWorktrees(project.Path)
		if err != nil {
			continue
		}
		for _, tree := range trees {
			if tree.IsBare || tree.Branch == "(detached)" || agentWorktree(tree.Path) || applicationPath(tree.Path) == applicationPath(project.Path) || project.Name+"/"+tree.Branch != name {
				continue
			}
			info.Branch, info.Path, info.Root, info.Parent = tree.Branch, tree.Path, project.Path, project.Name
		}
	}
	if info.Path == "" {
		for _, project := range state.Projects {
			// Only a repository root, so a discard never reaches files outside the project.
			if !project.Virtual && project.Name == name && GitIsRepo(project.Path) {
				if branch := GitCurrentBranch(project.Path); branch != "" {
					info.Branch, info.Path, info.Root, info.Parent, info.Checkout = branch, project.Path, project.Path, project.Name, true
				}
			}
		}
	}
	if info.Path == "" {
		return info, fmt.Errorf("choose a project thread on a Git branch")
	}
	var err error
	info.SourceHead, err = worktreeGit(info.Path, "rev-parse", "HEAD")
	if err != nil {
		return info, err
	}
	info.Dirty, err = worktreeGit(info.Path, "status", "--porcelain=v1", "--untracked-files=all")
	if err != nil {
		return info, err
	}
	if info.Dirty != "" {
		info.DirtyFiles, _ = worktreeEntries(info.Path)
	}
	if info.Checkout {
		info.Blocker = "Merge, squash and pull requests need a thread with its own worktree."
		return info, nil
	}
	info.Branches, err = GitListBranches(info.Root)
	if err != nil {
		return info, err
	}
	info.Branches = slices.DeleteFunc(info.Branches, func(branch string) bool { return branch == info.Branch })
	if base == "" {
		base, _ = worktreeGit(info.Root, "config", "--get", "branch."+info.Branch+".libro-base")
		if base == "" {
			// Older threads predate source-branch tracking; default to Base's branch.
			base = GitCurrentBranch(info.Root)
		}
	}
	info.Base = base
	if base == "" {
		info.Blocker = "Choose a destination branch. This worktree has no recorded source branch."
		return info, nil
	}
	if !slices.Contains(info.Branches, base) {
		info.Blocker = "The destination branch no longer exists. Choose another branch."
		return info, nil
	}
	info.TargetHead, err = worktreeGit(info.Root, "rev-parse", "refs/heads/"+base)
	if err != nil {
		return info, err
	}
	trees, err := GitListWorktrees(info.Root)
	if err != nil {
		return info, err
	}
	for _, tree := range trees {
		if tree.Branch == base {
			info.TargetPath = tree.Path
			break
		}
	}
	if info.TargetPath != "" {
		// A failed check leaves it empty; cleanFinishTarget still blocks the merge.
		info.TargetFiles, _ = worktreeEntries(info.TargetPath)
	}
	stats, err := worktreeGit(info.Root, "diff", "--stat", info.TargetHead+"..."+info.SourceHead, "--")
	if err != nil {
		return info, err
	}
	commits, err := worktreeGit(info.Root, "log", "-20", "--oneline", info.TargetHead+".."+info.SourceHead, "--")
	if err != nil {
		return info, err
	}
	info.Summary = strings.TrimSpace(commits + "\n\n" + stats)
	// A failed check leaves Conflicts empty; the merge itself still stops on a conflict.
	// The merge runs in the destination checkout, so its config decides.
	if info.TargetPath != "" {
		info.Conflicts, _ = finishConflicts(info.TargetPath, info.Base, info.TargetHead, info.SourceHead)
	}
	if len(info.Conflicts) > 0 {
		info.Summary = "Merge conflict expected in: " + strings.Join(info.Conflicts, ", ") + "\n\n" + info.Summary
	}
	if len(info.Summary) > 16000 {
		info.Summary = info.Summary[:16000] + "\n…"
	}
	info.MergedBase, _ = checkThreadMerged(info)
	if info.Dirty != "" {
		info.Blocker = "Commit or stash this thread's changes before finishing."
	} else if info.TargetPath == "" {
		info.Blocker = "Check out the destination branch in a separate worktree before a local merge."
	} else if err := cleanFinishTarget(info.TargetPath); err != nil {
		info.Blocker = err.Error()
	}
	return info, nil
}

// finishConflicts merges the two commits in memory, without touching any
// worktree, and returns the conflicted paths. Git exits 1 when there are conflicts.
// It returns nothing when it cannot predict the real merge: branch merge options
// (e.g. -Xours) and custom merge drivers can resolve what the plain check cannot,
// and Git before 2.38 lacks --write-tree. The merge itself still stops on a conflict.
func finishConflicts(root, base, target, source string) ([]string, error) {
	if options, _ := worktreeGit(root, "config", "--get", "branch."+base+".mergeoptions"); options != "" {
		return nil, nil
	}
	if drivers, _ := worktreeGit(root, "config", "--get-regexp", `^merge\..*\.driver$`); drivers != "" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", root, "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", target, source).Output()
	if err == nil {
		return nil, nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		return nil, err
	}
	// The tree of the merge result comes first; each conflicted path follows, unquoted and NUL-ended.
	fields := strings.Split(string(out), "\x00")
	paths := slices.Compact(slices.DeleteFunc(fields[1:], func(path string) bool { return path == "" }))
	if len(paths) == 0 {
		// Some conflicts, such as a directory rename, list no path.
		paths = []string{"(paths not listed by Git)"}
	}
	return paths, nil
}

func cleanFinishTarget(path string) error {
	status, err := worktreeGit(path, "status", "--porcelain=v1", "--untracked-files=all")
	if err != nil {
		return err
	}
	if status != "" {
		return fmt.Errorf("the worktree at %s has uncommitted changes; commit or stash them first", path)
	}
	// One Git call names every marker of an unfinished operation, one per line.
	args := []string{"rev-parse"}
	for _, marker := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply"} {
		args = append(args, "--git-path", marker)
	}
	locations, err := worktreeGit(path, args...)
	if err != nil {
		return err
	}
	for location := range strings.Lines(locations) {
		location = strings.TrimSpace(location)
		if !filepath.IsAbs(location) {
			location = filepath.Join(path, location)
		}
		if _, err := os.Stat(location); err == nil {
			return fmt.Errorf("finish or abort the Git operation in %s first", path)
		}
	}
	return nil
}

// Local integration never resets a conflicted checkout or forces worktree removal.
func integrateFinishThread(info worktreeFinishPreview, method, message string) error {
	if info.Blocker != "" {
		return fmt.Errorf("%s", info.Blocker)
	}
	if method != "merge" && method != "squash" {
		return fmt.Errorf("unknown merge method")
	}
	head, err := worktreeGit(info.TargetPath, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	source, err := worktreeGit(info.Path, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if head != info.TargetHead || source != info.SourceHead || GitCurrentBranch(info.TargetPath) != info.Base {
		return fmt.Errorf("the branches changed; refresh the preview")
	}
	if err := cleanFinishTarget(info.TargetPath); err != nil {
		return err
	}
	if err := cleanFinishTarget(info.Path); err != nil {
		return err
	}
	if len(info.Conflicts) > 0 {
		return fmt.Errorf("merging would conflict in %s; %s was not changed. Merge %s into the thread, resolve the conflicts, commit, and preview again", strings.Join(info.Conflicts, ", "), info.TargetPath, info.Base)
	}
	args := []string{"merge", "--no-edit", "--no-autostash"}
	if method == "squash" {
		args = append(args, "--squash")
	}
	args = append(args, "--", info.SourceHead)
	if _, err := worktreeGit(info.TargetPath, args...); err != nil {
		return fmt.Errorf("merge did not finish in %s. Resolve or abort it there; the thread was kept. %w", info.TargetPath, err)
	}
	if method == "squash" {
		changes, err := worktreeGit(info.TargetPath, "diff", "--cached", "--name-only")
		if err != nil {
			return err
		}
		if changes != "" {
			if strings.TrimSpace(message) == "" {
				message = "Squash " + info.Branch
			}
			if _, err := worktreeGit(info.TargetPath, "commit", "-m", message); err != nil {
				return fmt.Errorf("squash changes remain staged in %s; the thread was kept. %w", info.TargetPath, err)
			}
		}
	}
	return nil
}

func removeFinishedWorktree(info worktreeFinishPreview, discard bool) (string, error) {
	head, err := worktreeGit(info.Path, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	if head != info.SourceHead {
		return "", fmt.Errorf("the thread changed while finishing; review it again before cleanup")
	}
	if !discard {
		status, err := worktreeGit(info.Path, "status", "--porcelain=v1", "--untracked-files=all")
		if err != nil {
			return "", err
		}
		if status != "" {
			return "", fmt.Errorf("the thread gained uncommitted changes; it was kept")
		}
	}
	defer forgetProjectGitInfo(info.Root)
	args := []string{"worktree", "remove"}
	if discard {
		args = append(args, "--force")
	}
	args = append(args, "--", info.Path)
	// The key resolves symbolic links, so it is taken while the worktree exists.
	task := applicationPath(info.Path)
	if _, err := worktreeGit(info.Root, args...); err != nil {
		return "", fmt.Errorf("worktree cleanup failed; the thread was kept: %w", err)
	}
	_ = saveWorktreeTitle(info.Path, "")
	removeThreadTask(task)
	trees, err := GitListWorktrees(info.Root)
	if err != nil {
		return "Worktree removed; branch kept because its worktree status could not be checked.", nil
	}
	for _, tree := range trees {
		if tree.Branch == info.Branch {
			return "Worktree removed; branch kept because another worktree uses it.", nil
		}
	}
	// Compare-and-delete only the reviewed commit, including after a squash.
	if _, err := worktreeGit(info.Root, "update-ref", "-d", "refs/heads/"+info.Branch, info.SourceHead); err != nil {
		return "Worktree removed, but branch deletion failed: " + err.Error(), nil
	}
	_, _ = worktreeGit(info.Root, "config", "--remove-section", "branch."+info.Branch)
	return "", nil
}

func createFinishPR(info worktreeFinishPreview, title, body string) (string, error) {
	if info.Dirty != "" || info.TargetHead == "" {
		return "", fmt.Errorf("commit this thread's changes and choose a destination branch first")
	}
	if _, err := exec.LookPath("gh"); err != nil {
		return "", fmt.Errorf("install GitHub CLI (gh) and run gh auth login to create a draft PR")
	}
	if strings.TrimSpace(title) == "" {
		return "", fmt.Errorf("enter a pull request title")
	}
	if err := cleanFinishTarget(info.Path); err != nil {
		return "", err
	}
	remote, err := worktreeGit(info.Path, "remote", "get-url", "--push", "origin")
	if err != nil {
		return "", err
	}
	repository, err := finishPRRepository(remote)
	if err != nil {
		return "", err
	}
	if _, err := worktreeGit(info.Path, "push", "origin", info.SourceHead+":refs/heads/"+info.Branch); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", "pr", "create", "--repo", repository, "--draft", "--base", info.Base, "--head", info.Branch, "--title", title, "--body", body)
	cmd.Dir = info.Path
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("branch pushed, but PR creation failed; the thread was kept: %s", strings.TrimSpace(string(output)))
	}
	return strings.TrimSpace(string(output)), nil
}

// Pin PR creation to the same origin that received the push, even in forks.
func finishPRRepository(remote string) (string, error) {
	if !strings.Contains(remote, "://") && strings.Contains(remote, "@") {
		remote = "ssh://" + strings.Replace(remote, ":", "/", 1)
	}
	parsed, err := url.Parse(remote)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http" && parsed.Scheme != "ssh") {
		return "", fmt.Errorf("origin must be a GitHub HTTPS or SSH remote to create a PR")
	}
	path := strings.TrimSuffix(strings.Trim(parsed.Path, "/"), ".git")
	if len(strings.Split(path, "/")) != 2 {
		return "", fmt.Errorf("origin must identify a GitHub owner and repository")
	}
	return parsed.Host + "/" + path, nil
}

// finishPreviewReply shows what finishing the thread would do.
// The caller holds backendActionMu; Git runs without it.
func finishPreviewReply(sid, name, base string) map[string]any {
	info, err := inspectThreadUnlocked(sid, name, base)
	reply := map[string]any{"info": info}
	if err != nil {
		reply["error"] = err.Error()
	} else if len(info.Conflicts) > 0 && info.Blocker == "" {
		// A known conflict is offered to the thread's agent before any merge is tried.
		reply["agentMerge"] = mergeAgentRequest(sid, info, "")
	}
	return reply
}

func registerFinishThreadActions(app *r.App) {
	registerWorkspaceAction(app, "thread.finish.preview", func(_ *r.Context, in actionThreadFinishPreviewInput) (r.Result, error) {
		return clientScript("libroWorkspace.finishThreadPreview(props[0],props[1]);", in.Request, finishPreviewReply(inputSID(in.SID), in.Name, in.Base)), nil
	})
	registerSerialAction(app, "thread.finish", &worktreeFinishMu, func(_ *r.Context, in actionThreadFinishInput) (r.Result, error) {
		sid := inputSID(in.SID)
		name := in.Name
		base := in.Base
		method := in.Method
		sourceHead := in.SourceHead
		targetHead := in.TargetHead
		message := in.Message
		body := in.Body
		var agentMerge map[string]string
		finish := func(err error, warning, url string) r.Result {
			reply := map[string]any{"warning": warning, "url": url, "agentMerge": agentMerge}
			if err != nil {
				reply["error"] = err.Error()
			}
			return clientScript("libroWorkspace.finishThreadResult(props[0],props[1]);", name, reply)
		}
		info, err := inspectThreadUnlocked(sid, name, base)
		if err != nil {
			return finish(err, "", ""), nil
		}
		js, warning, url, conflict, err := finishThread(sid, info, method, sourceHead, targetHead, message, body, false)
		if conflict {
			agentMerge = mergeAgentRequest(sid, info, method)
		}
		return r.Merge(js, finish(err, warning, url)), nil
	})
}

// inspectThreadUnlocked inspects a thread without holding backendActionMu, which the caller holds.
func inspectThreadUnlocked(sid, name, base string) (info worktreeFinishPreview, err error) {
	state := gitProjects(sid)
	withoutActionLock(func() { info, err = inspectFinishThread(state, name, base) })
	return info, err
}

// finishThread runs a reviewed finish. Conflict reports a failed local merge,
// which leaves the thread open. The caller holds worktreeFinishMu, then
// backendActionMu, which the slow Git and gh steps release.
// KeepOpen merges without cleanup, for agents: the user later removes the thread
// with method cleanup, which works only while it is still that commit.
func finishThread(sid string, info worktreeFinishPreview, method, sourceHead, targetHead, message, body string, keepOpen bool) (js r.Result, warning, url string, conflict bool, err error) {
	return finishThreadMode(sid, info, method, sourceHead, targetHead, message, body, keepOpen, false)
}

func finishThreadMode(sid string, info worktreeFinishPreview, method, sourceHead, targetHead, message, body string, keepOpen, preserveOther bool) (js r.Result, warning, url string, conflict bool, err error) {
	if sourceHead != info.SourceHead || method != "discard" && method != "cleanup" && targetHead != info.TargetHead {
		return js, "", "", false, fmt.Errorf("the branches changed; refresh the preview and review again")
	}
	if info.Checkout {
		if method != "discard" {
			return js, "", "", false, fmt.Errorf("%s", info.Blocker)
		}
		js, err = discardCheckoutThread(sid, info)
		return js, "", "", false, err
	}
	if method == "pr" {
		withoutActionLock(func() { url, err = createFinishPR(info, message, body) })
		return js, "", url, false, err
	}
	if method == "cleanup" {
		if _, err := checkThreadMerged(info); err != nil {
			return js, "", "", false, err
		}
		// Git refuses to remove a locked worktree, so report it while the panels still run.
		if locked, err := worktreeGit(info.Path, "rev-parse", "--path-format=absolute", "--git-path", "locked"); err == nil {
			if _, err := os.Stat(locked); err == nil {
				return js, "", "", false, fmt.Errorf("this worktree is locked; unlock it with git worktree unlock first")
			}
		}
	} else if method != "discard" {
		withoutActionLock(func() { err = integrateFinishThread(info, method, message) })
		if err != nil {
			return js, "", "", true, err
		}
		if keepOpen {
			var result string
			if result, err = worktreeGit(info.TargetPath, "rev-parse", "HEAD"); err == nil {
				_, err = worktreeGit(info.Root, "config", threadMergedKey(info), info.SourceHead+" "+result+" "+info.Base)
			}
			return js, "", "", false, err
		}
	}
	js, warning, err = cleanupFinishedThread(sid, info, method == "discard", preserveOther)
	return js, warning, "", false, err
}

// threadMergedKey records "<thread commit> <destination commit after the merge> <destination branch>".
func threadMergedKey(info worktreeFinishPreview) string {
	return "branch." + info.Branch + ".libro-merged"
}

// checkThreadMerged returns the branch holding this thread's work, or why removing it could lose work.
func checkThreadMerged(info worktreeFinishPreview) (string, error) {
	merged, _ := worktreeGit(info.Root, "config", "--get", threadMergedKey(info))
	fields := strings.Fields(merged)
	if len(fields) < 2 || fields[0] != info.SourceHead {
		return "", fmt.Errorf("this thread has work that is not merged; merge it again first")
	}
	base := info.Base
	if len(fields) > 2 {
		base = fields[2]
	}
	if info.Dirty != "" {
		return "", fmt.Errorf("this thread has uncommitted changes")
	}
	// The merge result must still be in the destination, or the thread holds the only copy.
	if _, err := worktreeGit(info.Root, "merge-base", "--is-ancestor", fields[1], "refs/heads/"+base); err != nil {
		return "", fmt.Errorf("the merge is no longer in %s; merge the thread again first", base)
	}
	return base, nil
}

func cleanupFinishedThread(sid string, info worktreeFinishPreview, discard, preserveOther bool) (r.Result, string, error) {
	name := info.Name
	applicationControlMu.Lock()
	defer applicationControlMu.Unlock()
	// Capture the desktop's active workspace now, after any unlocked Git work,
	// so a user switch made during merge or inspection is never undone.
	viewing := sm.Get(sid).ActiveProject
	// Move shared applications back to Base before stopping this thread's panels.
	restoreWorktreeProject(sm, sid, name)
	js := r.Merge(switchToProjectName(sid, name), switchToProjectName(sid, info.Parent))
	for _, workspace := range sm.GetAllRunningApps(sid) {
		if workspace.Name != name {
			continue
		}
		for _, panel := range workspace.Apps {
			tm.Stop(panel.ID)
			sm.RemoveAppByID(sid, panel.ID)
			js = r.Merge(js, removeAppJS(panel.ID))
		}
	}
	warning, err := removeFinishedWorktree(info, discard)
	if preserveOther {
		if viewing != name && sm.Get(sid).ActiveProject != viewing {
			js = r.Merge(js, switchToProjectName(sid, viewing))
		} else if viewing == name && err == nil {
			js = js.Add(trustedResponse("if(window.libroWorkspace)libroWorkspace.threadRemoved();"))
		}
	}
	if err != nil {
		return js, "", err
	}
	sm.RemoveProject(sid, name)
	js = r.Merge(js, r.Result{}.Run(r.Remove(projectMainID(name))))
	return r.Merge(js, projectsJS(sm.Get(sid))), warning, nil
}

// A checkout thread keeps its branch, commits and ignored files. Discarding
// closes it first so its agent stops writing, then drops uncommitted changes.
func discardCheckoutThread(sid string, info worktreeFinishPreview) (r.Result, error) {
	js, err := closeWorkspace(sid, info.Name)
	if err != nil {
		return js, err
	}
	head, err := worktreeGit(info.Path, "rev-parse", "HEAD")
	if err != nil {
		return js, err
	}
	if head != info.SourceHead || GitCurrentBranch(info.Path) != info.Branch {
		return js, fmt.Errorf("the thread changed while closing; nothing was discarded")
	}
	// Clean before reset, so ignore rules that are not committed yet still protect their files.
	if _, err := worktreeGit(info.Path, "clean", "-fd"); err != nil {
		return js, err
	}
	if _, err := worktreeGit(info.Path, "reset", "--hard", info.SourceHead); err != nil {
		return js, err
	}
	return js, nil
}

// Only the failed thread's agent may receive this request. An empty method
// means the preview found the conflicts, so nothing was merged yet.
func mergeAgentRequest(sid string, info worktreeFinishPreview, method string) map[string]string {
	id := ""
	for _, workspace := range sm.GetAllRunningApps(sid) {
		if workspace.Name != info.Name {
			continue
		}
		for _, panel := range workspace.Apps {
			if isAgentApp(panel) && panel.TerminalReady && tm.IsRunning(panel.ID) {
				id = panel.ID
				break
			}
		}
	}
	// Conflicts are resolved in the thread's worktree so the destination checkout stays clean.
	if method == "" {
		// File names stay out of the prompt: it is typed into a terminal, and Git shows the conflicts anyway.
		prompt := fmt.Sprintf("The user confirmed that you should fix merge conflicts that Libro found before merging. Merging %q into %q would conflict. Nothing was merged, and the destination checkout %q was not changed; do not use Git there. In the source worktree %q, merge %q into %q, resolve the conflicts, and commit. Do not discard other changes or force push. Do not delete either branch or worktree, and do not stop shared applications. Do not merge into %q yourself: report the result so the user can finish the thread again in Libro.", info.Branch, info.Base, info.TargetPath, info.Path, info.Base, info.Branch, info.Base)
		return map[string]string{"appID": id, "workspace": info.Name, "prompt": prompt}
	}
	prompt := fmt.Sprintf("The user confirmed that you should fix a failed %s. Source branch: %q in %q. Destination branch: %q in %q. Inspect the Git state of both checkouts first. If the failed %s left changes in the destination checkout, undo only that unfinished merge there (git merge --abort, or git reset --merge after a squash) and make no other changes there. Then, in the source worktree, merge %q into %q, resolve the conflicts, and commit. Do not discard other changes or force push. Do not delete either branch or worktree, and do not stop shared applications. Report the result so the user can finish the thread again in Libro.", method, info.Branch, info.Path, info.Base, info.TargetPath, method, info.Base, info.Branch)
	return map[string]string{"appID": id, "workspace": info.Name, "prompt": prompt}
}

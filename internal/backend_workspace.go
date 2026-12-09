package libro

import (
	"errors"
	"slices"
	"sync"

	r "github.com/michalCapo/g-sui/ui"
)

// Frontend actions and agent tools mutate the same backend workspace.
var backendActionMu sync.Mutex

// actionDrain tracks every running action across its entire lifetime, including
// unlocked I/O, Git and archive work, so a reload detach waits for all of them.
var actionDrain struct {
	mu       sync.Mutex
	draining bool
	active   sync.WaitGroup
}

var errServerDetaching = errors.New("libro is reloading; retry in a moment")

func beginAction() bool {
	actionDrain.mu.Lock()
	defer actionDrain.mu.Unlock()
	if actionDrain.draining {
		return false
	}
	actionDrain.active.Add(1)
	return true
}

func endAction() {
	actionDrain.active.Done()
}

// drainActions stops new actions from starting and waits for running ones to end.
func drainActions() {
	actionDrain.mu.Lock()
	actionDrain.draining = true
	actionDrain.mu.Unlock()
	actionDrain.active.Wait()
}

var backendCleanupMu sync.Mutex
var backendCleanup func()

func stopBackend() {
	backendCleanupMu.Lock()
	cleanup := backendCleanup
	backendCleanup = nil
	backendCleanupMu.Unlock()
	if cleanup != nil {
		cleanup()
	}
}

func registerWorkspaceAction[T any](app *r.App, name string, handler func(*r.Context, T) (r.Result, error)) r.ActionRef[T] {
	return r.RegisterAction(app, name, func(ctx *r.Context, in T) (r.Result, error) {
		if !beginAction() {
			return r.Result{}, errServerDetaching
		}
		defer endAction()
		backendActionMu.Lock()
		defer backendActionMu.Unlock()
		return handler(ctx, in)
	})
}

// registerSerialAction registers an action that releases backendActionMu for slow
// work. Mu keeps those actions in order and is always taken before backendActionMu.
func registerSerialAction[T any](app *r.App, name string, mu *sync.Mutex, handler func(*r.Context, T) (r.Result, error)) r.ActionRef[T] {
	return r.RegisterAction(app, name, func(ctx *r.Context, in T) (r.Result, error) {
		if !beginAction() {
			return r.Result{}, errServerDetaching
		}
		defer endAction()
		mu.Lock()
		defer mu.Unlock()
		backendActionMu.Lock()
		defer backendActionMu.Unlock()
		return handler(ctx, in)
	})
}

// registerReadAction registers an action whose slow part only reads. Prepare runs
// under backendActionMu and returns the work to run without it, so a large file
// or search never holds up the user's other actions.
func registerReadAction[T any](app *r.App, name string, prepare func(*r.Context, T) func() r.Result) r.ActionRef[T] {
	return r.RegisterAction(app, name, func(ctx *r.Context, in T) (r.Result, error) {
		if !beginAction() {
			return r.Result{}, errServerDetaching
		}
		defer endAction()
		backendActionMu.Lock()
		work := prepare(ctx, in)
		backendActionMu.Unlock()
		return work(), nil
	})
}

// withoutActionLock runs slow work (Git, archives) with backendActionMu released.
// The caller holds backendActionMu and must reread workspace state afterwards.
func withoutActionLock(work func()) {
	backendActionMu.Unlock()
	defer backendActionMu.Lock()
	work()
}

// gitProjects copies the projects a slow Git check reads without backendActionMu.
func gitProjects(sid string) *AppState {
	return &AppState{Projects: slices.Clone(sm.Get(sid).Projects)}
}

// registerSwitchAction registers an action that opens a workspace. The browser
// shows it at once, and every reply confirms or corrects that; see switchSettled in workspace.js.
func registerSwitchAction[T any](app *r.App, name string, handler func(*r.Context, T) (r.Result, error)) r.ActionRef[T] {
	return registerWorkspaceAction(app, name, func(ctx *r.Context, in T) (r.Result, error) {
		resp, err := handler(ctx, in)
		return resp.Add(clientScript("if(window.libroWorkspace)libroWorkspace.switchSettled(props[0]);", sm.Get(backendSessionID()).ActiveProject)), err
	})
}

func backendSessionID() string {
	return sm.backendSessionID()
}

// The backend restores its workspace before a frontend or agent connects.
func (sm *StateManager) backendSessionID() string {
	sm.backendMu.Lock()
	defer sm.backendMu.Unlock()
	if sm.backendSID == "" {
		sm.backendSID = sm.NewSession()
		sm.restoreLayout(sm.backendSID)
	}
	return sm.backendSID
}

func resumeBackendTerminals(sid string) {
	sm.mu.RLock()
	state := sm.states[sid]
	var panels []Application
	if state != nil {
		panels = append(panels, state.Apps...)
		for _, snapshot := range state.snapshots {
			panels = append(panels, snapshot.Apps...)
		}
	}
	sm.mu.RUnlock()
	for _, panel := range panels {
		// Applications still start manually; restored agents and shells resume.
		if panel.Type == AppTypeTerminal && panel.PluginID != "project-command" && !panel.TerminalReady {
			hydrateApp(sid, panel.ID, false)
		}
	}
}

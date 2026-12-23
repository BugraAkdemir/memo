package app

import (
	"context"

	"memo/internal/agent"
	"memo/internal/provider"
)

// taskRunConfig is a running task list's private view of "which provider and
// model am I using". It is snapshotted from the global active provider when
// the list starts, carried to the worker turn via ctx, and mutated only by
// self-heal — never touching the user's global setting or a neighbouring
// task's config.
type taskRunConfig struct {
	exec             *agent.Executor
	listID           string // the list this snapshot belongs to (for token accounting etc.)
	providerName     string
	model            string
	effortLevel      string
	projectPath      string          // resolved once from the list's agent chat
	triedProviders   map[string]bool // providers self-heal has already ruled out
	transientRetries int             // consecutive 5xx/timeout retries on the current provider
	// providerRoaming: when false (default), self-heal never switches this task
	// to a different provider — a dead provider parks + notifies instead of
	// silently walking data/providers.json. Set from the list's Task.md
	// "# sağlayıcı:" header / config default (see resolveProviderPolicy).
	providerRoaming bool
	// named: the person named who does the work of this list (roleChoiceFor), so
	// nothing of a turn may go to anybody else. err: that one cannot be used.
	named bool
	err   error
}

type taskRunCtxKey struct{}

func withTaskRunConfig(ctx context.Context, c *taskRunConfig) context.Context {
	return context.WithValue(ctx, taskRunCtxKey{}, c)
}

// taskRunConfigFromCtx returns the task-local provider config if this ctx
// belongs to a Self-Driving worker turn, or nil for an ordinary interactive
// call (in which case callAgentStream behaves exactly as before).
func taskRunConfigFromCtx(ctx context.Context) *taskRunConfig {
	c, _ := ctx.Value(taskRunCtxKey{}).(*taskRunConfig)
	return c
}

// taskProvider names the provider a list's turn works with, "" for any other turn.
func taskProvider(ctx context.Context) string {
	if trc := taskRunConfigFromCtx(ctx); trc != nil {
		return trc.providerName
	}
	return ""
}

// staysWithItsProvider reports whether a turn belongs to a list whose provider is
// named: then nothing of it goes to another one on the side either, not for a
// title, a reminder or a check of the answer.
func staysWithItsProvider(ctx context.Context) bool {
	if trc := taskRunConfigFromCtx(ctx); trc != nil {
		return trc.named
	}
	route := subscriptionTextRouteFromCtx(ctx)
	return route != nil && route.only || staysHere(ctx)
}

type staysHereCtxKey struct{}

// staysHere reports whether a turn is a message to a list that says "local" while
// the chats use the model on this computer too. It goes the way of the chats, which
// starts the model and cares for a small window, and so has no router of its own.
func staysHere(ctx context.Context) bool { return ctx.Value(staysHereCtxKey{}) != nil }

// buildTaskRunConfig snapshots what a list works on, the provider named for it or
// else the current global provider/model, into a task-private executor + router.
// The executor reuses the shared registry/permissions/audit trail but has its own
// router, so concurrent task lists (and interactive chat) never race SyncRouter on
// one executor.
func (a *App) buildTaskRunConfig(listID string) (*taskRunConfig, error) {
	if c := a.roleChoiceFor(listID, "coder"); c.Name != "" {
		rp := a.resolveOneRoleProvider(c)
		if rp.router == nil {
			rp.router = provider.NewRouter(nil) // answers nothing, instead of the provider in use
		}
		trc := a.newTaskRunConfig(listID, rp.router, rp.name, rp.model, rp.effort)
		trc.named, trc.err = true, rp.err
		return trc, nil
	}

	router, model, effort, err := a.resolveAgentProvider()
	if err != nil {
		return nil, err
	}

	a.providerMu.RLock()
	name := a.activeProviderName
	cfgMgr := a.providerCfgMgr
	a.providerMu.RUnlock()

	// Give the task its own router rather than sharing a.providerRouter, so a
	// later self-heal SyncRouter on this task can't move the interactive
	// chat's provider. The local-llama path already returns a fresh
	// single-provider router from resolveAgentProvider, so reuse that.
	taskRouter := router
	if name != "" && cfgMgr != nil {
		if enabled := cfgMgr.GetEnabled(); len(enabled) > 0 {
			r := provider.NewRouter(enabled)
			r.SetActiveProvider(name)
			taskRouter = r
		}
	}

	trc := a.newTaskRunConfig(listID, taskRouter, name, model, effort)
	trc.providerRoaming = a.resolveProviderPolicy(listID).roaming
	return trc, nil
}

func (a *App) newTaskRunConfig(listID string, router *provider.Router, name, model, effort string) *taskRunConfig {
	exec := agent.NewTaskExecutor(a.agentExecutor, router)
	// A running Self-Driving task is unattended by definition — starting it is
	// the consent. The worker turn goes through this private executor, so the
	// bypass must live here, not only on the engine's ref-counted global
	// setBypass callback (which now only covers the fallback-to-global path).
	exec.SetBypassPermissions(true)

	return &taskRunConfig{
		exec:           exec,
		listID:         listID,
		projectPath:    a.taskListProjectPath(listID),
		providerName:   name,
		model:          model,
		effortLevel:    effort,
		triedProviders: map[string]bool{name: true},
	}
}

// taskRunConfigFor returns (creating and caching if needed) the task-local
// provider config for a running list. Wired into the engine as its
// WorkerConfigHook, which is called before every item.
func (a *App) taskRunConfigFor(ctx context.Context, listID string) context.Context {
	a.taskRunMu.RLock()
	trc := a.taskRunCfgs[listID]
	a.taskRunMu.RUnlock()

	// A named provider is looked up again for every item: it may have been
	// switched off or renamed since the last one, and then the list ends.
	if trc == nil || trc.named || a.roleChoiceFor(listID, "coder").Name != "" {
		built, err := a.buildTaskRunConfig(listID)
		if err != nil {
			// No usable provider snapshot: run the worker turn on the global
			// path (callAgentStream will surface the same error to the user).
			return ctx
		}
		a.taskRunMu.Lock()
		a.taskRunCfgs[listID] = built
		a.taskRunMu.Unlock()
		trc = built
	}
	return withTaskRunConfig(ctx, trc)
}

// taskListProjectPath resolves a list's agent chat to its on-disk project
// root ("" if unknown).
func (a *App) taskListProjectPath(listID string) string {
	if a.taskloopStore == nil {
		return ""
	}
	tl, err := a.taskloopStore.Get(listID)
	if err != nil {
		return ""
	}
	if sm := a.getSessionManager(); sm != nil {
		return sm.GetProjectPath(tl.ChatID)
	}
	return ""
}

// clearTaskRunConfig drops a finished/paused list's provider snapshot so a
// later resume re-snapshots from the then-current global provider.
func (a *App) clearTaskRunConfig(listID string) {
	a.taskRunMu.Lock()
	delete(a.taskRunCfgs, listID)
	a.taskRunMu.Unlock()
}

// taskModelLabel is the engine's WithModelLabel hook: "provider/model" for the
// list's current worker/coder turn, shown in the in-chat activity log. Falls
// back to the planexec coder role or the global agent provider when the list
// has no snapshot yet.
func (a *App) taskModelLabel(listID string) string {
	a.taskRunMu.RLock()
	trc := a.taskRunCfgs[listID]
	a.taskRunMu.RUnlock()
	if trc != nil && trc.providerName != "" {
		if trc.model != "" {
			return trc.providerName + "/" + trc.model
		}
		return trc.providerName
	}
	if _, m, _, err := a.planexecRouting(listID, "coder"); err == nil && m != "" {
		return m
	}
	if c := a.roleChoiceFor(listID, "coder"); c.Name != "" {
		return c.Name // it cannot be used, and the provider in use does not stand in for it
	}
	name := a.currentProviderLabel()
	if m := a.activeProviderModel(name); m != "" {
		return name + "/" + m
	}
	return name
}

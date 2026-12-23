package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"memo/internal/agent"
	"memo/internal/orchestra"
	"memo/internal/provider"
	"memo/internal/taskloop"
)

// appSubAgentRunner implements taskloop.SubAgentRunner. Each Run is an
// ephemeral agent.Executor turn: no session, no RAG/memory/persona (a bare
// system+user message pair), permissions bypassed. The coder gets the full
// tool registry; every other role gets the read-only registry.
type appSubAgentRunner struct{ a *App }

func (r *appSubAgentRunner) Run(ctx context.Context, spec taskloop.SubAgentSpec, writeCapable bool) (string, error) {
	trc := taskRunConfigFromCtx(ctx)

	var router *provider.Router
	projectPath, listID := "", ""
	base := r.a.agentExecutor
	effort := ""
	if trc != nil {
		if trc.err != nil {
			return "", trc.err
		}
		router = trc.exec.ActiveRouter()
		base = trc.exec
		// Orchestra may select a different role model with different effort support.
		if spec.Model == trc.model {
			effort = trc.effortLevel
		}
		projectPath = trc.projectPath
		listID = trc.listID
	}
	if router == nil {
		// The model the person uses, never just any provider that is set up.
		var err error
		if router, _, _, err = r.a.resolveAgentProvider(); err != nil {
			return "", err
		}
	}
	if spec.Local {
		var err error
		if router, spec.Model, effort, err = r.a.localLlamaAgentRouter(); err != nil {
			return "", err
		}
	}

	registry := agent.NewReadOnlyRegistry()
	if writeCapable {
		registry = agent.NewRegistry()
	}
	exec := agent.NewSubAgentExecutor(base, registry, router, projectPath)
	exec.SetBypassPermissions(true)

	msgs := []provider.Message{
		provider.TextMessage("system", spec.SystemPrompt),
		provider.TextMessage("user", spec.Task),
	}
	// Mirror this sub-agent's tool calls into the live task card, the same
	// way a plain worker/coder turn does (emitStepToolActivity) — role-tagged
	// so four sub-agents interleaving in parallel read as four sub-agents,
	// not one. Before this, Spawn's four goroutines ran with onEvent a no-op:
	// no tokens counted, no activity logged, so SilentSec sat frozen at the
	// list's full elapsed time regardless of how much real work the
	// sub-agents were doing underneath it — live, a 6-minute run (three of
	// those on one sub-agent hitting a slow provider) looked, from the card,
	// indistinguishable from a hang.
	onEvent := func(ev agent.AgentEvent) {}
	if listID != "" {
		onEvent = func(ev agent.AgentEvent) { r.a.emitSubAgentActivity(listID, string(spec.Role), ev) }
	}
	start := time.Now()
	var sb strings.Builder
	var usage *provider.Usage
	defer func() {
		r.a.recordTaskStreamUsage(start, routerProviderName(router), spec.Model, categoryTaskSubagent, usage,
			taskloop.EstTokens(spec.SystemPrompt)+taskloop.EstTokens(spec.Task), sb.String())
	}()
	streamCh, err := exec.RunStream(ctx, "", spec.Model, effort, msgs, onEvent, projectPath)
	if err != nil {
		return "", err
	}
	for chunk := range streamCh {
		if chunk.Usage != nil {
			usage = chunk.Usage
		}
		sb.WriteString(chunk.Content)
		if chunk.Error != "" {
			return sb.String(), r.a.taskFailure(askedProvider(router), errors.New(chunk.Error))
		}
	}
	out := strings.TrimSpace(sb.String())
	if out == "" {
		return "", &taskloop.ExplainedError{Err: fmt.Errorf("sub-agent %s produced no output", spec.Role), Text: r.a.emptyAnswerText()}
	}
	return out, nil
}

// subRoleToOrchestra maps a sub-agent role to the closest Orchestra role for
// model/prompt selection (there is no "coder" Orchestra role).
func subRoleToOrchestra(role taskloop.SubRole) orchestra.RoleName {
	switch role {
	case taskloop.SubRoleCoder:
		return orchestra.RoleBackend
	case taskloop.SubRoleAnalyzer:
		return orchestra.RolePlanner
	case taskloop.SubRoleReviewer:
		return orchestra.RoleReviewer
	case taskloop.SubRoleTester:
		return orchestra.RoleDevOps
	default:
		return orchestra.RoleGeneral
	}
}

// resolveSubAgentSpecs turns one item into a writer + read-only roles. When
// Orchestra is enabled each role's model/prompt comes from its RoleConfig;
// otherwise, and always when the list names its provider, every role runs on the
// task's own model with a role-specific system prompt.
func (a *App) resolveSubAgentSpecs(ctx context.Context, itemText, feedback string) []taskloop.SubAgentSpec {
	roles := []taskloop.SubRole{
		taskloop.SubRoleCoder,
		taskloop.SubRoleAnalyzer,
		taskloop.SubRoleReviewer,
		taskloop.SubRoleTester,
	}

	a.providerMu.RLock()
	cond := a.orchestraConductor
	a.providerMu.RUnlock()

	var orchCfg orchestra.OrchestraConfig
	orchOn := false
	if cond != nil {
		orchCfg = cond.Config()
		orchOn = orchCfg.Enabled && !staysWithItsProvider(ctx)
	}

	taskModel := ""
	if trc := taskRunConfigFromCtx(ctx); trc != nil {
		taskModel = trc.model
	}

	coderTask := itemText
	if strings.TrimSpace(feedback) != "" {
		coderTask = itemText + "\n\nÖnceki turda eksik bulunanlar:\n" + feedback
	}

	specs := make([]taskloop.SubAgentSpec, 0, len(roles))
	for _, role := range roles {
		orole := subRoleToOrchestra(role)
		model, local := taskModel, false
		sysPrompt := orchestra.DefaultSystemPrompt(orole)
		if orchOn {
			if rc, ok := findOrchestraRole(orchCfg, orole); ok && rc.Enabled && rc.ModelName != "" {
				model, local = rc.ModelName, orchestra.IsLocal(rc.ModelType)
				if strings.TrimSpace(rc.SystemPrompt) != "" {
					sysPrompt = rc.SystemPrompt
				}
			} else if orchCfg.ChiefModel != "" {
				model, local = orchCfg.ChiefModel, orchestra.IsLocal(orchCfg.ChiefType)
			}
		}
		sysPrompt += "\n\nComplete only the supplied task item, then return a concise handoff with changed files, verification and blockers. Do not execute the rest of Task.md or repeat completed work. Read only relevant file ranges; avoid dumping entire directories or large logs into context."
		if trc := taskRunConfigFromCtx(ctx); trc != nil && trc.projectPath != "" {
			sysPrompt += "\nTools are confined to project directory: " + trc.projectPath + ". Use project-local commands and the cwd argument. run_command rejects dollar signs, backticks, privilege escalation and paths outside this project, including paths in remote-device shell arguments. Do not retry or disguise a denied operation; report the exact blocker if project-local tools cannot complete it."
		}
		task := itemText
		switch role {
		case taskloop.SubRoleCoder:
			task = coderTask + "\n\nSADECE SEN dosya yazabilirsin. Değişiklikleri uygula."
		case taskloop.SubRoleAnalyzer:
			task = "Aşağıdaki maddeyi analiz et; ilgili kodu ve riskleri özetle (dosya YAZMA):\n" + itemText
		case taskloop.SubRoleReviewer:
			task = "Aşağıdaki madde için yapılan değişiklikleri gözden geçir, eksik/yanlışları listele (dosya YAZMA):\n" + itemText
		case taskloop.SubRoleTester:
			task = "Aşağıdaki madde ile ilgili testleri/derlemeyi çalıştır (run_command_readonly) ve sonucu raporla:\n" + itemText
		}
		specs = append(specs, taskloop.SubAgentSpec{
			Role:         role,
			Model:        model,
			Local:        local,
			SystemPrompt: sysPrompt,
			Task:         task,
		})
	}
	return specs
}

func findOrchestraRole(cfg orchestra.OrchestraConfig, name orchestra.RoleName) (orchestra.RoleConfig, bool) {
	for _, rc := range cfg.Roles {
		if rc.Role == name {
			return rc, true
		}
	}
	return orchestra.RoleConfig{}, false
}

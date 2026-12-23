package orchestra

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"memo/internal/logx"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"memo/internal/provider"
	"memo/internal/truncate"
)

// ProviderFactory is a function type for creating providers within the orchestra.
type ProviderFactory func(cfg provider.ProviderConfig) (provider.Provider, error)

// Conductor orchestrates the multi-model workflow.
type Conductor struct {
	config     OrchestraConfig
	pf         ProviderFactory
	getConfigs func() []provider.ProviderConfig
	errText    func(error) string // words an error for the person; nil = err.Error()
	// translate picks the text in the language of the interface; nil = English.
	translate func(turkish, english string) string
	mu        sync.RWMutex
}

// NewConductor creates a new orchestra conductor.
func NewConductor(cfg OrchestraConfig, pf ProviderFactory, getConfigs func() []provider.ProviderConfig) *Conductor {
	return &Conductor{
		config:     cfg.Sanitize(),
		pf:         pf,
		getConfigs: getConfigs,
	}
}

// SetErrorText sets how a failure is worded where it becomes text a person
// reads (a role's result). This package has no interface language of its own.
func (c *Conductor) SetErrorText(fn func(error) string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.errText = fn
}

// SetTranslate sets how texts a person reads are chosen, see App.t.
func (c *Conductor) SetTranslate(fn func(turkish, english string) string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.translate = fn
}

// t returns the text in the language of the interface.
func (c *Conductor) t(turkish, english string) string {
	c.mu.RLock()
	fn := c.translate
	c.mu.RUnlock()
	if fn == nil {
		return english
	}
	return fn(turkish, english)
}

func (c *Conductor) describe(err error) string {
	c.mu.RLock()
	fn := c.errText
	c.mu.RUnlock()
	if fn == nil {
		return err.Error()
	}
	return fn(err)
}

// UpdateConfig updates the conductor's configuration and persists it.
func (c *Conductor) UpdateConfig(cfg OrchestraConfig) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cfg.Roles = MergeRoles(cfg.Roles)
	c.config = cfg.Sanitize()
}

// Config returns a copy of the current configuration.
func (c *Conductor) Config() OrchestraConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	// Deep copy the roles slice to avoid shared backing array
	cfg := c.config
	cfg.Roles = append([]RoleConfig{}, cfg.Roles...)
	return cfg
}

// Run executes a full orchestra workflow: plan → execute → synthesize.
func (c *Conductor) Run(ctx context.Context, userMessage string) (string, []OrchestraResult, error) {
	return c.RunWithProgress(ctx, userMessage, nil)
}

// RunSingle asks the chief model for one plain-text completion, bypassing
// the plan→execute→synthesize pipeline entirely. Callers that just want "one
// text answer" for an internal utility task (chat title generation, routine
// parsing, memory summarization, proactive-suggestion checks — see
// internal/app's callLLM) must not go through Run/RunWithProgress: those
// force the chief to produce a {"tasks":[...]} decomposition and then run a
// full multi-role round-trip, which is both the wrong contract (a routine
// parser or title generator doesn't want a task list, it wants a JSON object
// or short string in its own format) and needlessly slow — reproduced live:
// a request to generate a Routine while Orchestra was on failed with "chief
// returned no tasks" because the chief was asked to decompose the routine
// text into tasks instead of just parsing it, and a plain chat title took
// 3+ minutes because it silently ran the full pipeline (plan, one "general"
// task, then synthesis) for what should be a single completion.
func (c *Conductor) RunSingle(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
	cfg := c.Config()
	if !cfg.Enabled {
		return "", fmt.Errorf("orchestra mode is not enabled")
	}

	var messages []provider.Message
	if systemPrompt != "" {
		messages = append(messages, provider.TextMessage("system", systemPrompt))
	}
	messages = append(messages, provider.TextMessage("user", userPrompt))

	req := provider.ChatRequest{
		Messages:    messages,
		Temperature: 0.3,
		MaxTokens:   4096,
	}

	singleCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	return c.runChiefWithFallback(singleCtx, "single completion", cfg.ChiefType, cfg.ChiefModel, req, nil, nil)
}

// AgentTaskRunner executes one task's prompt through a real tool-calling
// agent (file/command/web access, sandboxed, permission-gated) instead of a
// plain text completion — see RunAgentTasks's doc comment for why this
// exists. task says which role is speaking and which model it was given, so
// a role on the local model can be kept there. onEvent forwards each
// agent.AgentEvent (as JSON) so a live
// permission dialog / tool-activity UI still works the same as a normal
// agent chat turn.
type AgentTaskRunner func(ctx context.Context, task OrchestraTask, prompt string, onEvent func(eventJSON string)) (string, error)

// RunWithProgress executes the full orchestra workflow with optional progress streaming.
// It checks ctx.Done() between each phase so cancellation propagates promptly.
func (c *Conductor) RunWithProgress(ctx context.Context, userMessage string, onProgress ProgressFn) (string, []OrchestraResult, error) {
	return c.run(ctx, userMessage, onProgress, nil)
}

// RunAgentTasks is RunWithProgress for an agent-mode chat: each task's
// specialist runs through agentRunner (real tools) instead of a plain
// ChatCompletion. Without this, a task role model has no way to actually
// read a file or run a command — it can only guess/narrate what the result
// would probably be. Reproduced live, twice: asked to run `echo foo` via
// run_command inside an agent chat with Orchestra on, the task's own output
// admitted "couldn't actually call run_command (no tool access), simulated
// it" — and because that admission got folded into the chief's synthesis
// and then fed back into the conversation as a fake prior assistant turn,
// it primed the *real* agent pass that used to run afterward to also skip
// the tool call, mirroring the same "I don't have access" framing (a
// self-fulfilling prophecy). Giving tasks real tool access here removes the
// need for that redundant, unreliable second pass entirely — the chief's
// synthesis now describes what actually happened, because it did.
func (c *Conductor) RunAgentTasks(ctx context.Context, userMessage string, onProgress ProgressFn, agentRunner AgentTaskRunner) (string, []OrchestraResult, error) {
	return c.run(ctx, userMessage, onProgress, agentRunner)
}

func (c *Conductor) run(ctx context.Context, userMessage string, onProgress ProgressFn, agentRunner AgentTaskRunner) (string, []OrchestraResult, error) {
	c.mu.RLock()
	cfg := c.config
	c.mu.RUnlock()

	if !cfg.Enabled {
		return "", nil, fmt.Errorf("orchestra mode is not enabled")
	}

	select {
	case <-ctx.Done():
		return "", nil, ctx.Err()
	default:
	}

	if onProgress != nil {
		c.safeProgress(onProgress, ProgressUpdate{Type: ProgressPlan, Content: c.t("🧠 **Şef planlıyor...**\n\n", "🧠 **Chief is planning...**\n\n")})
	}

	logx.Info("ORCHESTRA: chief planning...")
	plan, err := c.createPlan(ctx, cfg, userMessage, onProgress)
	if err != nil {
		return "", nil, fmt.Errorf("chief planning failed: %w", err)
	}
	if len(plan.Tasks) == 0 {
		return "", nil, fmt.Errorf("chief returned no tasks")
	}
	logx.Printf("ORCHESTRA: chief created %d tasks", len(plan.Tasks))

	select {
	case <-ctx.Done():
		return "", nil, ctx.Err()
	default:
	}

	results, err := c.executeTasks(ctx, cfg, *plan, onProgress, agentRunner)
	if err != nil {
		return "", nil, fmt.Errorf("task execution failed: %w", err)
	}
	logx.Printf("ORCHESTRA: %d/%d tasks completed", len(results), len(plan.Tasks))

	select {
	case <-ctx.Done():
		return "", nil, ctx.Err()
	default:
	}

	// In an agent chat only the answer itself is shown; the steps have their panel.
	if onProgress != nil && agentRunner == nil {
		c.safeProgress(onProgress, ProgressUpdate{Type: ProgressSynthChunk, Content: c.t("📝 **Şef sentezliyor...**\n\n", "📝 **Chief is writing the answer...**\n\n")})
	}

	logx.Info("ORCHESTRA: chief synthesizing...")
	finalResponse, err := c.synthesize(ctx, cfg, userMessage, plan.Tasks, results, onProgress)
	if err != nil {
		return "", nil, fmt.Errorf("synthesis failed: %w", err)
	}
	return finalResponse, results, nil
}

// safeProgress calls onProgress without holding any lock.
// fn must be goroutine-safe (protect any shared state like string builders at the call site).
// Calling fn under a mutex caused deadlocks when fn blocked on a full output channel.
func (c *Conductor) safeProgress(fn ProgressFn, up ProgressUpdate) {
	fn(up)
}

// SaveConfig persists the orchestra configuration to a JSON file.
func SaveConfig(filePath string, cfg OrchestraConfig) error {
	dir := filepath.Dir(filePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("orchestra config dir: %w", err)
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("orchestra config marshal: %w", err)
	}
	if err := os.WriteFile(filePath, data, 0600); err != nil {
		return fmt.Errorf("orchestra config write: %w", err)
	}
	logx.Printf("ORCHESTRA: config saved to %s", filePath)
	return nil
}

// LoadConfig loads the orchestra configuration from a JSON file.
// Returns the default config if file doesn't exist.
func LoadConfig(filePath string) OrchestraConfig {
	data, err := os.ReadFile(filePath)
	if err != nil {
		if !os.IsNotExist(err) {
			logx.Printf("ORCHESTRA: config read error: %v", err)
		}
		return DefaultConfig()
	}
	var cfg OrchestraConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		logx.Printf("ORCHESTRA: config parse error: %v, using defaults", err)
		return DefaultConfig()
	}
	// Ensure all built-in roles are present (merge missing roles from defaults)
	cfg.Roles = MergeRoles(cfg.Roles)
	cfg.replaceRetiredDefault()
	cfg.replaceTurkishPrompts()
	return cfg.Sanitize()
}

// findProviderConfig looks up a provider config by name from the stored configs.
// Falls back to type match for backward compatibility with old configs.
// FindProviderConfig exposes findProviderConfig to callers outside this
// package that need the settings of an Orchestra-configured provider. To send
// a request use CreateProviderForType, which also says which config it is for.
func (c *Conductor) FindProviderConfig(providerName string) *provider.ProviderConfig {
	return c.findProviderConfig(providerName)
}

func (c *Conductor) findProviderConfig(providerName string) *provider.ProviderConfig {
	// "local" is the model on this computer, never a provider that happens to
	// carry that name.
	if providerName == "" || IsLocal(providerName) {
		return nil
	}
	configs := c.getConfigs()
	for _, cfg := range configs {
		if cfg.Name == providerName && cfg.Enabled {
			return &cfg
		}
	}
	for _, cfg := range configs {
		if string(cfg.Type) == providerName && cfg.Enabled {
			return &cfg
		}
	}
	return nil
}

// CreateProviderForType creates the provider for the given model type and model
// name, and returns the config it was made from: a request must carry that
// config's model, not the asked one — when the asked provider is gone and
// another chosen one stands in, the asked model id means nothing to it.
func (c *Conductor) CreateProviderForType(modelType, modelName string) (provider.Provider, provider.ProviderConfig, error) {
	candidates := c.providerCandidates(modelType, modelName)
	if len(candidates) == 0 {
		return nil, provider.ProviderConfig{}, &NoModelError{Wanted: strings.TrimSpace(modelType)}
	}
	cfg := candidates[0]
	if !IsLocal(modelType) && c.findProviderConfig(strings.TrimSpace(modelType)) == nil {
		logx.Printf("ORCHESTRA WARNING: provider %s/%s not found, falling back to %s/%s", modelType, modelName, cfg.Type, cfg.Model)
	}
	p, err := c.pf(cfg)
	if err != nil {
		return nil, cfg, err
	}
	return p, cfg, nil
}

// providerCandidates returns the ordered list of provider configs to try for a
// call: the one the person chose (primaryType, with its Model overridden to
// primaryModel) first, then fallbackConfigs. "local" is the model on this
// computer and nothing else; nothing chosen gives no candidate at all.
func (c *Conductor) providerCandidates(primaryType, primaryModel string) []provider.ProviderConfig {
	// Final guard: trim stray whitespace so a dirty type/model id can never reach
	// the provider HTTP request (see OrchestraConfig.Sanitize).
	primaryType = strings.TrimSpace(primaryType)
	primaryModel = strings.TrimSpace(primaryModel)

	if IsLocal(primaryType) {
		return []provider.ProviderConfig{{
			Type:    provider.ProviderLlamaCPP,
			Name:    LocalModel,
			Model:   primaryModel,
			Enabled: true,
		}}
	}
	var candidates []provider.ProviderConfig
	if pCfg := c.findProviderConfig(primaryType); pCfg != nil {
		cfg := *pCfg // copy to avoid mutating the config manager's internal state
		if primaryModel != "" {
			cfg.Model = primaryModel
		}
		candidates = append(candidates, cfg)
	}
	return append(candidates, c.fallbackConfigs(primaryType)...)
}

// fallbackConfigs returns the providers that may stand in when primaryType
// fails or is missing: only the ones the person put into this Orchestra
// themselves (the chief's and the switched-on roles'), highest priority first.
// A provider that is merely set up in Memo was never chosen for this
// conversation, so it is not a fallback; neither is a web chat or a CLI agent,
// even a chosen one — those act in the person's own account or on their files.
// Nothing stands in for the local model: choosing it means the words stay here.
//
// Each config keeps its own Model (BUG-H3): model ids are vendor-specific, so
// the asked one is meaningless to another vendor.
func (c *Conductor) fallbackConfigs(primaryType string) []provider.ProviderConfig {
	primaryType = strings.TrimSpace(primaryType)
	if primaryType == "" || IsLocal(primaryType) {
		return nil
	}
	cfg := c.Config()
	chosen := []string{cfg.ChiefType}
	for _, role := range cfg.Roles {
		if role.Enabled {
			chosen = append(chosen, role.ModelType)
		}
	}

	seen := make(map[string]bool)
	if primary := c.findProviderConfig(primaryType); primary != nil {
		seen[configKey(*primary)] = true
	}
	var fallbacks []provider.ProviderConfig
	for _, name := range chosen {
		pCfg := c.findProviderConfig(name)
		if pCfg == nil || seen[configKey(*pCfg)] || !provider.AllowedAsFallback(pCfg.Type) {
			continue
		}
		seen[configKey(*pCfg)] = true
		fallbacks = append(fallbacks, *pCfg)
	}
	sort.SliceStable(fallbacks, func(i, j int) bool { return fallbacks[i].Priority > fallbacks[j].Priority })
	return fallbacks
}

// configKey identifies a provider config; old files may lack the name.
func configKey(cfg provider.ProviderConfig) string {
	if cfg.Name != "" {
		return cfg.Name
	}
	return string(cfg.Type)
}

// chiefAttempt makes a single provider call for a chief request (planning
// or synthesis) — streaming (invoking onChunk per token, if non-nil) when
// onProgress is set, or a plain retried ChatCompletion otherwise. req's
// Model field is set here, per-candidate, from pCfg.Model — callers pass a
// req template with Model left unset.
func (c *Conductor) chiefAttempt(ctx context.Context, pCfg provider.ProviderConfig, req provider.ChatRequest, onProgress ProgressFn, onChunk func(chunk string)) (string, error) {
	prov, err := c.pf(pCfg)
	if err != nil {
		return "", fmt.Errorf("provider (%s/%s) could not be created: %w", pCfg.Type, pCfg.Model, err)
	}
	req.Model = pCfg.Model
	req.EffortLevel = pCfg.EffortLevel

	if onProgress != nil {
		streamCh, streamErr := prov.ChatCompletionStream(ctx, req)
		if streamErr != nil {
			return "", fmt.Errorf("(%s/%s) did not start to answer: %w", pCfg.Type, pCfg.Model, streamErr)
		}
		var sb strings.Builder
		gotChunk := false
		for chunk := range streamCh {
			if chunk.Error != "" {
				return "", fmt.Errorf("(%s/%s) stopped answering: %s", pCfg.Type, pCfg.Model, chunk.Error)
			}
			gotChunk = true
			sb.WriteString(chunk.Content)
			if onChunk != nil {
				onChunk(chunk.Content)
			}
		}
		if !gotChunk {
			return "", errors.New(fmt.Sprintf(c.t(
				"(%s/%s) boş yanıt verdi. Model adını kontrol et ya da başka bir model seç",
				"(%s/%s) gave an empty answer. Check the name of the model or choose another one"), pCfg.Type, pCfg.Model))
		}
		return strings.TrimSpace(sb.String()), nil
	}

	var resp *provider.ChatResponse
	err = callWithRetry(ctx, fmt.Sprintf("%s/%s", pCfg.Type, pCfg.Model), func() error {
		var innerErr error
		resp, innerErr = prov.ChatCompletion(ctx, req)
		return innerErr
	})
	if err != nil {
		return "", fmt.Errorf("(%s/%s) did not answer: %w", pCfg.Type, pCfg.Model, err)
	}
	return strings.TrimSpace(resp.Content), nil
}

// runChiefWithFallback tries providerCandidates(primaryType,
// primaryModel) in order via chiefAttempt, returning the first successful
// call's content. label is only used for log messages ("chief planning" /
// "synthesis"). If every candidate fails, returns the last attempt's error.
func (c *Conductor) runChiefWithFallback(ctx context.Context, label, primaryType, primaryModel string, req provider.ChatRequest, onProgress ProgressFn, onChunk func(chunk string)) (string, error) {
	candidates := c.providerCandidates(primaryType, primaryModel)
	if len(candidates) == 0 {
		return "", &NoModelError{Wanted: strings.TrimSpace(primaryType)}
	}

	var lastErr error
	for i, pCfg := range candidates {
		if i == 0 {
			logx.Printf("ORCHESTRA: %s with %s/%s...", label, pCfg.Type, pCfg.Model)
		} else {
			logx.Printf("ORCHESTRA: %s falling back to %s/%s after: %v", label, pCfg.Type, pCfg.Model, lastErr)
		}
		content, err := c.chiefAttempt(ctx, pCfg, req, onProgress, onChunk)
		if err == nil {
			return content, nil
		}
		lastErr = err
		logx.Printf("ORCHESTRA: %s attempt with %s/%s failed: %v", label, pCfg.Type, pCfg.Model, err)
	}
	return "", lastErr
}

// ─── Planning ──────────────────────────────────────────────────

func (c *Conductor) createPlan(ctx context.Context, cfg OrchestraConfig, userMessage string, onProgress ProgressFn) (*OrchestraPlan, error) {
	roleInfo := c.buildRoleInfo(cfg)
	systemMsg := ChiefSystemPrompt + "\n\nAvailable roles and what they are for:\n" + roleInfo

	req := provider.ChatRequest{
		Messages: []provider.Message{
			provider.TextMessage("system", systemMsg),
			provider.TextMessage("user", userMessage),
		},
		Temperature: 0.3,
		MaxTokens:   4096,
	}

	planCtx, cancel := context.WithTimeout(ctx, 300*time.Second)
	defer cancel()

	// BUG-H4: this used to call CreateProviderForType once and return
	// immediately on any failure (provider creation, stream-start, a
	// mid-stream chunk error, or a non-streaming call failure) — the chief's
	// own planning call had zero fallback coverage, unlike ordinary task
	// execution (executeSingleTask -> tryFallbackProviders). The chief's
	// raw output is JSON — chiefAttempt's onChunk is deliberately nil here
	// so it's accumulated internally and never streamed to the UI (showing
	// raw `{"tasks":[...]}` mid-generation was confusing); a clean
	// ProgressPlanReady is emitted once the plan is parsed below.
	content, err := c.runChiefWithFallback(planCtx, "chief planning", cfg.ChiefType, cfg.ChiefModel, req, onProgress, nil)
	if err != nil {
		return nil, fmt.Errorf("the chief did not answer: %w", err)
	}

	logx.Printf("ORCHESTRA: chief raw response (%d chars): %s", len(content), content[:min(len(content), 200)])

	content = extractJSON(content)

	var plan OrchestraPlan
	if err := json.Unmarshal([]byte(content), &plan); err != nil {
		logx.Printf("ORCHESTRA: chief JSON parse error: %v", err)
		logx.Printf("ORCHESTRA: extracted JSON: %s", content)
		return nil, fmt.Errorf("%s: %w", c.t(
			"Şefin planı okunamadı. Tekrar dene ya da başka bir şef modeli seç",
			"The chief's plan could not be read. Try again or choose another chief model"), err)
	}

	for i, task := range plan.Tasks {
		// Fill in model info from config
		found := false
		for _, role := range cfg.Roles {
			if role.Role == task.Role && role.Enabled {
				plan.Tasks[i].ModelType = role.ModelType
				plan.Tasks[i].ModelName = role.ModelName
				found = true
				break
			}
		}
		if !found {
			originalRole := task.Role
			// Chief picked a disabled/missing role → fall back to first enabled role
			for _, role := range cfg.Roles {
				if role.Enabled {
					plan.Tasks[i].Role = role.Role
					plan.Tasks[i].ModelType = role.ModelType
					plan.Tasks[i].ModelName = role.ModelName
					found = true
					logx.Printf("ORCHESTRA WARNING: chief assigned task to '%s' but it's disabled/missing, falling back to '%s'", originalRole, role.Role)
					if onProgress != nil {
						c.safeProgress(onProgress, ProgressUpdate{
							Type: ProgressError,
							Content: fmt.Sprintf(c.t(
								"⚠️ Şef %s rolünü seçti ama bu rol açık değil. Görev %s rolüne verildi.\n",
								"⚠️ The chief chose the role %s, which is switched off. The task went to %s.\n"), originalRole, role.Role),
						})
					}
					break
				}
			}
		}
		if !found {
			return nil, errors.New(c.t(
				"Orchestra'da hiçbir rol açık değil. Orchestra ayarlarından en az birini aç.",
				"No role is switched on in Orchestra. Switch on at least one in the Orchestra settings."))
		}
	}

	// Plan is ready — hand the UI a clean, structured breakdown (never raw JSON).
	if onProgress != nil {
		c.safeProgress(onProgress, ProgressUpdate{Type: ProgressPlanReady, Tasks: plan.Tasks})
	}

	return &plan, nil
}

// ─── Execution ─────────────────────────────────────────────────

func (c *Conductor) executeTasks(ctx context.Context, cfg OrchestraConfig, plan OrchestraPlan, onProgress ProgressFn, agentRunner AgentTaskRunner) ([]OrchestraResult, error) {
	results := make([]OrchestraResult, len(plan.Tasks))

	// Check if any task has dependencies
	hasDeps := false
	for _, t := range plan.Tasks {
		if len(t.DependsOn) > 0 {
			hasDeps = true
			break
		}
	}

	if hasDeps || !plan.Parallel {
		c.executeSequential(ctx, cfg, plan.Tasks, results, onProgress, agentRunner)
	} else {
		c.executeParallel(ctx, cfg, plan.Tasks, results, onProgress, agentRunner)
	}
	return results, nil
}

func (c *Conductor) executeSequential(ctx context.Context, cfg OrchestraConfig, tasks []OrchestraTask, results []OrchestraResult, onProgress ProgressFn, agentRunner AgentTaskRunner) {
	completed := make(map[int]bool) // keyed by task index, not role name
	remaining := make([]int, len(tasks))
	for i := range tasks {
		remaining[i] = i
	}

	maxIterations := len(tasks) * 2 // safety: avoid infinite loop on circular deps
	for iteration := 0; iteration < maxIterations && len(remaining) > 0; iteration++ {
		progress := false
		for i := 0; i < len(remaining); i++ {
			idx := remaining[i]
			task := tasks[idx]

			// Check if all dependencies are met (resolve DependsOn role names to task indices)
			depsMet := true
			for _, dep := range task.DependsOn {
				depResolved := false
				for j, t := range tasks {
					if string(t.Role) == dep && completed[j] {
						depResolved = true
						break
					}
				}
				if !depResolved {
					depsMet = false
					break
				}
			}
			if !depsMet {
				continue
			}

			// Sequential tasks stream token-by-token — only one runs at a time
			// so the live output stays coherent.
			results[idx] = c.executeSingleTask(ctx, cfg, task, idx, onProgress, true, agentRunner)
			completed[idx] = true

			remaining = append(remaining[:i], remaining[i+1:]...)
			progress = true
			break // rescan from the start: the removal shifted remaining
		}
		if !progress {
			// No task could be executed — circular dependency or unresolvable deps
			var pending []string
			for _, idx := range remaining {
				t := tasks[idx]
				pending = append(pending, fmt.Sprintf("task[%d]%s(depends_on:%v)", idx, t.Role, t.DependsOn))
			}
			logx.Printf("ORCHESTRA: deadlock in sequential execution, pending: %v", pending)
			// Mark remaining as failed
			for _, idx := range remaining {
				results[idx] = OrchestraResult{
					TaskIndex:  idx,
					Role:       tasks[idx].Role,
					ModelType:  tasks[idx].ModelType,
					ModelName:  tasks[idx].ModelName,
					Error:      fmt.Sprintf("deadlock: dependency never satisfied (task[%d] role=%s, needs=%v)", idx, tasks[idx].Role, tasks[idx].DependsOn),
					DurationMs: 0,
				}
			}
			break
		}
	}
}

// maxParallelTasks caps concurrent provider calls during parallel execution.
// Without a bound, a large chief plan fans out one HTTP request per task at
// once, which immediately trips provider rate limits (429) and — combined with
// per-task retries — cascades into mostly-failed tasks and a degraded answer.
const maxParallelTasks = 4

func (c *Conductor) executeParallel(ctx context.Context, cfg OrchestraConfig, tasks []OrchestraTask, results []OrchestraResult, onProgress ProgressFn, agentRunner AgentTaskRunner) {
	sem := make(chan struct{}, maxParallelTasks)
	// The model on this computer answers one at a time; more at once would only
	// wait in its queue while their own time limits run out.
	localSem := make(chan struct{}, 1)
	var wg sync.WaitGroup
	for i, task := range tasks {
		wg.Add(1)
		go func(idx int, t OrchestraTask) {
			defer logx.Recover("orchestra.executeParallel task")
			defer wg.Done()
			if IsLocal(t.ModelType) {
				localSem <- struct{}{}
				defer func() { <-localSem }()
			}
			sem <- struct{}{}
			defer func() { <-sem }()
			// Parallel tasks must NOT stream token-by-token: concurrent streams
			// would interleave into one garbled blob. Run without chunk streaming
			// so each task's full result is emitted atomically on completion.
			results[idx] = c.executeSingleTask(ctx, cfg, t, idx, onProgress, false, agentRunner)
		}(i, task)
	}
	wg.Wait()
}

func (c *Conductor) executeSingleTask(ctx context.Context, cfg OrchestraConfig, task OrchestraTask, index int, onProgress ProgressFn, streamChunks bool, agentRunner AgentTaskRunner) OrchestraResult {
	start := time.Now()
	logx.Printf("ORCHESTRA: task %d starting: role=%s model=%s/%s", index, task.Role, task.ModelType, task.ModelName)

	if onProgress != nil {
		c.safeProgress(onProgress, ProgressUpdate{Type: ProgressTaskStart, Role: task.Role, Index: index, ModelType: task.ModelType, ModelName: task.ModelName, Content: fmt.Sprintf(c.t("🎯 **%s** (%s/%s) çalışıyor...\n", "🎯 **%s** (%s/%s) is working...\n"), task.Role, task.ModelType, task.ModelName)})
	}

	var systemPrompt string
	for _, role := range cfg.Roles {
		if role.Role == task.Role {
			systemPrompt = role.SystemPrompt
			break
		}
	}

	result := OrchestraResult{
		TaskIndex: index,
		Role:      task.Role,
		ModelType: task.ModelType,
		ModelName: task.ModelName,
	}

	contextMsg := task.Context
	if contextMsg == "" {
		contextMsg = task.Prompt // fallback for backward compatibility
	}

	if agentRunner != nil {
		content, err := agentRunner(ctx, task, rolePrompt(task.Role, systemPrompt, contextMsg), func(eventJSON string) {
			if onProgress != nil {
				c.safeProgress(onProgress, ProgressUpdate{Type: ProgressTaskChunk, Role: task.Role, Index: index, ModelType: task.ModelType, ModelName: task.ModelName, Content: eventJSON})
			}
		})
		result.DurationMs = time.Since(start).Milliseconds()
		if err != nil {
			logx.Printf("ORCHESTRA: task %d (agent) failed: %v", index, err)
			result.Error = c.describe(err)
			if onProgress != nil {
				c.safeProgress(onProgress, ProgressUpdate{Type: ProgressTaskDone, Role: task.Role, Index: index, ModelType: task.ModelType, ModelName: task.ModelName, DurationMs: result.DurationMs, Error: result.Error})
			}
			return result
		}
		result.Content = content
		result.TokensIn = estimateTokens(systemPrompt + contextMsg)
		result.TokensOut = estimateTokens(content)
		logx.Printf("ORCHESTRA: task %d (agent) OK %dms", index, result.DurationMs)
		if onProgress != nil {
			c.safeProgress(onProgress, ProgressUpdate{Type: ProgressTaskDone, Role: task.Role, Index: index, ModelType: task.ModelType, ModelName: task.ModelName, DurationMs: result.DurationMs, Content: content})
		}
		return result
	}

	p, used, err := c.CreateProviderForType(task.ModelType, task.ModelName)
	if err != nil {
		logx.Printf("ORCHESTRA: task %d (%s/%s) has no provider: %v", index, task.ModelType, task.ModelName, err)
		result.Error = c.describe(err)
		result.DurationMs = time.Since(start).Milliseconds()
		if onProgress != nil {
			c.safeProgress(onProgress, ProgressUpdate{Type: ProgressTaskDone, Role: task.Role, Index: index, ModelType: task.ModelType, ModelName: task.ModelName, DurationMs: result.DurationMs, Error: result.Error})
		}
		return result
	}
	if !IsLocal(task.ModelType) && c.findProviderConfig(task.ModelType) == nil {
		// Another provider stands in: name the one that really answers.
		task.ModelType, task.ModelName = configKey(used), used.Model
		result.ModelType, result.ModelName = task.ModelType, task.ModelName
	}

	messages := []provider.Message{
		provider.TextMessage("system", systemPrompt),
	}
	messages = append(messages, provider.TextMessage("user", contextMsg))

	req := provider.ChatRequest{
		Model:       used.Model,
		Messages:    messages,
		Temperature: 0.7,
		MaxTokens:   8192,
		EffortLevel: used.EffortLevel,
	}

	taskCtx, cancel := context.WithTimeout(ctx, 300*time.Second)
	defer cancel()

	if onProgress != nil && streamChunks {
		streamCh, streamErr := p.ChatCompletionStream(taskCtx, req)
		if streamErr == nil {
			var sb strings.Builder
			var lastErr error
			for chunk := range streamCh {
				if chunk.Error != "" {
					lastErr = fmt.Errorf("stream error: %s", chunk.Error)
					break
				}
				sb.WriteString(chunk.Content)
				c.safeProgress(onProgress, ProgressUpdate{
					Type:      ProgressTaskChunk,
					Role:      task.Role,
					Index:     index,
					ModelType: task.ModelType,
					ModelName: task.ModelName,
					Content:   chunk.Content,
				})
			}
			result.DurationMs = time.Since(start).Milliseconds()
			result.Content = sb.String()
			result.TokensIn = estimateTokens(systemPrompt + contextMsg)
			result.TokensOut = estimateTokens(sb.String())
			if lastErr == nil {
				if onProgress != nil {
					c.safeProgress(onProgress, ProgressUpdate{
						Type:       ProgressTaskDone,
						Role:       task.Role,
						Index:      index,
						ModelType:  task.ModelType,
						ModelName:  task.ModelName,
						DurationMs: result.DurationMs,
						Content:    sb.String(),
					})
				}
				return result
			}
			// BUG-L3: a task whose stream broke mid-flight (a chunk carrying
			// chunk.Error) used to give up immediately here — unlike its two
			// sibling failure paths in this same function (an immediate
			// stream-OPEN failure falls through to the non-streaming retry
			// below; a non-streaming ChatCompletion failure tries fallback
			// providers just below that). Try fallback here too before
			// giving up, same as the non-streaming path does.
			logx.Printf("ORCHESTRA: task %d (%s/%s) stream broke mid-flight: %v", index, task.ModelType, task.ModelName, lastErr)
			if fbResp, fbErr := c.tryFallbackProviders(taskCtx, task, req, index, onProgress); fbErr == nil {
				logx.Printf("ORCHESTRA: task %d (%s) succeeded via fallback provider after mid-stream error", index, task.Role)
				result.Content = fbResp.Content
				result.TokensOut = estimateTokens(fbResp.Content)
				result.DurationMs = time.Since(start).Milliseconds()
				result.Error = ""
				if onProgress != nil {
					c.safeProgress(onProgress, ProgressUpdate{Type: ProgressTaskDone, Role: task.Role, Index: index, ModelType: task.ModelType, ModelName: task.ModelName, DurationMs: result.DurationMs, Content: fbResp.Content})
				}
				return result
			}
			result.Error = c.describe(lastErr)
			if onProgress != nil {
				c.safeProgress(onProgress, ProgressUpdate{
					Type:       ProgressTaskDone,
					Role:       task.Role,
					Index:      index,
					ModelType:  task.ModelType,
					ModelName:  task.ModelName,
					DurationMs: result.DurationMs,
					Error:      result.Error,
				})
			}
			return result
		}
		logx.Printf("ORCHESTRA: stream start failed for %s/%s, falling back to non-streaming: %v", task.ModelType, task.ModelName, streamErr)
	}

	var resp *provider.ChatResponse
	err = c.retryTask(taskCtx, fmt.Sprintf("task/%s/%s", task.Role, task.ModelType), func() error {
		var innerErr error
		resp, innerErr = p.ChatCompletion(taskCtx, req)
		return innerErr
	})
	result.DurationMs = time.Since(start).Milliseconds()
	result.TokensIn = estimateTokens(systemPrompt + contextMsg)
	if err != nil {
		// Try fallback providers when the primary one fails
		if fbResp, fbErr := c.tryFallbackProviders(taskCtx, task, req, index, onProgress); fbErr == nil {
			logx.Printf("ORCHESTRA: task %d (%s) succeeded via fallback provider", index, task.Role)
			result.Content = fbResp.Content
			result.TokensOut = estimateTokens(fbResp.Content)
			result.DurationMs = time.Since(start).Milliseconds()
			result.Error = ""
			if onProgress != nil {
				c.safeProgress(onProgress, ProgressUpdate{Type: ProgressTaskDone, Role: task.Role, Index: index, ModelType: task.ModelType, ModelName: task.ModelName, DurationMs: result.DurationMs, Content: fbResp.Content})
			}
			return result
		}

		logx.Printf("ORCHESTRA: task %d (%s/%s) error: %v", index, task.ModelType, task.ModelName, err)
		result.Error = c.describe(err)
		if onProgress != nil {
			c.safeProgress(onProgress, ProgressUpdate{Type: ProgressTaskDone, Role: task.Role, Index: index, ModelType: task.ModelType, ModelName: task.ModelName, DurationMs: result.DurationMs, Error: result.Error})
		}
	} else {
		logx.Printf("ORCHESTRA: task %d (%s/%s) OK %dms", index, task.ModelType, task.ModelName, result.DurationMs)
		result.Content = resp.Content
		result.TokensOut = estimateTokens(resp.Content)
		if onProgress != nil {
			c.safeProgress(onProgress, ProgressUpdate{Type: ProgressTaskDone, Role: task.Role, Index: index, ModelType: task.ModelType, ModelName: task.ModelName, DurationMs: result.DurationMs, Content: resp.Content})
		}
	}
	return result
}

// tryFallbackProviders attempts the request with the other providers of this
// Orchestra (see fallbackConfigs) when the primary one for a task has failed.
func (c *Conductor) tryFallbackProviders(ctx context.Context, task OrchestraTask, req provider.ChatRequest, index int, onProgress ProgressFn) (*provider.ChatResponse, error) {
	fallbacks := c.fallbackConfigs(task.ModelType)
	if len(fallbacks) == 0 {
		return nil, fmt.Errorf("no fallback providers available")
	}

	for _, cfg := range fallbacks {
		// BUG-H3: the request used to carry task.ModelName — the FAILED
		// provider's model, which is meaningless (often outright invalid) to this
		// different vendor's API, and providers prefer the request's model over
		// their own. cfg.Model is the fallback provider's own configured model.
		fbReq := req
		fbReq.Model = cfg.Model
		fbReq.EffortLevel = cfg.EffortLevel
		fbProv, err := c.pf(cfg)
		if err != nil {
			logx.Printf("ORCHESTRA: fallback provider %s/%s create failed: %v", cfg.Type, cfg.Model, err)
			continue
		}

		logx.Printf("ORCHESTRA: task %d trying fallback provider %s/%s", index, cfg.Type, cfg.Model)
		if onProgress != nil {
			c.safeProgress(onProgress, ProgressUpdate{
				Type:      ProgressTaskStart,
				Role:      task.Role,
				Index:     index,
				ModelType: string(cfg.Type),
				ModelName: cfg.Model,
				Content:   fmt.Sprintf(c.t("🔄 **%s**: yerine %s/%s deneniyor...\n", "🔄 **%s**: trying %s/%s instead...\n"), task.Role, cfg.Type, cfg.Model),
			})
		}

		resp, callErr := fbProv.ChatCompletion(ctx, fbReq)
		if callErr == nil {
			return resp, nil
		}
		logx.Printf("ORCHESTRA: fallback %s/%s also failed: %v", cfg.Type, cfg.Model, callErr)
	}
	return nil, fmt.Errorf("all fallback providers failed")
}

// retryTask calls fn, retrying on all errors (including rate limits) up to 2 times.
// For rate limit errors it uses callWithRetry internally; for other errors it uses a simple backoff.
// Total attempts: up to maxRetries + 1 on top of callWithRetry's own retries.
func (c *Conductor) retryTask(ctx context.Context, label string, fn func() error) error {
	maxRetries := 2
	baseDelay := 3 * time.Second

	var lastErr error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			delay := baseDelay * time.Duration(1<<(attempt-1))
			logx.Printf("ORCHESTRA: %s failed, retrying in %v (attempt %d/%d): %v", label, delay, attempt, maxRetries, lastErr)
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		err := fn()
		if err == nil {
			return nil
		}
		lastErr = err
		// For rate limit errors, use callWithRetry's specialized backoff instead
		if isRateLimitError(err) {
			return callWithRetry(ctx, label, fn)
		}
	}
	return fmt.Errorf("%v (retried %d times)", lastErr, maxRetries)
}

// ─── Synthesis ────────────────────────────────────────────────

func (c *Conductor) synthesize(ctx context.Context, cfg OrchestraConfig, userMessage string, tasks []OrchestraTask, results []OrchestraResult, onProgress ProgressFn) (string, error) {
	// Check task results
	successCount := 0
	for _, r := range results {
		if r.Error == "" && r.Content != "" {
			successCount++
		}
	}

	if successCount == 0 {
		var sb strings.Builder
		sb.WriteString(c.t("Hiçbir görev tamamlanamadı:\n\n", "None of the tasks could be done:\n\n"))
		for _, r := range results {
			sb.WriteString(fmt.Sprintf("- %s (%s): %s\n", r.Role, r.ModelType, r.Error))
		}
		// The callers show and save what was streamed, so it has to go there too.
		if onProgress != nil {
			c.safeProgress(onProgress, ProgressUpdate{Type: ProgressSynthChunk, Content: sb.String()})
		}
		return sb.String(), nil
	}

	var sb strings.Builder
	sb.WriteString("The user's original message:\n")
	sb.WriteString(userMessage)
	sb.WriteString("\n\nThe tasks given to the specialists and their results:\n\n")

	for i, task := range tasks {
		sb.WriteString(fmt.Sprintf("=== Task %d: %s (%s) ===\n", i+1, task.Role, task.ModelType))
		if results[i].Error != "" {
			sb.WriteString(fmt.Sprintf("ERROR: %s\n", results[i].Error))
			sb.WriteString("This task failed and was skipped.\n")
		} else {
			sb.WriteString(fmt.Sprintf("Task: %s\n", task.Context))
			sb.WriteString("Result:\n")
			sb.WriteString(results[i].Content)
		}
		sb.WriteString("\n\n")
	}
	sb.WriteString("Use the results above to write one coherent answer for the user, in the language of the user's message. Say which tasks failed. Keep it short and to the point.")

	synthesisMsg := `You are the conductor of an orchestra of specialists. You turn their results into one answer for the user.
Rules:
- Combine the results that succeeded
- Say which tasks failed
- Answer the user's question directly
- Answer in the language of the user's message
- Write naturally and fluently
- Keep the answer short`

	req := provider.ChatRequest{
		Messages: []provider.Message{
			provider.TextMessage("system", synthesisMsg),
			provider.TextMessage("user", sb.String()),
		},
		Temperature: 0.5,
		MaxTokens:   2048,
	}

	synthCtx, synthCancel := context.WithTimeout(ctx, 300*time.Second)
	defer synthCancel()

	// BUG-H4: this used to call CreateProviderForType once and return
	// immediately on any failure — same zero-fallback-coverage gap as
	// createPlan above. onChunk streams each token to the UI live (as
	// before) via ProgressSynthChunk, since — unlike the chief's raw JSON
	// planning output — synthesis IS the user-facing answer.
	var onChunk func(string)
	if onProgress != nil {
		onChunk = func(chunk string) {
			c.safeProgress(onProgress, ProgressUpdate{Type: ProgressSynthChunk, Content: chunk})
		}
	}
	finalContent, err := c.runChiefWithFallback(synthCtx, "synthesis", cfg.ChiefType, cfg.ChiefModel, req, onProgress, onChunk)
	if err != nil {
		return "", fmt.Errorf("the chief did not answer: %w", err)
	}
	return finalContent, nil
}

// ─── Helpers ───────────────────────────────────────────────────

// rolePrompt is what an agent gets for one task: who it is here, and the task. It
// is one user turn on top of the chat, which has its own system prompt.
func rolePrompt(role RoleName, instructions, task string) string {
	if strings.TrimSpace(instructions) == "" {
		return task
	}
	return fmt.Sprintf("Your role for this task: %s\n%s\n\nThe task:\n%s", role, instructions, task)
}

func (c *Conductor) buildRoleInfo(cfg OrchestraConfig) string {
	var sb strings.Builder
	for _, role := range cfg.Roles {
		if role.Enabled {
			custom := ""
			if !IsBuiltinRole(role.Role) {
				custom = " (custom)"
			}
			prompt := truncate.Text(role.SystemPrompt, 100)
			sb.WriteString(fmt.Sprintf("- %s%s: model=%s, prompt=%s\n", role.Role, custom, role.ModelType, prompt))
			sb.WriteString("\n")
		}
	}
	return sb.String()
}

// estimateTokens provides a rough token count estimate.
// Uses word-based heuristic: ~1.3 tokens per word for mixed text (code + natural language).
// This is more accurate than len(text)/4 which fails for multi-byte and code-heavy text.
func estimateTokens(s string) int {
	if s == "" {
		return 0
	}
	wordCount := len(strings.Fields(s))
	charCount := len(s)
	// Heuristic: tokens ≈ words * 1.3, but ensure minimum based on chars
	fromWords := int(float64(wordCount) * 1.3)
	fromChars := charCount / 6 // lower bound: ~6 chars per token for dense code
	if fromWords > fromChars {
		return fromWords
	}
	return fromChars
}

func extractJSON(text string) string {
	// Strategy 1: ```json ... ``` block
	if idx := strings.Index(text, "```json"); idx >= 0 {
		start := idx + 7
		if end := strings.Index(text[start:], "```"); end >= 0 {
			return strings.TrimSpace(text[start : start+end])
		}
	}
	// Strategy 2: ``` ... ``` block (any language or no language tag)
	if idx := strings.Index(text, "```"); idx >= 0 {
		start := idx + 3
		if nl := strings.Index(text[start:], "\n"); nl >= 0 {
			start += nl + 1
		}
		if end := strings.Index(text[start:], "```"); end >= 0 {
			extracted := strings.TrimSpace(text[start : start+end])
			// Validate it looks like JSON
			if strings.HasPrefix(extracted, "{") || strings.HasPrefix(extracted, "[") {
				return extracted
			}
		}
	}
	// Strategy 3: bare JSON object or array — try whichever appears first
	braceIdx := strings.Index(text, "{")
	bracketIdx := strings.Index(text, "[")
	if braceIdx >= 0 && (bracketIdx < 0 || braceIdx < bracketIdx) {
		depth := 0
		for i := braceIdx; i < len(text); i++ {
			switch text[i] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					return text[braceIdx : i+1]
				}
			}
		}
	}
	if bracketIdx >= 0 && (braceIdx < 0 || bracketIdx < braceIdx) {
		depth := 0
		for i := bracketIdx; i < len(text); i++ {
			switch text[i] {
			case '[':
				depth++
			case ']':
				depth--
				if depth == 0 {
					return text[bracketIdx : i+1]
				}
			}
		}
	}
	return text
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// retryPattern matches "try again in Xs" or "try again in X.Ys" from rate limit errors.
var retryPattern = regexp.MustCompile(`try again in ([\d.]+)s`)

// callWithRetry calls fn, retrying on rate limit errors with exponential backoff.
func callWithRetry(ctx context.Context, label string, fn func() error) error {
	maxRetries := 3
	baseDelay := 5 * time.Second

	var lastErr error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			// Parse retry duration from error if available
			delay := baseDelay * time.Duration(1<<(attempt-1)) // exponential: 5s, 10s, 20s
			if matches := retryPattern.FindStringSubmatch(lastErr.Error()); len(matches) > 1 {
				if d, err := time.ParseDuration(matches[1] + "s"); err == nil {
					delay = d + time.Duration(rand.Intn(3))*time.Second // add jitter
				}
			}
			logx.Printf("ORCHESTRA: %s rate limited, retrying in %v (attempt %d/%d)", label, delay, attempt, maxRetries)

			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}

		err := fn()
		if err == nil {
			return nil
		}
		lastErr = err

		if !isRateLimitError(err) {
			return err
		}
	}
	return fmt.Errorf("%w after %d retries: %v", provider.ErrRateLimited, maxRetries, lastErr)
}

// isRateLimitError checks if an error is a rate limit error.
func isRateLimitError(err error) bool {
	if err == nil {
		return false
	}
	if strings.Contains(err.Error(), "rate_limit_exceeded") ||
		strings.Contains(err.Error(), "Rate limit") ||
		strings.Contains(err.Error(), "rate limit") ||
		strings.Contains(err.Error(), "Request too large") ||
		strings.Contains(err.Error(), "Too Many Requests") ||
		strings.Contains(err.Error(), "TooManyRequests") ||
		strings.Contains(err.Error(), "Please slow down") ||
		strings.Contains(err.Error(), "slowdown") ||
		strings.Contains(err.Error(), "429") ||
		strings.Contains(err.Error(), "503") {
		return true
	}
	return false
}

package app

import (
	"context"
	"fmt"
	"memo/internal/logx"
	"os"
	"strings"
	"time"

	"memo/internal/config"
	"memo/internal/llama"
	"memo/internal/provider"
)

// startLlamaWithCPUFallback starts srv and waits for it to become ready. If
// the initial GPU/Vulkan-enabled attempt fails during model load with a
// GPU/Vulkan/VRAM error (for example Vulkan ErrorDeviceLost on an integrated
// GPU when loading a large model), it retries once on host CPU (--device none)
// before giving up. The error keeps its reason (llama.ReasonOf); localStartError
// words it for the person.
func startLlamaWithCPUFallback(ctx context.Context, srv *llama.Server, binaryPath, modelPath string, ctxSize, port, gpuLayers int, engineMode string, timeout time.Duration) error {
	if err := srv.Start(binaryPath, modelPath, ctxSize, port, gpuLayers, false, engineMode); err != nil {
		return err
	}
	err := srv.WaitReadyContext(ctx, timeout)
	if err == nil {
		return nil
	}
	_ = srv.Stop()
	if ctx.Err() == nil && engineMode != "cpu" && gpuLayers != 0 && llama.IsGPUStartupFailure(srv.StartupFailureTail()) {
		logx.Printf("llama: GPU/Vulkan model load failed — retrying on CPU (--device none)")
		if err := srv.Start(binaryPath, modelPath, ctxSize, port, 0, false, "cpu"); err != nil {
			return err
		}
		if err := srv.WaitReadyContext(ctx, timeout); err != nil {
			_ = srv.Stop()
			return err
		}
		return nil
	}
	return err
}

// GetLocalModelStatus returns the current llama server status, including the model
// that is being loaded and, when nothing runs, the one the next chat message will
// start.
func (a *App) GetLocalModelStatus() llama.ServerStatus {
	if path := a.localModel.loadingPath(); path != "" {
		// The process may live already but cannot answer yet. The engine itself is
		// not asked: it is busy starting and would keep the status waiting.
		return llama.ServerStatus{ModelPath: path, Starting: localModelLabel(path)}
	}
	st := a.engineStatus()
	if !st.Running && a.llamaServer != nil {
		if spec, ok := a.rememberedLocalModel(); ok {
			st.NextModel = localModelLabel(spec.path)
		}
	}
	return st
}

// engineStatus is the status of the server that answers local chat messages.
// When Memo Swarm's coordinator is running, report that server instead so
// EngineStrip / model status reflect the process chat is actually using.
func (a *App) engineStatus() llama.ServerStatus {
	a.swarmMu.Lock()
	swarmSrv := a.swarmServer
	a.swarmMu.Unlock()

	if swarmSrv != nil && swarmSrv.IsRunning() {
		st := swarmSrv.GetStatus()
		// Prefix so the status strip is obviously "swarm", not a normal local load.
		if st.ModelName != "" && !strings.HasPrefix(st.ModelName, "swarm · ") {
			st.ModelName = "swarm · " + st.ModelName
		} else if st.ModelName == "" {
			st.ModelName = "swarm"
		}
		return st
	}
	if a.llamaServer == nil {
		return llama.ServerStatus{}
	}
	return a.llamaServer.GetStatus()
}

// DetectGPU probes GPU availability.
func (a *App) DetectGPU() llama.GPUInfo {
	return llama.DetectGPU()
}

// GetLlamaConfig returns the llama configuration.
func (a *App) GetLlamaConfig() config.LlamaConfig {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return a.cfg.Llama
}

// UpdateLlamaConfig merges partial updates into the llama configuration.
// Temperature/TopP/MaxTokens are pointers (see LlamaConfigUpdate) precisely
// so an explicit 0 — greedy decoding, or "no token limit" — can be applied;
// a nil pointer means the caller didn't send that field at all.
func (a *App) UpdateLlamaConfig(cfg config.LlamaConfigUpdate) error {
	a.cfgMu.Lock()
	if cfg.EngineMode != "" {
		a.cfg.Llama.EngineMode = cfg.EngineMode
	}
	if cfg.BinaryPath != "" {
		a.cfg.Llama.BinaryPath, a.cfg.Llama.BinaryPathBy = cfg.BinaryPath, ""
	}
	if cfg.Port != 0 {
		a.cfg.Llama.Port = cfg.Port
	}
	if cfg.EmbeddingPort != 0 {
		a.cfg.Llama.EmbeddingPort = cfg.EmbeddingPort
	}
	if cfg.CtxSize != 0 {
		a.cfg.Llama.CtxSize = cfg.CtxSize
	}
	if cfg.MaxHistory != 0 {
		a.cfg.Llama.MaxHistory = cfg.MaxHistory
	}
	if cfg.ModelsDir != "" {
		a.cfg.Llama.ModelsDir = cfg.ModelsDir
	}
	if cfg.Temperature != nil {
		a.cfg.Llama.Temperature = *cfg.Temperature
	}
	if cfg.TopP != nil {
		a.cfg.Llama.TopP = *cfg.TopP
	}
	if cfg.MaxTokens != nil {
		a.cfg.Llama.MaxTokens = *cfg.MaxTokens
	}
	if cfg.EffortLevel != nil {
		a.cfg.Llama.EffortLevel = *cfg.EffortLevel
	}
	if cfg.ChatAutoStart != nil {
		a.cfg.Llama.ChatAutoStart = *cfg.ChatAutoStart
	}
	a.cfgMu.Unlock()
	return a.saveConfig()
}

// SetLlamaBinaryPath updates the path to the llama.cpp binary.
func (a *App) SetLlamaBinaryPath(path string) error {
	return a.updateConfig(func(cfg *config.AppConfig) { cfg.Llama.BinaryPath, cfg.Llama.BinaryPathBy = path, "" })
}

// CheckLlamaInstallation reports whether the llama.cpp binary is installed.
func (a *App) CheckLlamaInstallation() bool {
	a.cfgMu.RLock()
	binaryPath := a.cfg.Llama.BinaryPath
	a.cfgMu.RUnlock()
	return a.llamaInstaller.IsInstalled(binaryPath)
}

// SkipLlamaGPUInstall creates a .force_cpu marker to bypass GPU detection.
func (a *App) SkipLlamaGPUInstall() error {
	if err := os.MkdirAll(config.DataDir(), 0755); err != nil {
		return err
	}
	forceCPUFile := config.DataPath(".force_cpu")
	f, err := os.Create(forceCPUFile)
	if err != nil {
		return err
	}
	f.Close()
	logx.Info("Created .force_cpu bypass file. Future starts will use CPU.")
	return nil
}

// autoStartEmbeddingModel shares the supervisor gate, including manual-stop intent.
func (a *App) autoStartEmbeddingModel() {
	a.startupEmbeddingModel()
}

// isEmbeddingModelPath reports whether the given model path is tagged as an embedding model.
func (a *App) isEmbeddingModelPath(modelPath string) bool {
	if a.modelStore == nil {
		return false
	}
	for _, m := range a.modelStore.ListLocalModels() {
		if m.Path == modelPath {
			return m.IsEmbedding
		}
	}
	return false
}

// resolveAgentProviderForLlama builds a one-off local router pointing at the llama-server.
// It is used by the embedding server startup path to avoid circular dependencies.
//
// contextTokens should be the server's real running window (llama.Server.
// CtxSize(), post-clampContextSize) whenever the router is going to feed an
// agent turn's own token budgeting (modelContextWindow in
// internal/agent/executor.go) — 0 there falls all the way through to that
// function's 128*1024 default, same bug class as resolveAgentProvider's
// identical fix in llm.go (found live: an agent-mode turn on a 4096-ctx
// local model produced an 18147-token request). Embedding-only callers that
// never reach an agent turn can safely pass 0.
func resolveLocalLlamaRouter(baseURL, modelName string, contextTokens int) *provider.Router {
	cfg := provider.ProviderConfig{
		Type:          provider.ProviderLlamaCPP,
		Name:          "Local (llama.cpp)",
		BaseURL:       baseURL,
		Model:         modelName,
		Enabled:       true,
		ContextTokens: contextTokens,
	}
	return provider.NewRouter([]provider.ProviderConfig{cfg})
}

// localModelOffError says, in the interface language, that something must run on
// the local model and none is running. orchestraErrText finds it in the
// technical wrapping of an Orchestra failure.
type localModelOffError struct{ msg string }

func (e *localModelOffError) Error() string { return e.msg }

// localLlamaAgentRouter builds a single-provider router for the running local
// llama.cpp server — the "local" choice for a planexec role model. Errors if
// no local model is loaded.
func (a *App) localLlamaAgentRouter() (*provider.Router, string, string, error) {
	if a.llamaServer == nil || !a.llamaServer.IsRunning() {
		return nil, "", "", &localModelOffError{msg: a.t(
			"Burada yerel model seçili ama şu an çalışan bir model yok. Modeller bölümünden birini başlat ya da başka bir model seç. Yazdıkların başka bir yere gönderilmedi.",
			"The local model is chosen here, but none is running. Start one under Models or choose another model. Nothing was sent anywhere else.")}
	}
	status := a.llamaServer.GetStatus()
	modelName := status.ModelName
	if modelName == "" {
		modelName = provider.DefaultModels[provider.ProviderLlamaCPP]
	}
	return resolveLocalLlamaRouter(a.llamaServer.GetBaseURL(), modelName, a.llamaServer.CtxSize()), modelName, "", nil
}

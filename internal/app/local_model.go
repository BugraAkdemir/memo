package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"memo/internal/api"
	"memo/internal/config"
	"memo/internal/llama"
	"memo/internal/logx"
)

// The local chat model just works.
//
// It used to be the person's job to start it: after the setup, after every
// restart, after picking "Local" in the model menu. Now Memo remembers the last
// one that ran and starts it by itself when it is needed (ensureLocalModel), and
// at launch when the last session used it (autoStartLocalModel). Only one model
// runs at a time, so starting another one replaces it.

// localModelLoadTimeout is how long a model may take to load.
const localModelLoadTimeout = 180 * time.Second

// localModelStatusPrefix starts the stream status ("status" chunk) of a message
// that waits for its model; the model's name follows.
const localModelStatusPrefix = "model_starting:"

// localModelSpec is how one local chat model is started.
type localModelSpec struct {
	path      string
	ctxSize   int // 0 = the largest window that fits in the free memory
	port      int // 0 = the configured one
	gpuLayers int // -1 = automatic
}

// localModelLabel is a model file's name as shown to a person.
func localModelLabel(path string) string {
	return strings.TrimSuffix(filepath.Base(path), ".gguf")
}

// localModelState is what App knows about its one local chat model.
type localModelState struct {
	run sync.Mutex // held for a whole start or stop

	mu       sync.Mutex // guards the fields below
	loading  string     // path of the model being loaded, "" when none
	cancel   context.CancelFunc
	current  localModelSpec // what runs now, zero when nothing does
	failed   error          // the last failed load ...
	failedAt time.Time      // ... and when, so messages that waited for it share the answer
}

func (s *localModelState) begin(path string, cancel context.CancelFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loading, s.cancel, s.current = path, cancel, localModelSpec{}
}

func (s *localModelState) end(running localModelSpec, failure error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loading, s.cancel, s.current = "", nil, running
	if failure != nil {
		s.failed, s.failedAt = failure, time.Now()
	} else {
		s.failed = nil
	}
}

func (s *localModelState) stopped() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current = localModelSpec{}
}

func (s *localModelState) loadingPath() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loading
}

func (s *localModelState) running() localModelSpec {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current
}

// failedSince returns the error of a load that failed after asked, or a moment
// before it: one message asks twice, while its status is shown and when its turn
// is built. A load somebody stopped answers only those who were waiting for it.
func (s *localModelState) failedSince(asked time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed == nil {
		return nil
	}
	if !errors.Is(s.failed, context.Canceled) {
		asked = asked.Add(-3 * time.Second)
	}
	if s.failedAt.Before(asked) {
		return nil
	}
	return s.failed
}

// makeWay ends the load in progress unless it is path that is loading.
func (s *localModelState) makeWay(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil && s.loading != path {
		s.cancel()
	}
}

// WordedError is a failure said in a sentence in the UI language, like why a local
// model did not start. The code is stable and lets a client recognize the
// sentence as one that can be shown as it is.
type WordedError struct {
	code  string
	text  string
	cause error
}

func (e *WordedError) Error() string { return e.text }
func (e *WordedError) Unwrap() error { return e.cause }

// ErrorCode is the stable code of the reason (see internal/webserver writeWordedError).
func (e *WordedError) ErrorCode() string { return e.code }

const localCodeFileMissing = "file_missing"

// localStartError words a failed start for the person. The sentences avoid what
// FriendlyError looks for ("timed out", "not found", ...), so the chat shows them
// unchanged instead of as a provider's failure.
func (a *App) localStartError(err error) error {
	if err == nil || errors.Is(err, context.Canceled) {
		return err
	}
	var known *WordedError
	if errors.As(err, &known) {
		return err
	}
	reason := llama.ReasonOf(err)
	var text string
	switch reason {
	case llama.ReasonEngineMissing:
		text = a.t("Yerel modelleri çalıştıran motor (llama-server) bu bilgisayarda yok. Ayarlar'dan kurabilirsin.",
			"The engine that runs local models (llama-server) is not on this computer. You can install it in Settings.")
	case llama.ReasonPermission:
		text = a.t("Motor başlatılamadı: motor dosyasının çalıştırma izni yok ya da bir güvenlik programı engelliyor.",
			"The engine could not be started: its file may not be run, or a security program is blocking it.")
	case llama.ReasonLibraryMissing:
		text = a.t("Motorun ihtiyaç duyduğu bir sistem kütüphanesi eksik. Ayarlar'dan motoru yeniden kur.",
			"A system library the engine needs is missing. Reinstall the engine in Settings.")
	case llama.ReasonOutOfMemory:
		text = a.t("Bu model için yeterli boş bellek yok. Daha küçük bir model seç ya da başka programları kapatıp tekrar dene.",
			"There is not enough free memory for this model. Pick a smaller one, or close other programs and try again.")
	case llama.ReasonModelDamaged:
		text = a.t("Model dosyası eksik ya da bozuk. Modeller ekranından silip yeniden indir.",
			"The model file is incomplete or damaged. Delete it on the Models screen and download it again.")
	case llama.ReasonModelUnsupported:
		text = a.t("Bu bilgisayardaki motor bu modeli tanımıyor. Memo'yu güncelle ya da başka bir model seç.",
			"The engine on this computer does not know this model. Update Memo or pick another model.")
	case llama.ReasonTimeout:
		text = a.t("Model 3 dakikada yüklenemedi. Daha küçük bir model dene.",
			"The model did not finish loading within 3 minutes. Try a smaller one.")
	default:
		text = a.t("Motor, modeli yüklerken kapandı. Tekrar dene; sürerse başka bir model seç.",
			"The engine closed while loading the model. Try again; if it keeps happening, pick another model.")
	}
	return &WordedError{code: string(reason), text: text, cause: err}
}

// StartLocalModel loads modelPath and makes it the local chat model, in place of
// the one that runs now. ctxSize 0 keeps what was chosen for this model before, a
// negative one goes back to automatic. When the new model does not start, the
// previous one is brought back.
func (a *App) StartLocalModel(modelPath string, ctxSize, port, gpuLayers int) error {
	if a.isEmbeddingModelPath(modelPath) {
		return errors.New(a.t("Bu bir hafıza (embedding) modeli; sohbet edemez. Hafıza modeli olarak başlat.",
			"This is a memory (embedding) model; it cannot chat. Start it as the memory model."))
	}
	spec := localModelSpec{path: modelPath, ctxSize: max(ctxSize, 0), port: port, gpuLayers: gpuLayers}
	if ctxSize == 0 {
		spec.ctxSize = a.localContextSetting(modelPath)
	}

	a.localModel.makeWay(modelPath)
	a.localModel.run.Lock()
	defer a.localModel.run.Unlock()

	previous := a.localModel.running()
	if previous == spec && a.llamaServer.IsRunning() {
		return nil
	}
	if err := a.loadLocalModelLocked(spec); err != nil {
		if previous.path != "" && !a.llamaServer.IsRunning() && !errors.Is(err, context.Canceled) {
			goRecover("restoreLocalModel", func() { a.restoreLocalModel(previous) })
			var worded *WordedError
			if errors.As(err, &worded) {
				return &WordedError{code: worded.code, cause: worded.cause, text: worded.text + " " +
					fmt.Sprintf(a.t("%s yeniden başlatılıyor.", "Starting %s again."), localModelLabel(previous.path))}
			}
		}
		return err
	}
	a.rememberLocalModel(spec, ctxSize)
	return nil
}

// loadLocalModelLocked replaces the running chat model with spec and points the
// chat client at it. The caller holds localModel.run.
func (a *App) loadLocalModelLocked(spec localModelSpec) error {
	if _, err := os.Stat(spec.path); err != nil {
		// Checked before anything is stopped: a bad path must not cost the model
		// that is running.
		return &WordedError{code: localCodeFileMissing, cause: err, text: a.t(
			"Model dosyası artık yerinde yok. Modeller ekranından yeniden indir ya da başka bir model seç.",
			"The model file is no longer there. Download it again on the Models screen or pick another model.")}
	}

	parent := a.lifecycleCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	a.localModel.begin(spec.path, cancel)

	a.cfgMu.RLock()
	binaryPath := a.cfg.Llama.BinaryPath
	engineMode := a.cfg.Llama.EngineMode
	timeoutSeconds := a.cfg.API.TimeoutSeconds
	port := spec.port
	if port <= 0 {
		port = a.cfg.Llama.Port
	}
	a.cfgMu.RUnlock()

	err := a.unloadLocalModel()
	if err == nil {
		err = startLlamaWithCPUFallback(ctx, a.llamaServer, binaryPath, spec.path, spec.ctxSize, port, spec.gpuLayers, engineMode, localModelLoadTimeout)
		noteLocalStartFail("llama", err)
	}
	if err != nil {
		err = a.localStartError(err)
		a.localModel.end(localModelSpec{}, err)
		return err
	}

	newBaseURL := a.llamaServer.GetBaseURL()
	a.clientMu.Lock()
	a.client = api.NewClient(newBaseURL, timeoutSeconds)
	a.clientMu.Unlock()
	a.localModel.end(spec, nil)
	logx.Printf("API client redirected to local llama-server: %s", newBaseURL)

	if memEnabled := a.GetMemoryEnabled(); memEnabled && a.llamaEmbedServer != nil && !a.llamaEmbedServer.IsRunning() {
		// Not waited for: the chat model is ready, and loading the memory model
		// (or downloading it) can take minutes.
		goRecover("autoStartEmbeddingModel", a.autoStartEmbeddingModel)
	} else if !memEnabled {
		logx.Info("Memory disabled — skipping embedding model auto-start")
	}
	return nil
}

// unloadLocalModel stops the chat engine and points the chat client back at the
// configured address. The caller holds localModel.run.
func (a *App) unloadLocalModel() error {
	if err := a.llamaServer.Stop(); err != nil {
		return err
	}
	a.localModel.stopped()
	a.cfgMu.RLock()
	timeoutSeconds := a.cfg.API.TimeoutSeconds
	a.cfgMu.RUnlock()
	a.clientMu.Lock()
	a.client = api.NewClient(a.originalBaseURL, timeoutSeconds)
	a.clientMu.Unlock()
	return nil
}

// restoreLocalModel brings back the model another one failed to replace.
func (a *App) restoreLocalModel(spec localModelSpec) {
	a.localModel.run.Lock()
	defer a.localModel.run.Unlock()
	if a.llamaServer.IsRunning() {
		return // the person started something else meanwhile
	}
	if err := a.loadLocalModelLocked(spec); err != nil {
		logx.Printf("local model: could not go back to %s: %v", localModelLabel(spec.path), err)
	}
}

// StopLocalModel stops the running local model and reverts the API client. The
// person asked for it, so it is not started again at the next launch.
func (a *App) StopLocalModel() error {
	a.localModel.makeWay("")
	a.localModel.run.Lock()
	defer a.localModel.run.Unlock()

	if err := a.unloadLocalModel(); err != nil {
		return err
	}
	logx.Printf("API client reverted to: %s", a.originalBaseURL)
	if err := a.updateConfig(func(cfg *config.AppConfig) { cfg.Llama.ChatModelActive = false }); err != nil {
		logx.Printf("local model: could not save the stop: %v", err)
	}
	if st := a.llamaServer.GetStatus(); st.Running && st.PID == 0 {
		return fmt.Errorf(a.t("%d portundaki model sunucusunu Memo başlatmadı, bu yüzden kapatmadı. Onu başlatan programdan kapat.",
			"Memo did not start the model server on port %d, so it left it running. Close it in the program that started it."), st.Port)
	}

	if a.llamaEmbedServer != nil && !a.llamaEmbedServer.IsRunning() {
		a.clientMu.RLock()
		client := a.client
		a.clientMu.RUnlock()
		a.reinitMemoryStore(client, a.cfg.API.EmbeddingModel)
	}
	return nil
}

// pauseLocalModel stops the chat model for an engine update and returns how to
// start it again. Unlike StopLocalModel it is not the person's choice.
func (a *App) pauseLocalModel() (localModelSpec, error) {
	a.localModel.makeWay("")
	a.localModel.run.Lock()
	defer a.localModel.run.Unlock()
	spec := a.localModel.running()
	return spec, a.unloadLocalModel()
}

// localContextSetting is the context window the person chose for the model at
// path, 0 when Memo decides.
func (a *App) localContextSetting(path string) int {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return contextSettingFor(a.cfg.Llama, path)
}

func contextSettingFor(cfg config.LlamaConfig, path string) int {
	if s, ok := cfg.ModelSettings[path]; ok && s.CtxSize != 0 {
		return max(s.CtxSize, 0) // negative = automatic, chosen on purpose
	}
	// Up to 5.2 there was one figure for all models. Whoever changed it meant it;
	// 4096 was the default of older versions and is still in many config files.
	switch cfg.CtxSize {
	case 0, 4096, config.DefaultLlamaCtxSize:
		return 0
	}
	return max(cfg.CtxSize, 0)
}

// rememberLocalModel saves spec as the model to start next time. ctxChoice is the
// window the person asked for now: 0 leaves the saved one alone.
func (a *App) rememberLocalModel(spec localModelSpec, ctxChoice int) {
	err := a.updateConfig(func(cfg *config.AppConfig) {
		cfg.Llama.LastModelPath = spec.path
		cfg.Llama.ChatModelActive = true
		// A new map every time: GetLlamaConfig hands out copies of the struct,
		// which share the old one.
		settings := make(map[string]config.LocalModelSettings, len(cfg.Llama.ModelSettings)+1)
		for path, s := range cfg.Llama.ModelSettings {
			settings[path] = s
		}
		s := settings[spec.path]
		if ctxChoice != 0 {
			s.CtxSize = ctxChoice
		}
		s.GPULayers = spec.gpuLayers
		settings[spec.path] = s
		cfg.Llama.ModelSettings = settings
	})
	if err != nil {
		logx.Printf("local model: could not remember %s: %v", localModelLabel(spec.path), err)
	}
}

// rememberedLocalModel is the model to start when one is needed: the last one
// used, or the newest chat model on disk when none was used yet.
func (a *App) rememberedLocalModel() (localModelSpec, bool) {
	if a.cfg == nil {
		return localModelSpec{}, false
	}
	a.cfgMu.RLock()
	path := a.cfg.Llama.LastModelPath
	a.cfgMu.RUnlock()
	if !isRegularFile(path) {
		path = ""
		if a.modelStore != nil {
			var newest time.Time
			for _, m := range a.modelStore.ListLocalModels() {
				if m.IsEmbedding || m.MissingParts > 0 {
					continue
				}
				if fi, err := os.Stat(m.Path); err == nil && (path == "" || fi.ModTime().After(newest)) {
					path, newest = m.Path, fi.ModTime()
				}
			}
		}
	}
	if path == "" {
		return localModelSpec{}, false
	}
	spec := localModelSpec{path: path, ctxSize: a.localContextSetting(path), gpuLayers: -1}
	a.cfgMu.RLock()
	if s, ok := a.cfg.Llama.ModelSettings[path]; ok {
		spec.gpuLayers = s.GPULayers
	}
	a.cfgMu.RUnlock()
	return spec, true
}

func isRegularFile(path string) bool {
	if path == "" {
		return false
	}
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// localEngineAnswers reports whether a chat message goes to Memo's own local
// engine: no provider is selected, Orchestra is off, and the configured address
// is the engine's (a hand-written api.base_url can point at another server).
func (a *App) localEngineAnswers() bool {
	if a.llamaServer == nil || a.cfg == nil || a.GetActiveProvider() != "" {
		return false
	}
	if a.orchestraConductor != nil && a.orchestraConductor.Config().Enabled {
		return false
	}
	if a.originalBaseURL == "" {
		return true
	}
	u, err := url.Parse(a.originalBaseURL)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return false
	}
	a.cfgMu.RLock()
	port := a.cfg.Llama.Port
	a.cfgMu.RUnlock()
	return u.Port() == strconv.Itoa(port) || a.originalBaseURL == config.DefaultAPIBaseURL
}

// localTurn reports whether a chat turn is answered by Memo's local engine right
// now. A local model that merely runs beside the selected provider does not make
// it a local turn: its small window has nothing to do with the provider's.
func (a *App) localTurn() bool {
	return a.llamaServer != nil && a.GetActiveProvider() == "" && a.llamaServer.IsRunning()
}

// localModelRunning reports whether something answers local chat messages now:
// Memo's engine, the swarm, or a server started outside Memo on the same port.
func (a *App) localModelRunning() bool {
	return a.localModel.loadingPath() == "" && a.engineStatus().Running
}

// localModelToStart is the model the next chat message has to wait for. ok is
// false when nothing has to start: one runs, another provider answers, or there
// is no model on this computer.
func (a *App) localModelToStart() (spec localModelSpec, ok bool) {
	if !a.localEngineAnswers() || a.localModelRunning() {
		return localModelSpec{}, false
	}
	if path := a.localModel.loadingPath(); path != "" {
		return localModelSpec{path: path, gpuLayers: -1}, true
	}
	return a.rememberedLocalModel()
}

// ensureLocalModel starts the remembered model when a chat message needs it, and
// waits until it is ready. Giving up the wait (the person pressed stop) does not
// end the load: the next message will want the model too.
func (a *App) ensureLocalModel(ctx context.Context) error {
	if !a.localEngineAnswers() || a.localModelRunning() {
		return nil
	}
	_, ok := a.localModelToStart()
	if text := a.chosenModelOnTheWay(); text != "" && (!ok || !a.CheckLlamaInstallation()) {
		return errors.New(text)
	}
	if !ok {
		return errors.New(a.t("Henüz bir model yok. Modeller ekranından bir model indir ya da Ayarlar'dan bir API sağlayıcısı ekle.",
			"There is no model yet. Download one on the Models screen or add an API provider in Settings."))
	}
	asked := time.Now()
	done := make(chan error, 1)
	go func() {
		err := errors.New(a.t("Model başlatılamadı. Tekrar dene.", "The model could not be started. Try again."))
		defer func() { done <- err }()
		defer recoverPanic("ensureLocalModel")
		err = a.startRememberedLocalModel(asked)
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// startRememberedLocalModel loads the remembered model unless one runs by the
// time it is this call's turn. asked is when the model was asked for: a load that
// failed since then answers this call too (failedSince), instead of a second
// attempt of several minutes at the same thing.
func (a *App) startRememberedLocalModel(asked time.Time) error {
	a.localModel.run.Lock()
	defer a.localModel.run.Unlock()
	if a.localModelRunning() {
		return nil
	}
	if err := a.localModel.failedSince(asked); err != nil {
		return err
	}
	spec, ok := a.rememberedLocalModel()
	if !ok {
		return nil
	}
	logx.Printf("local model: starting %s", localModelLabel(spec.path))
	if err := a.loadLocalModelLocked(spec); err != nil {
		return err
	}
	a.rememberLocalModel(spec, 0)
	return nil
}

// StartRememberedLocalModel starts the local model in the background when the
// person switched to it, and returns the model's name ("" when nothing had to
// start). The model menu and the setup's last step use it.
func (a *App) StartRememberedLocalModel() string {
	spec, ok := a.localModelToStart()
	if !ok {
		return ""
	}
	asked := time.Now()
	goRecover("startRememberedLocalModel", func() {
		if err := a.startRememberedLocalModel(asked); err != nil && !errors.Is(err, context.Canceled) {
			logx.Printf("local model: %s did not start: %v", localModelLabel(spec.path), err)
			a.emitEvent("model:error", err.Error())
		}
	})
	return localModelLabel(spec.path)
}

// autoStartLocalModel runs once at launch: the last session used the local model
// and the person did not stop it or turn this off in Settings.
func (a *App) autoStartLocalModel() {
	a.cfgMu.RLock()
	llamaCfg := a.cfg.Llama
	a.cfgMu.RUnlock()
	if !llamaCfg.ChatAutoStart || !llamaCfg.ChatModelActive || !isRegularFile(llamaCfg.LastModelPath) || !a.localEngineAnswers() {
		return
	}
	// Taken back until the model has loaded (rememberLocalModel sets it again): a
	// model that brings the whole computer down must not do it at every launch.
	if err := a.updateConfig(func(cfg *config.AppConfig) { cfg.Llama.ChatModelActive = false }); err != nil {
		logx.Printf("local model: could not save the launch mark: %v", err)
	}
	err := a.startRememberedLocalModel(time.Now())
	switch {
	case err == nil:
	case errors.Is(err, context.Canceled):
		if a.lifecycleCtx != nil && a.lifecycleCtx.Err() != nil {
			// Memo was closed while the model was still loading: not its fault.
			_ = a.updateConfig(func(cfg *config.AppConfig) { cfg.Llama.ChatModelActive = true })
		}
	default:
		logx.Printf("local model: auto-start failed: %v", err)
		a.emitEvent("model:error", err.Error())
	}
}

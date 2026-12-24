package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"memo/internal/agent"
	"memo/internal/config"
	"memo/internal/identity"
	"memo/internal/llama"
	"memo/internal/modelstore"
	"memo/internal/provider"
	"memo/internal/sessions"
)

// newLocalModelApp is an App with a real child process in place of llama-server
// (testdata/llama-server) and an empty models folder.
func newLocalModelApp(t *testing.T) (a *App, modelsDir string) {
	t.Helper()
	root := t.TempDir()
	binary := filepath.Join(root, "llama-server")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", binary, "./testdata/llama-server").CombinedOutput(); err != nil {
		t.Fatalf("build helper: %v\n%s", err, out)
	}

	t.Setenv("MEMO_DATA_DIR", filepath.Join(root, "data"))
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	if err := os.MkdirAll(config.DataDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(root, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	modelsDir = filepath.Join(root, "models")
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg.Llama.BinaryPath, cfg.Llama.EngineMode, cfg.Llama.Port = binary, "cpu", port
	cfg.Llama.ModelsDir = modelsDir
	cfg.Memory.MemoryEnabled = false

	ctx, cancel := context.WithCancel(context.Background())
	a = &App{
		cfg:             cfg,
		lifecycleCtx:    ctx,
		lifecycleCancel: cancel,
		llamaServer:     llama.NewServer(port, cfg.Llama.CtxSize),
		modelStore:      modelstore.New(modelsDir),
	}
	t.Cleanup(func() {
		cancel()
		a.localModel.run.Lock()
		defer a.localModel.run.Unlock()
		_ = a.llamaServer.Stop()
	})
	return a, modelsDir
}

func addModel(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("fake model"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func startsOf(path string) []string {
	b, _ := os.ReadFile(path + ".starts")
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Pressing Start on a second model while one runs used to fail for ever.
func TestStartLocalModel_ReplacesTheRunningOne(t *testing.T) {
	a, dir := newLocalModelApp(t)
	first, second := addModel(t, dir, "first.gguf"), addModel(t, dir, "second.gguf")

	if err := a.StartLocalModel(first, 0, 0, -1); err != nil {
		t.Fatalf("first model: %v", err)
	}
	if err := a.StartLocalModel(second, 0, 0, -1); err != nil {
		t.Fatalf("second model: %v", err)
	}
	st := a.GetLocalModelStatus()
	if !st.Running || st.ModelName != "second" {
		t.Errorf("status = %+v, want the second model running", st)
	}
	if a.cfg.Llama.LastModelPath != second || !a.cfg.Llama.ChatModelActive {
		t.Errorf("remembered %q (active %v), want %q", a.cfg.Llama.LastModelPath, a.cfg.Llama.ChatModelActive, second)
	}
}

// The reason is said in the person's language, and the model that worked before
// comes back.
func TestStartLocalModel_FailureNamesTheReasonAndRestoresThePreviousModel(t *testing.T) {
	a, dir := newLocalModelApp(t)
	good, bad := addModel(t, dir, "good.gguf"), addModel(t, dir, "damaged.gguf")
	if err := a.StartLocalModel(good, 0, 0, -1); err != nil {
		t.Fatal(err)
	}

	err := a.StartLocalModel(bad, 0, 0, -1)
	var worded *WordedError
	if !errors.As(err, &worded) {
		t.Fatalf("StartLocalModel(damaged) = %v, want a *WordedError", err)
	}
	if worded.ErrorCode() != string(llama.ReasonModelDamaged) {
		t.Errorf("code = %q, want %q", worded.ErrorCode(), llama.ReasonModelDamaged)
	}
	if !strings.Contains(err.Error(), "incomplete or damaged") || !strings.Contains(err.Error(), "good") {
		t.Errorf("message = %q, want the reason and the name of the model that comes back", err)
	}
	if got := a.FriendlyError("⚠️ " + err.Error()); got != "⚠️ "+err.Error() {
		t.Errorf("FriendlyError rewrote the sentence to %q", got)
	}
	waitFor(t, "the previous model", func() bool {
		st := a.GetLocalModelStatus()
		return st.Running && st.ModelName == "good"
	})
	if a.cfg.Llama.LastModelPath != good {
		t.Errorf("remembered %q, want the model that works", a.cfg.Llama.LastModelPath)
	}
}

// No sentence about a failed start may be taken for a provider's failure when it
// reaches the chat.
func TestWordedError_SentencesSurviveTheChat(t *testing.T) {
	for _, lang := range []string{"tr", "en"} {
		a := &App{cfg: &config.AppConfig{Identity: config.IdentityConfig{UILanguage: lang}}}
		for _, reason := range []llama.StartReason{
			llama.ReasonEngineMissing, llama.ReasonPermission, llama.ReasonLibraryMissing, llama.ReasonOutOfMemory,
			llama.ReasonModelDamaged, llama.ReasonModelUnsupported, llama.ReasonTimeout, llama.ReasonCrashed,
		} {
			text := "⚠️ " + a.localStartError(&llama.StartupError{Reason: reason}).Error()
			if got := a.FriendlyError(text); got != text {
				t.Errorf("%s/%s: %q became %q", lang, reason, text, got)
			}
		}
	}
}

func TestStartLocalModel_MissingFileKeepsTheRunningModel(t *testing.T) {
	a, dir := newLocalModelApp(t)
	good := addModel(t, dir, "good.gguf")
	if err := a.StartLocalModel(good, 0, 0, -1); err != nil {
		t.Fatal(err)
	}
	if err := a.StartLocalModel(filepath.Join(dir, "gone.gguf"), 0, 0, -1); err == nil {
		t.Fatal("a file that does not exist started")
	}
	if st := a.GetLocalModelStatus(); !st.Running || st.ModelName != "good" {
		t.Errorf("status = %+v, want the running model untouched", st)
	}
	if n := len(startsOf(good)); n != 1 {
		t.Errorf("the running model was started %d times, want 1", n)
	}
}

// Only what the person chose is saved, and automatic can be chosen again.
func TestStartLocalModel_RemembersTheContextSizePerModel(t *testing.T) {
	a, dir := newLocalModelApp(t)
	one, two := addModel(t, dir, "one.gguf"), addModel(t, dir, "two.gguf")

	if err := a.StartLocalModel(one, 6000, 0, 7); err != nil {
		t.Fatal(err)
	}
	if got := a.localContextWindow(); got != 6000 {
		t.Errorf("Memo uses %d tokens, want the 6000 the model was started with", got)
	}
	if err := a.StartLocalModel(two, 0, 0, -1); err != nil {
		t.Fatal(err)
	}
	if got := a.localContextSetting(two); got != 0 {
		t.Errorf("setting of a model nobody configured = %d, want 0 (automatic)", got)
	}
	if err := a.StartLocalModel(one, 0, 0, -1); err != nil {
		t.Fatal(err)
	}
	if got := a.llamaServer.CtxSize(); got != 6000 {
		t.Errorf("the model came back with %d tokens, want the saved 6000", got)
	}
	if err := a.StartLocalModel(one, -1, 0, -1); err != nil {
		t.Fatal(err)
	}
	if got := a.localContextSetting(one); got != 0 {
		t.Errorf("setting after going back to automatic = %d, want 0", got)
	}

	saved, err := config.Load(filepath.Join(filepath.Dir(dir), "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if s := saved.Llama.ModelSettings[one]; s.CtxSize != -1 {
		t.Errorf("saved settings = %+v, want automatic", s)
	}
}

// Whoever raised the old setting for all models keeps it.
func TestContextSettingFor_KeepsTheOldGlobalChoice(t *testing.T) {
	cfg := config.LlamaConfig{CtxSize: 32768}
	if got := contextSettingFor(cfg, "m.gguf"); got != 32768 {
		t.Errorf("setting = %d, want the old choice 32768", got)
	}
	for _, untouched := range []int{config.DefaultLlamaCtxSize, 4096, 0} {
		cfg.CtxSize = untouched
		if got := contextSettingFor(cfg, "m.gguf"); got != 0 {
			t.Errorf("setting = %d, want automatic for the default %d", got, untouched)
		}
	}
	cfg.CtxSize = 32768
	cfg.ModelSettings = map[string]config.LocalModelSettings{"m.gguf": {CtxSize: -1}}
	if got := contextSettingFor(cfg, "m.gguf"); got != 0 {
		t.Errorf("setting = %d, want automatic when chosen for the model", got)
	}
}

func TestEnsureLocalModel_StartsTheOnlyModelOnDisk(t *testing.T) {
	a, dir := newLocalModelApp(t)
	addModel(t, dir, "nomic-embed-text.gguf") // the memory model is never a chat model
	chat := addModel(t, dir, "chat.gguf")

	if st := a.GetLocalModelStatus(); st.Running || st.NextModel != "chat" {
		t.Errorf("status before = %+v, want the chat model announced as the next one", st)
	}
	if err := a.ensureLocalModel(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st := a.GetLocalModelStatus(); !st.Running || st.ModelName != "chat" {
		t.Errorf("status = %+v, want the chat model running", st)
	}
	// A second message finds it running.
	if err := a.ensureLocalModel(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(startsOf(chat)); n != 1 {
		t.Errorf("the model was started %d times, want 1", n)
	}
}

func TestEnsureLocalModel_LeavesOtherAnswersAlone(t *testing.T) {
	a, dir := newLocalModelApp(t)
	addModel(t, dir, "chat.gguf")

	a.activeProviderName = "openai"
	if err := a.ensureLocalModel(context.Background()); err != nil || a.llamaServer.IsRunning() {
		t.Errorf("with a provider selected: err %v, running %v; want nothing started", err, a.llamaServer.IsRunning())
	}
	a.activeProviderName = ""
	a.originalBaseURL = "http://192.168.1.20:1234/v1" // a hand-written server address
	if err := a.ensureLocalModel(context.Background()); err != nil || a.llamaServer.IsRunning() {
		t.Errorf("with another server configured: err %v, running %v; want nothing started", err, a.llamaServer.IsRunning())
	}
}

// Outside Incognito a picture request goes to the image model and the local one may
// stay off. In Incognito the local model answers it, so it has to be started: the
// turn used to end with a refused connection.
func TestPictureRequest_StartsTheLocalModelOnlyInIncognito(t *testing.T) {
	a, dir := newLocalModelApp(t)
	addModel(t, dir, "chat.gguf")
	a.providerCfgMgr = provider.NewConfigManager(filepath.Join(t.TempDir(), "providers.json"), nil)
	if err := a.providerCfgMgr.Set(provider.ProviderConfig{Type: provider.ProviderCustom, Name: "draws", BaseURL: "http://127.0.0.1:1", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	a.cfg.Image = config.ImageConfig{AutoRoute: true, DefaultProvider: "draws", DefaultModel: "draw"}

	if _, err := a.prepareAutoRoute(context.Background(), "", "draw a picture of a cat", false, false); err != nil || a.llamaServer.IsRunning() {
		t.Errorf("outside Incognito: err %v, running %v; want the request left to the image model", err, a.llamaServer.IsRunning())
	}
	a.ToggleIncognito(true)
	ctx := a.withPrivacyDecided(context.Background())
	if _, err := a.prepareAutoRoute(ctx, "", "draw a picture of a cat", false, false); err != nil || !a.llamaServer.IsRunning() {
		t.Errorf("in Incognito: err %v, running %v; want the local model started", err, a.llamaServer.IsRunning())
	}
}

func TestEnsureLocalModel_SaysThatThereIsNoModel(t *testing.T) {
	a, _ := newLocalModelApp(t)
	if err := a.ensureLocalModel(context.Background()); err == nil || !strings.Contains(err.Error(), "no model yet") {
		t.Errorf("err = %v, want the 'no model yet' sentence", err)
	}
}

// Stopping the wait must not throw away the load the next message needs.
func TestEnsureLocalModel_GivingUpTheWaitKeepsTheLoad(t *testing.T) {
	a, dir := newLocalModelApp(t)
	slow := addModel(t, dir, "slow.gguf")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.ensureLocalModel(ctx) }()
	waitFor(t, "the load to begin", func() bool { return a.GetLocalModelStatus().Starting == "slow" })
	if a.GetLocalModelStatus().Running {
		t.Error("a model that is still loading is reported as running")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if err := os.WriteFile(slow+".ready", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the model", func() bool { return a.GetLocalModelStatus().Running })
}

func TestStopLocalModel_EndsALoadAndIsRemembered(t *testing.T) {
	a, dir := newLocalModelApp(t)
	slow := addModel(t, dir, "slow.gguf")
	done := make(chan error, 1)
	go func() { done <- a.StartLocalModel(slow, 0, 0, -1) }()
	waitFor(t, "the load to begin", func() bool { return a.GetLocalModelStatus().Starting != "" })

	if err := a.StopLocalModel(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("start returned %v, want context.Canceled", err)
	}
	if a.llamaServer.IsRunning() || a.cfg.Llama.ChatModelActive {
		t.Errorf("running %v, active %v; want neither", a.llamaServer.IsRunning(), a.cfg.Llama.ChatModelActive)
	}
}

// The effort chosen for the model on this computer holds for a turn with tools too:
// before, the model thought first however the menu of the chat was set.
func TestLocalModel_EffortReachesATurnWithTools(t *testing.T) {
	a, dir := newLocalModelApp(t)
	if err := a.StartLocalModel(addModel(t, dir, "chat.gguf"), 0, 0, -1); err != nil {
		t.Fatal(err)
	}
	a.cfg.Llama.EffortLevel = "none"
	if _, _, effort, err := a.resolveAgentProvider(); err != nil || effort != "none" {
		t.Errorf("effort = %q, %v", effort, err)
	}
	addModel(t, dir, "other.gguf")
	candidates := a.autoRouteCandidates(t.Context())
	if len(candidates) != 2 {
		t.Fatalf("candidates = %+v", candidates)
	}
	for _, c := range candidates {
		if c.cfg.EffortLevel != "none" {
			t.Errorf("%s: effort = %q", c.cfg.Model, c.cfg.EffortLevel)
		}
	}
}

// A model on this computer hears the rules of the system as well. Its system prompt
// is a part of the first message, and there the rules got lost: it asked for
// permission in the chat instead of calling the tool.
func TestLocalModel_OnHale_HearsTheRulesOfTheSystem(t *testing.T) {
	const rules, coding = "This computer runs Hale", "Kodlama Ajanı"
	for name, ctxSize := range map[string]int{"small window": 8192, "large window": 16384} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("KORTEKS_OS_MODE", "1")
			a, dir := newLocalModelApp(t)
			sm, err := sessions.NewManager(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			a.sessions, a.agentExecutor = sm, agent.NewExecutor(t.TempDir(), nil, nil, nil)
			a.webSearchExecutor, a.events = agent.NewWebSearchExecutor(a.agentExecutor), &eventRing{}
			drainBackground(t, a)
			a.identity = identity.New("", "Memo", "casual", "", false)
			model := addModel(t, dir, "chat.gguf")
			if err := a.StartLocalModel(model, ctxSize, 0, -1); err != nil {
				t.Fatal(err)
			}
			if err := a.SetAgentEnabled(true); err != nil {
				t.Fatal(err)
			}
			for _, question := range []string{"Bluetooth hizmetini yeniden başlat", "Şimdi de sesi aç"} {
				a.SendMessage(question)
			}
			raw, err := os.ReadFile(model + ".requests")
			if err != nil {
				t.Fatal(err)
			}
			asked := 0
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				if !strings.Contains(line, `"tools"`) {
					continue // a title for the chat
				}
				asked++
				if n := strings.Count(line, rules); n != 1 || strings.Contains(line, coding) {
					t.Errorf("request %d holds the rules of the system %d times, want once and not the general ones: %.300s", asked, n, line)
				}
			}
			if asked < 2 {
				t.Errorf("the engine was asked %d times with tools, want 2", asked)
			}

			chat := sm.GetActiveID()
			if msgs := a.buildMessagesForSession(context.WithValue(t.Context(), ownRulesKey{}, true), chat, "Merhaba", nil, nil); strings.Contains(fmt.Sprint(msgs), rules) {
				t.Error("the WhatsApp assistant has rules of its own")
			}
			if err := a.SetAgentEnabled(false); err != nil {
				t.Fatal(err)
			}
			if msgs := a.buildMessagesForSession(t.Context(), chat, "Merhaba", nil, nil); strings.Contains(fmt.Sprint(msgs), rules) {
				t.Error("rules for tools although there are none")
			}
		})
	}
}

func TestAutoStartLocalModel(t *testing.T) {
	a, dir := newLocalModelApp(t)
	chat := addModel(t, dir, "chat.gguf")

	a.autoStartLocalModel()
	if a.llamaServer.IsRunning() {
		t.Fatal("a model nobody used was started at launch")
	}
	a.cfg.Llama.LastModelPath, a.cfg.Llama.ChatModelActive = chat, true

	a.cfg.Llama.ChatAutoStart = false
	a.autoStartLocalModel()
	if a.llamaServer.IsRunning() {
		t.Fatal("started although the switch is off")
	}
	a.cfg.Llama.ChatAutoStart = true

	a.activeProviderName = "openai"
	a.autoStartLocalModel()
	if a.llamaServer.IsRunning() {
		t.Fatal("started although a provider answers")
	}
	a.activeProviderName = ""

	a.autoStartLocalModel()
	if !a.llamaServer.IsRunning() || !a.cfg.Llama.ChatModelActive {
		t.Fatalf("running %v, active %v; want the last model back", a.llamaServer.IsRunning(), a.cfg.Llama.ChatModelActive)
	}
}

// A model that does not load is not tried again at every launch.
func TestAutoStartLocalModel_NotAgainAfterAFailure(t *testing.T) {
	a, dir := newLocalModelApp(t)
	a.cfg.Llama.LastModelPath, a.cfg.Llama.ChatModelActive = addModel(t, dir, "damaged.gguf"), true
	a.autoStartLocalModel()
	if a.cfg.Llama.ChatModelActive {
		t.Error("a model that failed to load is still marked for the next launch")
	}
}

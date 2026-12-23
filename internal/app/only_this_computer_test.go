package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"memo/internal/api"
	"memo/internal/config"
	"memo/internal/livemode"
	"memo/internal/localonly"
	"memo/internal/orchestra"
	"memo/internal/provider"
)

// newCloudApp is an app that chats with a cloud provider called "cloud" (played
// by a server on this computer: the type of a vendor counts as cloud whatever
// its address) and has an own server on this computer called "test".
func newCloudApp(t *testing.T, reqs *capturedRequests) *App {
	t.Helper()
	t.Setenv("MEMO_DATA_DIR", t.TempDir())
	config.ResetForTests()
	t.Cleanup(func() { localonly.Set(false); config.ResetForTests() })
	a := newSendMessageTestApp(t, reqs)
	here := a.providerCfgMgr.GetEnabled()
	for _, cfg := range here {
		if cfg.Name == "test" {
			cfg.Type, cfg.Name, cfg.APIKey = provider.ProviderOpenAI, "cloud", "k"
			if err := a.providerCfgMgr.Set(cfg); err != nil {
				t.Fatal(err)
			}
		}
	}
	useProvider(a, "cloud")
	return a
}

func useProvider(a *App, name string) {
	a.providerMu.Lock()
	a.activeProviderName = name
	a.providerRouter = provider.NewRouter(a.providerCfgMgr.GetEnabled())
	a.providerRouter.SetActiveProvider(name)
	a.providerMu.Unlock()
}

func chatOnce(a *App) (answer, errText string) {
	for chunk := range a.WhatsAppChatStream(context.Background(), "private words") {
		if chunk.Error != "" {
			errText = chunk.Error
		}
		answer += chunk.Content
	}
	return answer, errText
}

func TestOnlyThisComputer_NothingReachesACloudModel(t *testing.T) {
	reqs := &capturedRequests{}
	a := newCloudApp(t, reqs)
	if err := a.SetOnlyThisComputer(true); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// The chat was already on the cloud model when the switch was turned.
	answer, errText := chatOnce(a)
	if !strings.Contains(errText, "Only on this computer") || !strings.Contains(errText, "cloud") {
		t.Errorf("chat: answer %q, error %q; want a sentence that names the switch and the provider", answer, errText)
	}

	helper := a.callLLM(ctx, []api.Message{api.NewTextMessage("user", "private words")}, categoryTitle)
	if strings.Contains(helper, "fake agent reply") {
		t.Errorf("helper call was answered: %q", helper)
	}

	a.cfgMu.Lock()
	a.cfg.Learning.DecisionEnabled, a.cfg.Learning.DecisionProvider, a.cfg.Learning.DecisionModel = true, "cloud", "test-model"
	a.cfgMu.Unlock()
	if got, err := a.callDecisionModel(ctx, "system", "private words", 8); err == nil {
		t.Errorf("decision model answered %q", got)
	}

	// The chief is in the cloud and so is the provider that could stand in.
	c := orchestra.NewConductor(orchestra.OrchestraConfig{
		Enabled: true, ChiefType: "cloud", ChiefModel: "test-model",
		Roles: []orchestra.RoleConfig{{Role: orchestra.RoleGeneral, Enabled: true, ModelType: "cloud", ModelName: "test-model"}},
	}, a.orchestraProvider, a.enabledProviderConfigs)
	_, err := c.RunSingle(ctx, "", "private words")
	if err == nil {
		t.Error("the Orchestra chief answered")
	} else if text := a.orchestraErrText(err); !strings.HasPrefix(text, "“Only on this computer” is on") {
		t.Errorf("Orchestra says %q", text)
	}

	cloud, _ := a.providerConfigByName("cloud")
	testErr := a.TestProviderConnection(cloud)
	if testErr == nil {
		t.Error("the connection test sent a message")
	} else if code, _ := a.ProviderProblem(testErr.Error()); code != "blocked" {
		t.Errorf("code = %q, want blocked", code)
	}
	if _, known := provider.LastResult(cloud); known {
		t.Error("a refusal was recorded as a failure of the provider")
	}

	if got := reqs.String(); got != "" {
		t.Fatalf("something was sent:\n%s", got)
	}
}

func TestOnlyThisComputer_ThisComputerStillAnswers(t *testing.T) {
	reqs := &capturedRequests{}
	a := newCloudApp(t, reqs)
	if err := a.SetOnlyThisComputer(true); err != nil {
		t.Fatal(err)
	}
	useProvider(a, "test")
	if answer, errText := chatOnce(a); errText != "" || !strings.Contains(answer, "fake agent reply") {
		t.Errorf("a server on this computer: answer %q, error %q", answer, errText)
	}

	if err := a.SetOnlyThisComputer(false); err != nil {
		t.Fatal(err)
	}
	useProvider(a, "cloud")
	if answer, errText := chatOnce(a); errText != "" || !strings.Contains(answer, "fake agent reply") {
		t.Errorf("after switching off: answer %q, error %q", answer, errText)
	}
}

// The switch must hold after a restart, and no other setting may undo it.
func TestOnlyThisComputer_IsSavedAndSurvivesOtherSettings(t *testing.T) {
	a := newCloudApp(t, &capturedRequests{})
	if err := a.SetOnlyThisComputer(true); err != nil {
		t.Fatal(err)
	}
	if err := a.saveConfig(); err != nil {
		t.Fatal(err)
	}
	if !localonly.On() {
		t.Error("saving another setting turned the switch off")
	}
	cfg, err := config.Load(config.ConfigFilePath())
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.OnlyThisComputer {
		t.Error("the switch is not in the saved settings")
	}
}

// The app goes on showing the old state when a change could not be saved, so the
// old state has to be the one in force.
func TestOnlyThisComputer_AFailedSaveChangesNothing(t *testing.T) {
	a := newCloudApp(t, &capturedRequests{})
	if err := a.SetOnlyThisComputer(true); err != nil {
		t.Fatal(err)
	}
	// A file where the settings folder belongs: nothing can be saved.
	if err := os.RemoveAll(config.ConfigDir()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ConfigDir(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.SetOnlyThisComputer(false); err == nil {
		t.Fatal("want an error when the settings cannot be saved")
	}
	if !a.GetOnlyThisComputer() || !localonly.On() {
		t.Errorf("shown = %v, in force = %v; want both still on", a.GetOnlyThisComputer(), localonly.On())
	}
}

// A job of Claude Code runs for as long as it needs and sends files of the
// project to its cloud model the whole time.
func TestOnlyThisComputer_StopsRunningCLIChats(t *testing.T) {
	t.Setenv("MEMO_DATA_DIR", t.TempDir())
	config.ResetForTests()
	t.Cleanup(func() { localonly.Set(false); config.ResetForTests() })
	a, sm := newTestAppForCLI(t)
	program := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(program, []byte("#!/bin/sh\ntouch \"$0.started\"\nexec sleep 20\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := a.providerCfgMgr.Set(provider.ProviderConfig{
		Type: provider.ProviderClaudeCodeCLI, Name: "claude-code-cli", Model: "x", BaseURL: program, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	chat, other := sm.NewChat(), sm.NewChat()
	if err := sm.SetCLIProvider(chat, "claude-code-cli"); err != nil {
		t.Fatal(err)
	}
	otherCtx, _, finish := a.BeginChatTurn(context.Background(), other)
	defer finish()

	stream := a.SendCLIMessageStream(context.Background(), chat, "refactor everything")
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(program + ".started"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the program did not start")
		}
	}
	start := time.Now()
	if err := a.SetOnlyThisComputer(true); err != nil {
		t.Fatal(err)
	}
	var last api.StreamChunk
	for chunk := range stream {
		last = chunk
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("the job went on for %v after the switch was turned on", took)
	}
	if last.Error == "" {
		t.Errorf("last chunk = %+v, want the job to end as stopped", last)
	}
	if a.IsCLIJobRunning(chat) {
		t.Error("the chat still counts as working")
	}
	if otherCtx.Err() != nil {
		t.Error("an answer in another chat was stopped, whose model is asked about the switch itself")
	}
}

func TestOnlyThisComputer_LiveVoiceIsRefused(t *testing.T) {
	a := newCloudApp(t, &capturedRequests{})
	if err := a.SetOnlyThisComputer(true); err != nil {
		t.Fatal(err)
	}
	a.cfgMu.Lock()
	a.cfg.LiveMode.ActiveEngine = string(livemode.EngineGoogleLive)
	a.cfgMu.Unlock()

	session := a.NewLiveModeSession(context.Background())
	defer session.Close()
	if err := session.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ev := <-session.Events(); ev.Err == nil || !strings.Contains(ev.Err.Error(), "Only on this computer") {
		t.Errorf("first event = %+v, want the reason", ev)
	}
}

func TestGetProviders_SaysWhereTheWordsGo(t *testing.T) {
	a := newCloudApp(t, &capturedRequests{})
	for _, cfg := range a.GetProviders() {
		switch cfg.Name {
		case "test":
			if !cfg.OnThisComputer {
				t.Error("a server on this computer is shown as somebody else's")
			}
		case "cloud":
			if cfg.OnThisComputer {
				t.Error("a cloud provider is shown as this computer")
			}
		}
	}
}

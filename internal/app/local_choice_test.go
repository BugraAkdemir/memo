package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"memo/internal/orchestra"
	"memo/internal/provider"
	"memo/internal/taskloop"
)

// useLocalModel puts the app on the local model while a provider stays set up.
func useLocalModel(a *App) {
	a.providerMu.Lock()
	a.activeProviderName = ""
	a.providerRouter = provider.NewRouter(a.providerCfgMgr.GetEnabled())
	a.providerMu.Unlock()
}

// The WhatsApp chat used the first enabled provider whenever none was active,
// so somebody on the local model had this chat sent to the cloud.
func TestWhatsAppChat_LocalModelChosenSendsNothingToAProvider(t *testing.T) {
	reqs := &capturedRequests{}
	a := newSendMessageTestApp(t, reqs)
	useLocalModel(a)

	var gotErr string
	for chunk := range a.WhatsAppChatStream(context.Background(), "private words") {
		if chunk.Error != "" {
			gotErr = chunk.Error
		}
	}
	if gotErr == "" {
		t.Error("want an error while no local model runs")
	}
	if got := reqs.String(); got != "" {
		t.Fatalf("a provider that is not in use was asked:\n%s", got)
	}
}

func TestWhatsAppChat_UsesTheProviderInUse(t *testing.T) {
	reqs := &capturedRequests{}
	a := newSendMessageTestApp(t, reqs)
	for range a.WhatsAppChatStream(context.Background(), "hello there") {
	}
	if !reqs.containsAny("hello there") {
		t.Error("the active provider was not asked")
	}
}

func TestSingleModelRouter_PinsOneProvider(t *testing.T) {
	a := newSelfHealApp(t, "alpha", "beta")

	router, err := a.singleModelRouter("beta-model")
	if err != nil {
		t.Fatal(err)
	}
	if got := router.AllConfigs(); len(got) != 1 || got[0].Name != "beta" {
		t.Errorf("a registered model goes to %+v, want beta only", got)
	}
	router, err = a.singleModelRouter("typed-in-model")
	if err != nil {
		t.Fatal(err)
	}
	if got := router.AllConfigs(); len(got) != 1 || got[0].Name != "alpha" {
		t.Errorf("an unregistered model goes to %+v, want the provider in use", got)
	}
	if err := a.providerCfgMgr.Set(provider.ProviderConfig{Type: provider.ProviderCustom, Name: "off", BaseURL: "http://127.0.0.1:1", Model: "off-model"}); err != nil {
		t.Fatal(err)
	}
	if router, err := a.singleModelRouter("off-model"); err == nil {
		t.Errorf("the model of a provider that is switched off is asked at %+v", router.AllConfigs())
	}
	a.activeProviderName = "" // the local model
	if _, err := a.singleModelRouter("typed-in-model"); err == nil {
		t.Error("an unregistered model was sent to a provider although the local model is in use")
	}
}

func TestSubAgentRunner_LocalRoleNeedsTheLocalModel(t *testing.T) {
	a := newSelfHealApp(t, "cloud")
	trc := a.seedTaskRunConfig("L1", "cloud")
	_, err := (&appSubAgentRunner{a: a}).Run(withTaskRunConfig(context.Background(), trc),
		taskloop.SubAgentSpec{Role: taskloop.SubRoleReviewer, Model: "local", Local: true, Task: "x"}, false)
	var off *localModelOffError
	if !errors.As(err, &off) {
		t.Fatalf("error = %v, want the one that says no local model runs", err)
	}
}

func TestResolveSubAgentSpecs_MarksLocalRoles(t *testing.T) {
	a := newSelfHealApp(t, "cloud")
	a.orchestraConductor = orchestra.NewConductor(orchestra.OrchestraConfig{
		Enabled: true, ChiefType: "cloud", ChiefModel: "cloud-model",
		Roles: []orchestra.RoleConfig{{Role: orchestra.RoleReviewer, Enabled: true, ModelType: "local", ModelName: "local"}},
	}, a.orchestraProvider, a.enabledProviderConfigs)
	for _, s := range a.resolveSubAgentSpecs(context.Background(), "item", "") {
		if want := s.Role == taskloop.SubRoleReviewer; s.Local != want {
			t.Errorf("role %s: Local = %v, want %v", s.Role, s.Local, want)
		}
	}
}

func TestOrchestra_LocalWithoutAModelSaysSoInWords(t *testing.T) {
	a := newSelfHealApp(t, "cloud")
	c := orchestra.NewConductor(orchestra.OrchestraConfig{Enabled: true, ChiefType: "local", ChiefModel: "local"},
		a.orchestraProvider, a.enabledProviderConfigs)

	_, err := c.RunSingle(context.Background(), "", "private")
	if err == nil {
		t.Fatal("want an error while no local model runs")
	}
	got := a.orchestraErrText(fmt.Errorf("chief planning failed: %w", err))
	if !strings.HasPrefix(got, "The local model is chosen here") {
		t.Errorf("text = %q, want one plain sentence without the wrapping", got)
	}
	if a.FriendlyError(got) != got {
		t.Errorf("FriendlyError rewrites it to %q", a.FriendlyError(got))
	}
}

func TestOrchestraErrText_MissingProvider(t *testing.T) {
	a := newSelfHealApp(t)
	got := a.orchestraErrText(fmt.Errorf("x: %w", &orchestra.NoModelError{Wanted: "claude"}))
	if !strings.Contains(got, "claude") || !strings.Contains(got, "Orchestra settings") {
		t.Errorf("text = %q, want the missing provider and where to change it", got)
	}
	if got := a.orchestraErrText(&orchestra.NoModelError{}); !strings.Contains(got, "No model is chosen") {
		t.Errorf("text = %q", got)
	}
	if got := a.orchestraErrText(errors.New("plain")); got != "plain" {
		t.Errorf("other errors changed to %q", got)
	}
}

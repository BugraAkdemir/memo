// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"testing"

	"memo/internal/config"
	"memo/internal/orchestra"
	"memo/internal/provider"
	"memo/internal/twin"
)

func renameTestApp(t *testing.T) *App {
	t.Helper()
	a := newSendMessageTestApp(t, &capturedRequests{})
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	ctx, cancel := context.WithCancel(context.Background())
	a.lifecycleCtx = ctx
	t.Cleanup(cancel)
	return a
}

// A new name used to be saved as a second provider, and the chats went on with
// the old one.
func TestRenameProvider_EverythingThatNamesItMovesAlong(t *testing.T) {
	a := renameTestApp(t)
	a.cfg.ActiveProvider = "test"
	a.cfg.Image.DefaultProvider = "test"
	a.cfg.Learning.DecisionProvider = "test"
	a.cfg.TaskLoop.PlannerModel = "test/big"
	a.cfg.TaskLoop.CoderModel = "test"
	a.cfg.TaskLoop.VerifierModel = "tester/x"
	a.orchestraConductor = orchestra.NewConductor(orchestra.OrchestraConfig{
		ChiefType: "test", ChiefModel: "m",
		Roles: []orchestra.RoleConfig{{Role: orchestra.RoleGeneral, Enabled: true, ModelType: "test", ModelName: "m"}, {Role: orchestra.RolePlanner, ModelType: "local", ModelName: "local"}},
	}, a.orchestraProvider, a.providerCfgMgr.GetAll)
	s, err := twin.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	a.twinStore = s
	ctx := context.Background()
	if err := s.SaveReplyModel(ctx, twin.ReplyModel{Provider: "test", Model: "m"}); err != nil {
		t.Fatal(err)
	}

	cfg, _ := a.providerConfigByName("test")
	cfg.Name = "Work"
	if err := a.RenameProvider("test", cfg); err != nil {
		t.Fatal(err)
	}

	all := a.providerCfgMgr.GetAll()
	if len(all) != 1 || all[0].Name != "Work" || all[0].Model != "test-model" {
		t.Fatalf("providers = %+v, want the one, renamed", all)
	}
	if got := a.GetActiveProvider(); got != "Work" {
		t.Errorf("active provider = %q", got)
	}
	if got, ok := a.providerRouter.SelectedConfig(); !ok || got.Name != "Work" {
		t.Errorf("the router asks %q (ok=%v)", got.Name, ok)
	}
	if a.cfg.ActiveProvider != "Work" || a.cfg.Image.DefaultProvider != "Work" || a.cfg.Learning.DecisionProvider != "Work" {
		t.Errorf("settings still name the old one: %q %q %q", a.cfg.ActiveProvider, a.cfg.Image.DefaultProvider, a.cfg.Learning.DecisionProvider)
	}
	if tl := a.cfg.TaskLoop; tl.PlannerModel != "Work/big" || tl.CoderModel != "Work" || tl.VerifierModel != "tester/x" {
		t.Errorf("task roles = %q %q %q", tl.PlannerModel, tl.CoderModel, tl.VerifierModel)
	}
	orch := a.orchestraConductor.Config()
	if orch.ChiefType != "Work" {
		t.Errorf("Orchestra chief = %q", orch.ChiefType)
	}
	for _, r := range orch.Roles {
		if r.ModelType == "test" {
			t.Errorf("role %s still names the old provider", r.Role)
		}
	}
	if m, err := s.ReplyModel(ctx); err != nil || m.Provider != "Work" || m.Model != "m" {
		t.Errorf("mail reply model = %+v, %v", m, err)
	}
}

func TestRenameProvider_RefusesTakenAndReservedNames(t *testing.T) {
	a := renameTestApp(t)
	if err := a.UpdateProvider(provider.ProviderConfig{Type: provider.ProviderCustom, Name: "other", BaseURL: "http://127.0.0.1:1", Model: "o", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	cfg, _ := a.providerConfigByName("test")
	for _, name := range []string{"other", subsProviderName, AutoRouteProvider, "local", " "} {
		cfg.Name = name
		if err := a.RenameProvider("test", cfg); err == nil {
			t.Errorf("renaming to %q was accepted", name)
		}
	}
	if err := a.RenameProvider(subsProviderName, cfg); err == nil {
		t.Error("Subscriptions could be renamed; it is recognised by its name")
	}
	if all := a.providerCfgMgr.GetAll(); len(all) != 2 || all[0].Name != "test" || all[1].Name != "other" {
		t.Errorf("providers = %+v after refused renames", all)
	}
}

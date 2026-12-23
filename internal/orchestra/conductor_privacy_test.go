package orchestra

import (
	"context"
	"errors"
	"testing"

	"memo/internal/provider"
)

// oneRoleConfig is an Orchestra with the given chief and a single role.
func oneRoleConfig(chiefType, roleType string) OrchestraConfig {
	return OrchestraConfig{
		Enabled:    true,
		ChiefType:  chiefType,
		ChiefModel: "chief-model",
		Roles:      []RoleConfig{{Role: RoleGeneral, Enabled: true, ModelType: roleType, ModelName: "role-model"}},
	}
}

// recordingConductor answers for every config except the ones named in down,
// and records which config each request was made for.
func recordingConductor(cfg OrchestraConfig, configs []provider.ProviderConfig, down ...string) (*Conductor, *[]string) {
	calls := &[]string{}
	c := NewConductor(cfg, func(pc provider.ProviderConfig) (provider.Provider, error) {
		*calls = append(*calls, pc.Name)
		for _, d := range down {
			if d == pc.Name {
				return nil, errors.New(pc.Name + " is down")
			}
		}
		return openAIMock("answer from " + pc.Name), nil
	}, func() []provider.ProviderConfig { return configs })
	return c, calls
}

func cloudConfigs() []provider.ProviderConfig {
	return []provider.ProviderConfig{
		{Name: "my-openai", Type: provider.ProviderOpenAI, Enabled: true, Model: "gpt", Priority: 9},
		{Name: "my-claude", Type: provider.ProviderClaude, Enabled: true, Model: "claude", Priority: 1},
	}
}

// A person who picks the local model as chief does it to keep the conversation
// on their computer. The chief's call carries all of it.
func TestLocalChief_NeverCallsACloudProvider(t *testing.T) {
	c, calls := recordingConductor(oneRoleConfig("local", "my-openai"), cloudConfigs(), "local")

	_, err := c.RunSingle(context.Background(), "system", "private text")
	if err == nil {
		t.Fatal("want an error when the local model does not run, not somebody else's answer")
	}
	for _, name := range *calls {
		if name != LocalModel {
			t.Fatalf("the conversation went to %q although the chief is local (calls: %v)", name, *calls)
		}
	}
}

func TestLocalChief_IsAnsweredByTheLocalModel(t *testing.T) {
	c, _ := recordingConductor(oneRoleConfig("local", "local"), cloudConfigs())
	got, err := c.RunSingle(context.Background(), "", "hello")
	if err != nil || got != "answer from local" {
		t.Fatalf("RunSingle = %q, %v; want the local model's answer", got, err)
	}
}

func TestLocalRole_NeverFallsBackToACloudProvider(t *testing.T) {
	cfg := oneRoleConfig("my-openai", "local")
	c, calls := recordingConductor(cfg, cloudConfigs(), "local")
	c.SetErrorText(func(err error) string { return "worded: " + err.Error() })

	var done []ProgressUpdate
	res := c.executeSingleTask(context.Background(), cfg,
		OrchestraTask{Role: RoleGeneral, Context: "private", ModelType: "local", ModelName: "local"}, 0,
		func(up ProgressUpdate) {
			if up.Type == ProgressTaskDone {
				done = append(done, up)
			}
		}, false, nil)

	if res.Error != "worded: local is down" {
		t.Errorf("result error = %q, want the failure in words", res.Error)
	}
	if len(done) != 1 || done[0].Error != res.Error {
		t.Errorf("task-done updates = %+v, want one that carries the error", done)
	}
	if len(*calls) != 1 || (*calls)[0] != LocalModel {
		t.Errorf("calls = %v, want only the local model", *calls)
	}
}

func TestNoModelChosen_CallsNobody(t *testing.T) {
	c, calls := recordingConductor(oneRoleConfig("", "my-openai"), cloudConfigs())
	_, err := c.RunSingle(context.Background(), "", "hello")
	var missing *NoModelError
	if !errors.As(err, &missing) {
		t.Fatalf("error = %v, want NoModelError", err)
	}
	if len(*calls) != 0 {
		t.Errorf("calls = %v, want none", *calls)
	}
}

// A provider that is set up in Memo but has no place in this Orchestra was not
// chosen for the conversation.
func TestFallback_OnlyToProvidersOfThisOrchestra(t *testing.T) {
	configs := append(cloudConfigs(),
		provider.ProviderConfig{Name: "bystander", Type: provider.ProviderGroq, Enabled: true, Model: "g", Priority: 99})
	c, calls := recordingConductor(oneRoleConfig("my-openai", "my-claude"), configs, "my-openai")

	got, err := c.RunSingle(context.Background(), "", "hello")
	if err != nil || got != "answer from my-claude" {
		t.Fatalf("RunSingle = %q, %v; want the role's provider to stand in", got, err)
	}
	for _, name := range *calls {
		if name == "bystander" {
			t.Fatalf("calls = %v: a provider outside this Orchestra got the conversation", *calls)
		}
	}
}

// Web chats write in the person's own account, CLI agents run with permission
// checks off: both only as a direct choice, never as a stand-in.
func TestFallback_NeverAWebChatOrCLIAgent(t *testing.T) {
	for _, typ := range []provider.ProviderType{
		provider.ProviderWebChatGPT, provider.ProviderWebClaude, provider.ProviderClaudeCodeCLI, provider.ProviderCodexCLI,
	} {
		t.Run(string(typ), func(t *testing.T) {
			configs := []provider.ProviderConfig{
				{Name: "my-openai", Type: provider.ProviderOpenAI, Enabled: true, Model: "gpt"},
				{Name: "special", Type: typ, Enabled: true, Model: "m", Priority: 50},
			}
			cfg := oneRoleConfig("my-openai", "special")
			c, calls := recordingConductor(cfg, configs, "my-openai")
			if _, err := c.RunSingle(context.Background(), "", "hello"); err == nil {
				t.Error("RunSingle succeeded, want the chief's own error")
			}
			task := OrchestraTask{Role: RoleGeneral, ModelType: "my-openai", ModelName: "gpt"}
			if _, err := c.tryFallbackProviders(context.Background(), task, provider.ChatRequest{}, 0, nil); err == nil {
				t.Error("tryFallbackProviders succeeded, want no fallback")
			}
			if _, _, err := c.CreateProviderForType("gone", "m"); err == nil {
				t.Error("CreateProviderForType stood in for a missing provider")
			}
			for _, name := range *calls {
				if name == "special" {
					t.Fatalf("calls = %v: %s was used without being picked", *calls, typ)
				}
			}

			// Picked directly, it does answer.
			direct, _ := recordingConductor(oneRoleConfig("special", "my-openai"), configs)
			if got, err := direct.RunSingle(context.Background(), "", "hello"); err != nil || got != "answer from special" {
				t.Errorf("a directly chosen %s: %q, %v", typ, got, err)
			}
		})
	}
}

// When another provider of the Orchestra stands in for a missing one, the
// request carries its model and the result names it.
func TestExecuteSingleTask_StandInUsesItsOwnModel(t *testing.T) {
	mock := openAIMock("ok")
	cfg := oneRoleConfig("my-claude", "gone")
	c := NewConductor(cfg, func(provider.ProviderConfig) (provider.Provider, error) { return mock, nil },
		cloudConfigs)

	res := c.executeSingleTask(context.Background(), cfg,
		OrchestraTask{Role: RoleGeneral, Context: "x", ModelType: "gone", ModelName: "gone-model"}, 0, nil, false, nil)
	if res.Error != "" {
		t.Fatalf("unexpected error: %s", res.Error)
	}
	if got := mock.LastRequest().Model; got != "claude" {
		t.Errorf("request model = %q, want the stand-in's own", got)
	}
	if res.ModelType != "my-claude" || res.ModelName != "claude" {
		t.Errorf("result names %s/%s, want the provider that answered", res.ModelType, res.ModelName)
	}
}

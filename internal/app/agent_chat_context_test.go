package app

import (
	"context"
	"strings"
	"testing"

	"memo/internal/agent"
	"memo/internal/config"
	"memo/internal/truncate"
)

func TestCodeSubModeDirective_DefaultsPerSubMode(t *testing.T) {
	var cfg config.AgentModeConfig
	cases := []struct {
		subMode string
		want    string
	}{
		{"plan", codePlanDirective},
		{"auto", codingDirective},
		{"build", codeBuildDirective},
		{"", codingDirective}, // "" treated the same as "auto"
	}
	for _, c := range cases {
		if got := codeSubModeDirective(cfg, c.subMode); got != c.want {
			t.Errorf("codeSubModeDirective(%q) = %q, want %q", c.subMode, got, c.want)
		}
	}
}

func TestCodeSubModeDirective_ConfigOverrideWins(t *testing.T) {
	cfg := config.AgentModeConfig{
		CodePlanPrompt:  "custom plan prompt",
		CodeAutoPrompt:  "custom auto prompt",
		CodeBuildPrompt: "custom build prompt",
	}
	cases := []struct {
		subMode string
		want    string
	}{
		{"plan", "custom plan prompt"},
		{"auto", "custom auto prompt"},
		{"build", "custom build prompt"},
		{"", "custom auto prompt"},
	}
	for _, c := range cases {
		if got := codeSubModeDirective(cfg, c.subMode); got != c.want {
			t.Errorf("codeSubModeDirective(%q) = %q, want %q", c.subMode, got, c.want)
		}
	}
}

// TestCodeModeDirectives_MentionTaskStatusTools is a live-testing regression:
// get_task_status/pause_task/resume_task (internal/agent/tools.go) were
// always registered and reachable from a Code Mode turn, but none of the
// three built-in directives ever told the model they existed — a project/
// agent chat (Code Mode's default) is exactly where a Self-Driving task list
// gets bound, so the model asked about a running task's progress had no
// prompted reason to call the tool designed to answer that (BUG-PLAN10)
// instead of guessing from its own turn's context.
func TestCodeModeDirectives_MentionTaskStatusTools(t *testing.T) {
	for _, d := range []struct {
		name string
		text string
	}{
		{"codingDirective", codingDirective},
		{"codePlanDirective", codePlanDirective},
		{"codeBuildDirective", codeBuildDirective},
	} {
		for _, tool := range []string{"get_task_status", "pause_task", "resume_task"} {
			if !strings.Contains(d.text, tool) {
				t.Errorf("%s does not mention %q — the model has no prompted reason to call it", d.name, tool)
			}
		}
	}
}

func TestCodeSubModeCtx_RoundTrips(t *testing.T) {
	ctx := context.Background()
	if got := codeSubModeFromCtx(ctx); got != "" {
		t.Errorf("codeSubModeFromCtx on bare ctx = %q, want \"\"", got)
	}
	ctx = withCodeSubMode(ctx, "build")
	if got := codeSubModeFromCtx(ctx); got != "build" {
		t.Errorf("codeSubModeFromCtx = %q, want \"build\"", got)
	}
}

// Models that call tools in silence (Gemini through a subscription) left the
// person watching a list of commands and nothing else. Both agent prompts ask the
// model to say what it is about to do.
func TestAgentPrompts_AskTheModelToNarrate(t *testing.T) {
	for name, p := range map[string]string{"agent": buildAgentSystemPrompt(), "code": buildCodeAgentSystemPrompt()} {
		if !strings.Contains(p, "İlerlemeyi Anlat") || !strings.Contains(p, "ÖNCE tek kısa cümleyle") {
			t.Errorf("%s prompt lacks the narration rule", name)
		}
	}
}

// As the assistant of the system Memo has to know where it runs, and the desktop
// announces the tools itself.
func TestAgentPrompts_OnHale(t *testing.T) {
	if !agent.OSMode() && strings.Contains(buildAgentSystemPrompt(), "Hale") {
		t.Error("an ordinary computer is described as Hale")
	}
	t.Setenv("KORTEKS_OS_MODE", "1")
	for name, p := range map[string]string{"agent": buildAgentSystemPrompt(), "code": buildCodeAgentSystemPrompt()} {
		if strings.Count(p, osPrompt) != 1 || strings.Contains(p, agentPromptNarration) {
			t.Errorf("%s prompt: the rules of the system must replace the general narration rule", name)
		}
	}
	if n := truncate.EstimateTokens(osPrompt); n > 480 {
		t.Errorf("the rules of the system cost ~%d tokens, too much for a small window", n)
	}
}

// An ordinary chat of the system's assistant is about the computer, not about
// programming; a chat with a project folder keeps the rules for that.
func TestSendMessage_OnHale_AsksAboutTheComputer(t *testing.T) {
	t.Setenv("KORTEKS_OS_MODE", "1")
	const coding = "Kodlama Ajanı"
	reqs := &capturedRequests{}
	a := newSendMessageTestApp(t, reqs)
	if err := a.SetAgentEnabled(true); err != nil {
		t.Fatal(err)
	}
	a.SendMessage("Bluetooth hizmetini yeniden başlat")
	if !reqs.containsAny("This computer runs Hale") || reqs.containsAny(coding) || !reqs.containsAny("get_calendar_events") {
		t.Errorf("an ordinary chat got the wrong rules: %s", reqs)
	}
	general, own := truncate.EstimateTokens(buildAgentSystemPrompt()), truncate.EstimateTokens(systemAgentPrompt())
	t.Logf("general rules ~%d tokens, rules of the system ~%d", general, own)
	if own > general/2 {
		t.Errorf("the rules of the system cost ~%d tokens, the general ones ~%d", own, general)
	}

	a.sessions.NewAgentChat(t.TempDir())
	a.SendMessage("Testleri çalıştır")
	if !reqs.containsAny(coding) {
		t.Error("a chat with a project folder lost the rules for work on code")
	}
}

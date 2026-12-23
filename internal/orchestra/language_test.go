package orchestra

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"memo/internal/provider"
)

var turkishLetters = regexp.MustCompile("[çğıöşüÇĞİÖŞÜ]")

const oldTurkishGeneral = `Sen genel amaçlı bir asistansın. Kullanıcıya her konuda yardımcı olursun.
- Açık, net ve doğru cevaplar ver
- Karmaşık konuları basitçe açıkla
- Kullanıcının seviyesine göre detaylandır
- Kaynak belirt ve güncel bilgiler kullan
- Yapıcı ve yardımsever ol`

func TestPrompts_AreEnglishAndAskForTheUsersLanguage(t *testing.T) {
	for _, name := range append(defaultRoleNames(), "custom_1") {
		prompt := DefaultSystemPrompt(name)
		if turkishLetters.MatchString(prompt) {
			t.Errorf("%s: Turkish prompt %q", name, prompt)
		}
		if !strings.Contains(prompt, "language of the user's message") {
			t.Errorf("%s does not say which language to answer in", name)
		}
	}
	if turkishLetters.MatchString(ChiefSystemPrompt) {
		t.Error("the chief's prompt is Turkish")
	}
}

func TestLoadConfig_ReplacesOnlyUntouchedTurkishPrompts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orchestra.json")
	mine := oldTurkishGeneral + "\n- Hep kafiyeli yaz"
	if err := SaveConfig(path, OrchestraConfig{Roles: []RoleConfig{
		{Role: RoleGeneral, SystemPrompt: oldTurkishGeneral},
		{Role: RolePlanner, SystemPrompt: mine},
		{Role: "poet", SystemPrompt: "Sen bir asistansın. Kullanıcıya yardımcı ol."},
	}}); err != nil {
		t.Fatal(err)
	}
	for _, role := range LoadConfig(path).Roles {
		switch role.Role {
		case RolePlanner:
			if role.SystemPrompt != mine {
				t.Errorf("a prompt the person wrote was changed to %q", role.SystemPrompt)
			}
		case RoleGeneral, "poet":
			if role.SystemPrompt != DefaultSystemPrompt(role.Role) {
				t.Errorf("%s still has %q", role.Role, role.SystemPrompt)
			}
		}
	}
}

// runInOneRole runs one task and returns everything the person sees of it.
func runInOneRole(t *testing.T, c *Conductor) string {
	t.Helper()
	var seen strings.Builder
	_, _, err := c.RunWithProgress(context.Background(), "hello", func(up ProgressUpdate) {
		seen.WriteString(up.Content)
		seen.WriteString(up.Error)
	})
	if err != nil {
		seen.WriteString(err.Error())
	}
	return seen.String()
}

func TestProgress_SpeaksTheLanguageOfTheInterface(t *testing.T) {
	const plan = `{"tasks": [{"role": "general", "context": "do it", "depends_on": []}], "parallel": false}`
	newOne := func() *Conductor {
		chief := &sequenceProvider{responses: []string{plan, "answer"}}
		return NewConductor(oneRoleConfig("chief", "worker"), func(pc provider.ProviderConfig) (provider.Provider, error) {
			if pc.Name == "chief" {
				return chief, nil
			}
			return openAIMock("done"), nil
		}, func() []provider.ProviderConfig {
			return []provider.ProviderConfig{
				{Name: "chief", Type: provider.ProviderOpenAI, Enabled: true, Model: "a"},
				{Name: "worker", Type: provider.ProviderOpenAI, Enabled: true, Model: "b"},
			}
		})
	}
	if seen := runInOneRole(t, newOne()); turkishLetters.MatchString(seen) || !strings.Contains(seen, "is working") {
		t.Errorf("English interface shows %q", seen)
	}
	c := newOne()
	c.SetTranslate(func(turkish, _ string) string { return turkish })
	if seen := runInOneRole(t, c); !strings.Contains(seen, "çalışıyor") {
		t.Errorf("Turkish interface shows %q", seen)
	}
}

// Only what was streamed is shown and saved, so a run in which nothing worked
// used to end in an empty answer.
func TestAllTasksFailed_TheReasonIsStreamed(t *testing.T) {
	chief := &sequenceProvider{responses: []string{
		`{"tasks": [{"role": "general", "context": "do it", "depends_on": []}], "parallel": false}`,
	}}
	cfg := oneRoleConfig("chief", "worker")
	c := NewConductor(cfg, func(provider.ProviderConfig) (provider.Provider, error) { return chief, nil },
		func() []provider.ProviderConfig {
			return []provider.ProviderConfig{{Name: "chief", Type: provider.ProviderOpenAI, Enabled: true, Model: "a"}}
		})
	var answer strings.Builder
	_, _, err := c.RunAgentTasks(context.Background(), "hello", func(up ProgressUpdate) {
		if up.Type == ProgressSynthChunk {
			answer.WriteString(up.Content)
		}
	}, func(context.Context, OrchestraTask, string, func(string)) (string, error) {
		return "", errors.New("no permission")
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(answer.String(), "None of the tasks") || !strings.Contains(answer.String(), "no permission") {
		t.Errorf("answer = %q", answer.String())
	}
}

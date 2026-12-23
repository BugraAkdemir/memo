// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"memo/internal/config"
	"memo/internal/download"
	"memo/internal/llama"
	"memo/internal/provider"
)

const setupCatalogueJSON = `{
  "free": {"provider": "kilo", "name": "Kilo", "model": "kilo-auto/free", "context_tokens": 128000},
  "providers": [
    {"id": "groq", "name": "Groq", "key_prefixes": ["gsk_"], "model": "openai/gpt-oss-20b"},
    {"id": "openai", "name": "OpenAI", "key_prefixes": ["sk-proj-"], "model": "gpt-4o"}
  ],
  "models": [
    {"id": "large", "repo": "maker/large-GGUF", "file": "large-Q4_K_M.gguf", "bytes": 5000, "memory_mb": 14500, "graphics_mb": 7500},
    {"id": "small", "repo": "maker/small-GGUF", "file": "small-Q4_K_M.gguf", "bytes": 1000, "memory_mb": 3500},
    {"id": "middle", "repo": "maker/middle-GGUF", "file": "middle-Q4_K_M.gguf", "bytes": 2500, "memory_mb": 7000}
  ]
}`

// setupHome is a person who has never started Memo.
func setupHome(t *testing.T) SetupCatalogue {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("MEMO_DATA_DIR", filepath.Join(dir, "data"))
	t.Setenv("LC_ALL", "tr_TR.UTF-8")
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	file := filepath.Join(dir, "setup.json")
	if err := os.WriteFile(file, []byte(setupCatalogueJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadSetupCatalogue(file)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func vendorAnswers(t *testing.T, models []string, checked bool, err error) *[]provider.ProviderConfig {
	t.Helper()
	was := tryProviderKey
	t.Cleanup(func() { tryProviderKey = was })
	var asked []provider.ProviderConfig
	tryProviderKey = func(_ context.Context, cfg provider.ProviderConfig) ([]string, bool, error) {
		asked = append(asked, cfg)
		return models, checked, err
	}
	return &asked
}

func untouched(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(filepath.Dir(config.ConfigFilePath())); !os.IsNotExist(err) {
		t.Errorf("something was written: %v", err)
	}
}

func TestSetUp_LaterAndCheckLeaveNothing(t *testing.T) {
	c := setupHome(t)
	vendorAnswers(t, []string{"openai/gpt-oss-20b"}, true, nil)
	if res := SetupStatus(c); res.Configured || !res.OK {
		t.Errorf("status before the first start = %+v", res)
	}
	if res := SetUp(context.Background(), c, SetupChoice{Mode: "later"}); !res.OK || res.Configured {
		t.Errorf("later = %+v", res)
	}
	if res := CheckSetup(context.Background(), c, SetupChoice{Mode: "key", APIKey: "gsk_1"}); !res.OK || !res.KeyChecked {
		t.Errorf("check = %+v", res)
	}
	untouched(t)
}

func TestSetUp_Free(t *testing.T) {
	c := setupHome(t)
	res := SetUp(context.Background(), c, SetupChoice{Mode: "free"})
	if !res.OK || !res.Configured || res.Provider != "kilo" {
		t.Fatalf("result = %+v", res)
	}
	config.ResetForTests()
	cfg, err := config.Load(config.ConfigFilePath())
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Onboarding.Completed || cfg.ActiveProvider != "Kilo" || cfg.Identity.UILanguage != "tr" {
		t.Errorf("onboarding %+v, active %q, language %q", cfg.Onboarding, cfg.ActiveProvider, cfg.Identity.UILanguage)
	}
	if cfg.Memory.DreamEnabled {
		t.Error("what Memo knows about the person goes to a free model by itself")
	}
	saved := provider.NewConfigManager(config.DataPath("providers.json"), nil).GetEnabled()
	if len(saved) != 1 || saved[0].Model != "kilo-auto/free" || saved[0].ContextTokens != 128000 {
		t.Errorf("providers = %+v", saved)
	}
	if st := SetupStatus(c); !st.Configured || st.Mode != "free" || st.Model != "kilo-auto/free" {
		t.Errorf("status = %+v", st)
	}
}

func TestSetUp_Key(t *testing.T) {
	c := setupHome(t)
	const secret = "gsk_not-for-anybody-else"
	asked := vendorAnswers(t, []string{"whisper-large", "openai/gpt-oss-20b"}, true, nil)
	res := SetUp(context.Background(), c, SetupChoice{Mode: "key", APIKey: " " + secret + "\n", Language: "en"})
	if !res.OK || !res.KeyChecked || res.Provider != "groq" || res.Model != "openai/gpt-oss-20b" {
		t.Fatalf("result = %+v", res)
	}
	if len(*asked) != 1 || (*asked)[0].APIKey != secret || (*asked)[0].Type != provider.ProviderGroq {
		t.Errorf("the vendor was asked with %+v", *asked)
	}
	if out, _ := json.Marshal(res); strings.Contains(string(out), secret) {
		t.Error("the answer repeats the key")
	}
	raw, err := os.ReadFile(config.DataPath("providers.json"))
	if err != nil || strings.Contains(string(raw), secret) {
		t.Errorf("the key is readable in providers.json (%v)", err)
	}
	if fi, err := os.Stat(config.DataPath("providers.json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("providers.json: %v %v", fi.Mode(), err)
	}
	saved := provider.NewConfigManager(config.DataPath("providers.json"), nil).GetEnabled()
	if len(saved) != 1 || saved[0].APIKey != secret {
		t.Error("Memo does not get the key back")
	}
	if st := SetupStatus(c); st.Mode != "key" || st.Provider != "groq" {
		t.Errorf("status = %+v", st)
	}
}

func TestSetUp_KeyProblems(t *testing.T) {
	c := setupHome(t)
	vendorAnswers(t, nil, false, errors.New("API returned status 401: invalid api key"))
	for want, choice := range map[string]SetupChoice{
		"key":              {Mode: "key", Provider: "openai", APIKey: "sk-wrong"},
		"key_missing":      {Mode: "key", Provider: "openai", APIKey: "  "},
		"unknown_provider": {Mode: "key", APIKey: "sk-somebodys"},
		"unknown_model":    {Mode: "local", Model: "huge"},
		"unknown_mode":     {Mode: "gratis"},
	} {
		res := SetUp(context.Background(), c, choice)
		if res.OK || res.Problem == nil || res.Problem.Code != want {
			t.Errorf("%+v: problem %+v, want %s", choice, res.Problem, want)
			continue
		}
		if res.Problem.TR == "" || res.Problem.EN == "" || res.Problem.TR == res.Problem.EN {
			t.Errorf("%s: %+v", want, res.Problem)
		}
	}
	untouched(t)

	// Without internet the key cannot be tried. It is saved, with the model that
	// the catalogue names, and the answer says so.
	vendorAnswers(t, nil, false, errors.New(`Get "https://api.groq.com": dial tcp: lookup api.groq.com: no such host`))
	res := SetUp(context.Background(), c, SetupChoice{Mode: "key", APIKey: "gsk_1"})
	if !res.OK || res.KeyChecked || res.Model != "openai/gpt-oss-20b" || res.Problem == nil || res.Problem.Code != "network" {
		t.Errorf("offline = %+v (%+v)", res, res.Problem)
	}
}

func TestSetUp_LocalModel(t *testing.T) {
	c := setupHome(t)
	defer func(was func() int) { computerGraphicsMB = was }(computerGraphicsMB)
	computerGraphicsMB = func() int { return 512 }
	res := SetUp(context.Background(), c, SetupChoice{Mode: "local", Model: "small"})
	if !res.OK || res.Provider != "local" || res.Model != "small" {
		t.Fatalf("result = %+v", res)
	}
	if m, ok := readChosenModel(); !ok || m.Repo != "maker/small-GGUF" || m.Bytes != 1000 {
		t.Errorf("chosen model = %+v, %v", m, ok)
	}
	if st := SetupStatus(c); !st.Configured || st.Mode != "local" || st.Model != "small" {
		t.Errorf("status = %+v", st)
	}
	if cfg, err := config.Load(config.ConfigFilePath()); err != nil || cfg.Llama.EffortLevel != "none" {
		t.Errorf("a processor alone thinks before it answers: %q (%v)", cfg.Llama.EffortLevel, err)
	}
}

// A graphics card is fast enough for a model that thinks first.
func TestSetUp_LocalModelThinksOnAGraphicsCard(t *testing.T) {
	c := setupHome(t)
	defer func(was func() int) { computerGraphicsMB = was }(computerGraphicsMB)
	computerGraphicsMB = func() int { return 8192 }
	if res := SetUp(context.Background(), c, SetupChoice{Mode: "local", Model: "small"}); !res.OK {
		t.Fatalf("result = %+v", res)
	}
	if cfg, err := config.Load(config.ConfigFilePath()); err != nil || cfg.Llama.EffortLevel != "" {
		t.Errorf("effort = %q (%v)", cfg.Llama.EffortLevel, err)
	}
}

func TestSetUp_LocalModelForThisComputer(t *testing.T) {
	c := setupHome(t)
	defer func(memory, graphics func() int) { computerMemoryMB, computerGraphicsMB = memory, graphics }(computerMemoryMB, computerGraphicsMB)
	for _, test := range []struct {
		memory, graphics int
		want             string
	}{
		{0, 0, "small"}, {3800, 0, "small"}, {7700, 8188, "middle"}, {14500, 8188, "large"}, {64000, 24564, "large"},
		{64000, 512, "middle"}, // it would fit, but the processor alone takes minutes
	} {
		computerMemoryMB = func() int { return test.memory }
		computerGraphicsMB = func() int { return test.graphics }
		if res := CheckSetup(context.Background(), c, SetupChoice{Mode: "local"}); !res.OK || res.Model != test.want {
			t.Errorf("%d MB, graphics %d MB: %+v, want %s", test.memory, test.graphics, res, test.want)
		}
	}
	computerGraphicsMB = func() int { return 0 }
	if res := CheckSetup(context.Background(), c, SetupChoice{Mode: "local", Model: "large"}); !res.OK || res.Model != "large" {
		t.Errorf("chosen by the person: %+v", res)
	}
	computerMemoryMB = func() int { return 1900 }
	res := SetUp(context.Background(), c, SetupChoice{Mode: "local"})
	if res.OK || res.Problem == nil || res.Problem.Code != "too_small" {
		t.Errorf("a computer that carries none of them: %+v (%+v)", res, res.Problem)
	}
	untouched(t)
}

// The setup says which model to start with, the vendor's own list what there is.
func TestSetUp_StartingModel(t *testing.T) {
	c := setupHome(t)
	for _, test := range []struct {
		models []string
		asked  string
		want   string
	}{
		{[]string{"gpt-9", "gpt-4o", "whisper-1"}, "", "gpt-4o"},
		{[]string{"whisper-1", "gpt-9"}, "", "gpt-9"},
		{[]string{"gpt-9", "gpt-4o"}, "gpt-9-mine", "gpt-9-mine"},
	} {
		vendorAnswers(t, test.models, true, nil)
		res := CheckSetup(context.Background(), c, SetupChoice{Mode: "key", Provider: "openai", APIKey: "sk-1", Model: test.asked})
		if !res.OK || res.Model != test.want {
			t.Errorf("%v, asked for %q: %+v, want %s", test.models, test.asked, res, test.want)
		}
	}
}

// A model that is there already ends the job at once, and the note about it goes.
func TestBringChosenModel_AlreadyThere(t *testing.T) {
	a, modelsDir := newLocalModelApp(t)
	m := chosenModel{Repo: "maker/small-GGUF", File: "small-Q4_K_M.gguf", Bytes: 4}
	if err := m.save(); err != nil {
		t.Fatal(err)
	}
	if text := a.chosenModelOnTheWay(); text == "" {
		t.Error("a person who asks now is not told that the model is on its way")
	}
	if err := os.WriteFile(filepath.Join(modelsDir, m.File), []byte("GGUF"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.bringChosenModel()
	if _, ok := readChosenModel(); ok {
		t.Error("the note is still there")
	}
	if text := a.chosenModelOnTheWay(); text != "" {
		t.Errorf("still said to be on its way: %q", text)
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The model has arrived but the engine cannot be installed: the note stays for the
// next start, the attempts end, and the person hears what is wrong.
func TestBringChosenModel_NoEngine(t *testing.T) {
	a, modelsDir := newLocalModelApp(t)
	t.Setenv("PATH", t.TempDir()) // no compiler to build an engine with
	s := newSite(t)
	s.beacon("V4.6.0", nil) // no engine of Memo's own
	a.cfg.Llama.BinaryPath, a.update.client = "", s.client()
	answers := 0
	a.llamaInstaller = &llama.Installer{BaseDir: t.TempDir(), Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
		answers++
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r,
			Body: io.NopCloser(strings.NewReader(`{"tag_name":"b1","assets":[]}`))}, nil // nothing for this computer
	})}
	defer func(p, m time.Duration) { chosenModelPause, chosenModelPauseMax = p, m }(chosenModelPause, chosenModelPauseMax)
	chosenModelPause, chosenModelPauseMax = time.Millisecond, time.Millisecond
	m := chosenModel{Repo: "maker/small-GGUF", File: "small-Q4_K_M.gguf", Bytes: 4}
	if err := m.save(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelsDir, m.File), []byte("GGUF"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.bringChosenModel()
	if answers == 0 || answers > 2*chosenModelTries {
		t.Errorf("asked for the engine %d times", answers)
	}
	if _, ok := readChosenModel(); !ok {
		t.Error("the next start will not try again")
	}
	if text := a.chosenModelOnTheWay(); !strings.Contains(text, "engine") && !strings.Contains(text, "otor") {
		t.Errorf("the person is told %q", text)
	} else if err := a.ensureLocalModel(context.Background()); err == nil || err.Error() != text {
		t.Errorf("a question is answered with %v", err)
	}
	if !fromNetwork(fmt.Errorf("x: %w", &download.NetworkError{Err: io.EOF})) || fromNetwork(io.EOF) {
		t.Error("a broken connection is not told from other reasons")
	}
}

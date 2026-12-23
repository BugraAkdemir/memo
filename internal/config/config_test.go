package config

import (
	"bytes"
	"memo/internal/remoteauth"
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultValues(t *testing.T) {
	cfg := Default()
	if !cfg.Memory.EmbeddingAutoStart {
		t.Fatal("fresh installs must auto-start embeddings")
	}
	if cfg.API.BaseURL != "http://127.0.0.1:8081/v1" {
		t.Errorf("BaseURL = %q, want %q", cfg.API.BaseURL, "http://127.0.0.1:8081/v1")
	}
	if cfg.API.TimeoutSeconds != 120 {
		t.Errorf("TimeoutSeconds = %d, want 120", cfg.API.TimeoutSeconds)
	}
	if cfg.Memory.TopK != 8 {
		t.Errorf("Memory.TopK = %d, want 8", cfg.Memory.TopK)
	}
	if cfg.Memory.MinSimilarity != 0.25 {
		t.Errorf("Memory.MinSimilarity = %f, want 0.25", cfg.Memory.MinSimilarity)
	}
	if cfg.Memory.PinnedFactsPerTurn != 10 {
		t.Errorf("Memory.PinnedFactsPerTurn = %d, want 10", cfg.Memory.PinnedFactsPerTurn)
	}
	if cfg.Memory.QueryHistoryTurns != 1 {
		t.Errorf("Memory.QueryHistoryTurns = %d, want 1", cfg.Memory.QueryHistoryTurns)
	}
	if cfg.Memory.FactExtractionEveryNTurns != 3 {
		t.Errorf("Memory.FactExtractionEveryNTurns = %d, want 3", cfg.Memory.FactExtractionEveryNTurns)
	}
	if cfg.AgentMode.MaxIterations != 40 {
		t.Errorf("AgentMode.MaxIterations = %d, want 40", cfg.AgentMode.MaxIterations)
	}
	if !cfg.AgentMode.Enabled {
		t.Error("AgentMode.Enabled should default true")
	}
	if !cfg.WebSearch.Enabled {
		t.Error("WebSearch.Enabled should default true")
	}
	if cfg.AgentMode.TurnBudgetSecs != 1200 {
		t.Errorf("AgentMode.TurnBudgetSecs = %d, want 1200", cfg.AgentMode.TurnBudgetSecs)
	}
	if cfg.AgentMode.CodeModeMaxIterations != 80 || cfg.AgentMode.CodeModeMaxContinuations != 3 {
		t.Errorf("AgentMode CodeMode loop bounds = %d/%d, want 80/3",
			cfg.AgentMode.CodeModeMaxIterations, cfg.AgentMode.CodeModeMaxContinuations)
	}
	if !cfg.AgentMode.CodeModeAutoApproveEdits {
		t.Error("AgentMode.CodeModeAutoApproveEdits should default true")
	}
	if !cfg.AgentMode.WorkingSetEnabled || !cfg.AgentMode.ConversationCompactEnabled {
		t.Errorf("AgentMode working-set/compact should default on")
	}
	if !cfg.Memory.AutoFactExtraction {
		t.Error("Memory.AutoFactExtraction = false, want true for fresh installs")
	}
	if cfg.Llama.CtxSize != 8192 {
		t.Errorf("Llama.CtxSize = %d, want 8192", cfg.Llama.CtxSize)
	}
	if cfg.RemoteAccess.Enabled != false {
		t.Errorf("RemoteAccess.Enabled = %v, want false", cfg.RemoteAccess.Enabled)
	}
}

func TestLoadNonExistentCreatesDefault(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.API.BaseURL != "http://127.0.0.1:8081/v1" {
		t.Errorf("BaseURL = %q, want default", cfg.API.BaseURL)
	}

	if _, err := os.Stat(path); os.IsNotExist(err) {
		t.Error("config file was not created by Load()")
	}
}

func TestLoadValidYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	yamlContent := `
api:
  base_url: "http://test:9090/v1"
  timeout_seconds: 30
llama:
  ctx_size: 8192
  engine_mode: "cpu"
`
	if err := os.WriteFile(path, []byte(yamlContent), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.API.BaseURL != "http://test:9090/v1" {
		t.Errorf("BaseURL = %q, want %q", cfg.API.BaseURL, "http://test:9090/v1")
	}
	if cfg.API.TimeoutSeconds != 30 {
		t.Errorf("TimeoutSeconds = %d, want 30", cfg.API.TimeoutSeconds)
	}
	if cfg.Llama.CtxSize != 8192 {
		t.Errorf("CtxSize = %d, want 8192", cfg.Llama.CtxSize)
	}
	if cfg.Llama.EngineMode != "cpu" {
		t.Errorf("EngineMode = %q, want cpu", cfg.Llama.EngineMode)
	}
}

func TestLoadInvalidYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	if err := os.WriteFile(path, []byte("{invalid: "), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v, want defaults and a kept copy", err)
	}
	if cfg.Recovery == nil || cfg.Recovery.Partial {
		t.Fatalf("Recovery = %+v, want the name of the damaged file", cfg.Recovery)
	}
	if cfg.Memory.TopK != 8 {
		t.Errorf("Memory.TopK = %d, want the default", cfg.Memory.TopK)
	}
	cfg.Beta = true
	if err := Save(cfg); err != nil {
		t.Fatal(err)
	}
	kept, err := os.ReadFile(cfg.Recovery.File)
	if err != nil || string(kept) != "{invalid: " {
		t.Fatalf("the damaged file was not kept: %q, %v", kept, err)
	}

	// The next start knows what happened, and goes on with the new file.
	again, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Beta || again.Recovery == nil || again.Recovery.File != cfg.Recovery.File {
		t.Errorf("after a restart: Beta=%v Recovery=%+v", again.Beta, again.Recovery)
	}
}

// One value of the wrong type must not cost the settings next to it.
func TestLoadKeepsTheOtherSettingsWhenOneValueIsWrong(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := "llama:\n  port: abc\n  ctx_size: 16384\nidentity:\n  assistant_name: Ada\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Recovery == nil || !cfg.Recovery.Partial {
		t.Fatalf("Recovery = %+v, want a partial one", cfg.Recovery)
	}
	if cfg.Identity.AssistantName != "Ada" || cfg.Llama.CtxSize != 16384 {
		t.Errorf("readable settings were lost: name=%q ctx=%d", cfg.Identity.AssistantName, cfg.Llama.CtxSize)
	}
	if want := Default().Llama.Port; cfg.Llama.Port != want {
		t.Errorf("Llama.Port = %d, want the default %d", cfg.Llama.Port, want)
	}
	if kept, err := os.ReadFile(cfg.Recovery.File); err != nil || string(kept) != content {
		t.Errorf("the original was not kept: %q, %v", kept, err)
	}
}

// A power cut leaves an empty file behind. That is not a first start.
func TestLoadEmptyFileIsReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil || cfg.Recovery == nil {
		t.Fatalf("Load() = %+v, %v; want defaults and a notice", cfg, err)
	}
}

// Where the damaged file cannot be moved, nothing may be saved over it.
func TestSaveNeverReplacesADamagedFileThatIsStillInPlace(t *testing.T) {
	ResetForTests()
	t.Cleanup(ResetForTests)
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("{invalid: "), 0600); err != nil {
		t.Fatal(err)
	}
	// A directory that is not empty at the new name makes the rename fail, also
	// for root.
	blocked := filepath.Join(filepath.Dir(path), "blocked")
	if err := os.MkdirAll(filepath.Join(blocked, "x"), 0700); err != nil {
		t.Fatal(err)
	}
	damaged = &damagedConfig{path: path, keepAs: blocked}
	cfgPath = path
	if err := Save(Default()); err == nil {
		t.Fatal("Save() replaced the damaged file")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "{invalid: " {
		t.Fatalf("the damaged file is gone: %q, %v", data, err)
	}
	damaged.keepAs = path + ".broken"
	if err := Save(Default()); err != nil {
		t.Fatalf("Save() once the file can be moved: %v", err)
	}
	if data, _ := os.ReadFile(path + ".broken"); string(data) != "{invalid: " {
		t.Errorf("kept file = %q", data)
	}
}

func TestLoadSetsInstance(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	got := Get()
	if got.API.BaseURL != cfg.API.BaseURL {
		t.Errorf("Get().BaseURL = %q, want %q", got.API.BaseURL, cfg.API.BaseURL)
	}
}

func TestGetBeforeLoadReturnsDefault(t *testing.T) {
	instance = nil
	cfg := Get()
	if cfg.API.BaseURL != "http://127.0.0.1:8081/v1" {
		t.Errorf("Get() before Load() = %+v, want default", cfg)
	}
}

func TestSaveAndReload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	cfg.Llama.EngineMode = "nvidia"
	cfg.Llama.CtxSize = 16384
	if err := Save(cfg); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("reload Load() error = %v", err)
	}
	if reloaded.Llama.EngineMode != "nvidia" {
		t.Errorf("EngineMode = %q, want nvidia", reloaded.Llama.EngineMode)
	}
	if reloaded.Llama.CtxSize != 16384 {
		t.Errorf("CtxSize = %d, want 16384", reloaded.Llama.CtxSize)
	}
}

// TestMemoryRecencyKnobsZeroSurvivesLoad is the BUG-SCAN10 regression: a
// config.yaml that explicitly sets these to 0 to opt out of recency
// weighting / history enrichment must not be silently forced back to the
// defaults, while an absent key still keeps the default.
func TestMemoryRecencyKnobsZeroSurvivesLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("memory:\n  recency_half_life_days: 0\n  query_history_turns: 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Memory.RecencyHalfLifeDays != 0 {
		t.Errorf("explicit recency_half_life_days: 0 became %d", cfg.Memory.RecencyHalfLifeDays)
	}
	if cfg.Memory.QueryHistoryTurns != 0 {
		t.Errorf("explicit query_history_turns: 0 became %d", cfg.Memory.QueryHistoryTurns)
	}

	// Absent keys still keep Default()'s values.
	path2 := filepath.Join(dir, "config2.yaml")
	if err := os.WriteFile(path2, []byte("memory:\n  top_k: 7\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg2, err := Load(path2)
	if err != nil {
		t.Fatalf("Load2: %v", err)
	}
	if cfg2.Memory.RecencyHalfLifeDays != 30 || cfg2.Memory.QueryHistoryTurns != 1 {
		t.Errorf("absent keys should keep defaults, got half-life=%d turns=%d",
			cfg2.Memory.RecencyHalfLifeDays, cfg2.Memory.QueryHistoryTurns)
	}
}

func TestValidateFixesEmptyFields(t *testing.T) {
	cfg := &AppConfig{}
	cfg.validate()

	if cfg.API.BaseURL != "http://127.0.0.1:8081/v1" {
		t.Errorf("BaseURL = %q, want default after validate", cfg.API.BaseURL)
	}
	if cfg.API.TimeoutSeconds != 120 {
		t.Errorf("TimeoutSeconds = %d, want 120", cfg.API.TimeoutSeconds)
	}
	if cfg.Memory.TopK != 8 {
		t.Errorf("TopK = %d, want 8", cfg.Memory.TopK)
	}
	if cfg.Llama.CtxSize != 8192 {
		t.Errorf("CtxSize = %d, want 8192", cfg.Llama.CtxSize)
	}
	if cfg.Llama.Port != 8081 {
		t.Errorf("Port = %d, want 8081", cfg.Llama.Port)
	}
	if cfg.Swarm.RPCPort != 50052 {
		t.Errorf("Swarm.RPCPort = %d, want 50052", cfg.Swarm.RPCPort)
	}
	if cfg.Swarm.Role != "none" {
		t.Errorf("Swarm.Role = %q, want %q", cfg.Swarm.Role, "none")
	}
	if cfg.Memory.PinnedFactsPerTurn != 10 {
		t.Errorf("Memory.PinnedFactsPerTurn = %d, want 10 after validate", cfg.Memory.PinnedFactsPerTurn)
	}
	// BUG-SCAN10: 0 is a documented opt-out for these two, so validate()
	// leaves it alone (only a negative is a real error). An absent key keeps
	// Default()'s 30 / 1 because Load() unmarshals over Default(), covered by
	// TestMemoryRecencyKnobsZeroSurvivesLoad below.
	if cfg.Memory.RecencyHalfLifeDays != 0 {
		t.Errorf("Memory.RecencyHalfLifeDays = %d, want 0 left as the opt-out", cfg.Memory.RecencyHalfLifeDays)
	}
	if cfg.Memory.QueryHistoryTurns != 0 {
		t.Errorf("Memory.QueryHistoryTurns = %d, want 0 left as the opt-out", cfg.Memory.QueryHistoryTurns)
	}
	if cfg.Memory.FactExtractionEveryNTurns != 3 {
		t.Errorf("Memory.FactExtractionEveryNTurns = %d, want 3 after validate", cfg.Memory.FactExtractionEveryNTurns)
	}
	if cfg.AgentMode.MaxIterations != 40 {
		t.Errorf("AgentMode.MaxIterations = %d, want 40 after validate", cfg.AgentMode.MaxIterations)
	}
	if cfg.AgentMode.TurnBudgetSecs != 1200 {
		t.Errorf("AgentMode.TurnBudgetSecs = %d, want 1200 after validate (adopted for older configs)", cfg.AgentMode.TurnBudgetSecs)
	}
	if !cfg.AgentMode.WorkingSetEnabled {
		t.Error("AgentMode.WorkingSetEnabled should be adopted true by validate for an older config")
	}
}

// TestValidateRaisesIneffectiveMinSimilarity: 0.1 gates out effectively
// nothing. validate() must raise anything below 0.15 to the default so it
// starts actually filtering — while leaving a deliberately-chosen value like
// 0.2 alone.
func TestValidateRaisesIneffectiveMinSimilarity(t *testing.T) {
	low := &AppConfig{Memory: MemoryConfig{MinSimilarity: 0.1}}
	low.validate()
	if low.Memory.MinSimilarity != 0.25 {
		t.Errorf("MinSimilarity 0.1 -> %f, want 0.25", low.Memory.MinSimilarity)
	}

	deliberate := &AppConfig{Memory: MemoryConfig{MinSimilarity: 0.2}}
	deliberate.validate()
	if deliberate.Memory.MinSimilarity != 0.2 {
		t.Errorf("MinSimilarity 0.2 -> %f, want it left at 0.2", deliberate.Memory.MinSimilarity)
	}
}

// TestLoad_ConvertsMinSimilarityToTheCosineScale: a value saved by an older
// version was measured on another scale. Read as a cosine, 0.7 would drop
// nearly every memory of a person who had tuned it.
func TestLoad_ConvertsMinSimilarityToTheCosineScale(t *testing.T) {
	for _, c := range []struct {
		yaml string
		want float32
	}{
		{"memory:\n    min_similarity: 0.35\n", 0.25}, // the old default filtered nothing
		{"memory:\n    min_similarity: 0.75\n", 0.5},
		{"memory:\n    top_k: 5\n", 0.25},
		{"memory:\n    min_similarity: 0.75\n    similarity_scale: cosine\n", 0.75},
	} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(c.yaml), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.Memory.MinSimilarity != c.want {
			t.Errorf("%q -> %f, want %f", c.yaml, cfg.Memory.MinSimilarity, c.want)
		}
		// Saved and loaded again it stays what it is.
		if err := saveToFile(cfg, path); err != nil {
			t.Fatal(err)
		}
		if cfg, err = Load(path); err != nil || cfg.Memory.MinSimilarity != c.want {
			t.Errorf("%q after saving -> %v, %v", c.yaml, cfg, err)
		}
	}
}

func TestTTSDefaults(t *testing.T) {
	cfg := Default()
	if cfg.TTS.Enabled {
		t.Error("Default().TTS.Enabled = true, want false — Piper isn't bundled by default yet")
	}
	if cfg.TTS.ModelPath != "" {
		t.Errorf("Default().TTS.ModelPath = %q, want empty — no voice auto-selection in Faz 1", cfg.TTS.ModelPath)
	}
}

// TestMoodDefaultsOff: the mood engine rewrites the assistant's tone on
// every message, so finding it already running on a brand-new install is a
// surprise, not a feature. Reported by a user who kept meeting it enabled
// after a fresh install. Unlike WebSearch (also once off by default for a
// similar-sounding reason, since flipped to on — see WebSearchConfig's own
// comment in config.go for why that reasoning no longer applies to it),
// Mood's surprise factor is about tone changing invisibly, which a
// tool-calling redesign wouldn't change.
func TestMoodDefaultsOff(t *testing.T) {
	if Default().Mood.Enabled {
		t.Error("Default().Mood.Enabled = true, want false on a fresh install")
	}
}

// TestExplicitMoodEnabledSurvivesLoad guards the other half: flipping the
// default must not quietly disable mood for anyone who already turned it
// on, since Load overlays their config.yaml onto Default().
func TestExplicitMoodEnabledSurvivesLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("mood:\n    enabled: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Mood.Enabled {
		t.Error("an explicit mood.enabled: true was lost when the default flipped")
	}
}

func TestSwarmDefaults(t *testing.T) {
	cfg := Default()
	if cfg.Swarm.RPCPort != 50052 {
		t.Errorf("Default().Swarm.RPCPort = %d, want 50052", cfg.Swarm.RPCPort)
	}
	if cfg.Swarm.Role != "none" {
		t.Errorf("Default().Swarm.Role = %q, want %q", cfg.Swarm.Role, "none")
	}
	if len(cfg.Swarm.Workers) != 0 {
		t.Errorf("Default().Swarm.Workers = %v, want empty", cfg.Swarm.Workers)
	}
}

func TestValidateClampsSwarmRPCPort(t *testing.T) {
	cases := []struct {
		in, want int
	}{
		{0, 50052},
		{-1, 50052},
		{70000, 50052},
		{50052, 50052},
		{12345, 12345},
	}
	for _, c := range cases {
		cfg := &AppConfig{Swarm: SwarmConfig{RPCPort: c.in}}
		cfg.validate()
		if cfg.Swarm.RPCPort != c.want {
			t.Errorf("validate() with RPCPort=%d = %d, want %d", c.in, cfg.Swarm.RPCPort, c.want)
		}
	}
}

// TestValidateClampsSwarmWorkerSharePercent mirrors the Llama.Temperature/
// TopP negative-only-clamp reasoning above, but for a bounded [0,100] range
// instead of a floor-only one: an out-of-range share (typo, a bad client
// request) gets pulled back into range rather than silently accepted and
// fed straight into --tensor-split.
func TestValidateClampsSwarmWorkerSharePercent(t *testing.T) {
	cfg := &AppConfig{Swarm: SwarmConfig{Workers: []SwarmWorkerConfig{
		{ID: "a", SharePercent: -5},
		{ID: "b", SharePercent: 150},
		{ID: "c", SharePercent: 30},
	}}}
	cfg.validate()

	want := []float64{0, 100, 30}
	for i, w := range cfg.Swarm.Workers {
		if w.SharePercent != want[i] {
			t.Errorf("Workers[%d].SharePercent = %v, want %v", i, w.SharePercent, want[i])
		}
	}
}

// TestValidateDedupesSwarmWorkerIDs is the regression test for a duplicate
// worker ID silently aliasing two WorkerSlot entries at the same
// --tensor-split position when internal/swarm looks one up by ID — only the
// first occurrence of a given ID should survive validate().
func TestValidateDedupesSwarmWorkerIDs(t *testing.T) {
	cfg := &AppConfig{Swarm: SwarmConfig{Workers: []SwarmWorkerConfig{
		{ID: "dup", Label: "first"},
		{ID: "unique", Label: "kept"},
		{ID: "dup", Label: "second — should be dropped"},
	}}}
	cfg.validate()

	if len(cfg.Swarm.Workers) != 2 {
		t.Fatalf("len(Workers) = %d, want 2 after dedup, got %+v", len(cfg.Swarm.Workers), cfg.Swarm.Workers)
	}
	if cfg.Swarm.Workers[0].Label != "first" {
		t.Errorf("Workers[0].Label = %q, want %q (first occurrence kept)", cfg.Swarm.Workers[0].Label, "first")
	}
	if cfg.Swarm.Workers[1].ID != "unique" {
		t.Errorf("Workers[1].ID = %q, want %q", cfg.Swarm.Workers[1].ID, "unique")
	}
}

// TestValidatePreservesExplicitZeroTemperatureAndTopP is a regression test
// for BUG-QM2: validate() used a `<= 0` check for Temperature/TopP, so an
// intentional 0 (greedy decoding) was indistinguishable from "never set" and
// got silently reset to the 0.7/0.9 default on every config.Save() call —
// not just on initial load. Only a genuinely invalid negative value should
// be defaulted now (matching the `< 0` check MaxTokens already used).
func TestValidatePreservesExplicitZeroTemperatureAndTopP(t *testing.T) {
	cfg := &AppConfig{Llama: LlamaConfig{Temperature: 0, TopP: 0, MaxTokens: 0}}
	cfg.validate()

	if cfg.Llama.Temperature != 0 {
		t.Errorf("Temperature = %v, want 0 to survive validate()", cfg.Llama.Temperature)
	}
	if cfg.Llama.TopP != 0 {
		t.Errorf("TopP = %v, want 0 to survive validate()", cfg.Llama.TopP)
	}
	if cfg.Llama.MaxTokens != 0 {
		t.Errorf("MaxTokens = %v, want 0 to survive validate()", cfg.Llama.MaxTokens)
	}

	// A genuinely invalid negative value must still be defaulted.
	cfg2 := &AppConfig{Llama: LlamaConfig{Temperature: -1, TopP: -1, MaxTokens: -1}}
	cfg2.validate()
	if cfg2.Llama.Temperature != 0.7 {
		t.Errorf("Temperature = %v, want defaulted to 0.7 for a negative input", cfg2.Llama.Temperature)
	}
	if cfg2.Llama.TopP != 0.9 {
		t.Errorf("TopP = %v, want defaulted to 0.9 for a negative input", cfg2.Llama.TopP)
	}
	if cfg2.Llama.MaxTokens != 0 {
		t.Errorf("MaxTokens = %v, want defaulted to 0 for a negative input", cfg2.Llama.MaxTokens)
	}
}

func TestFilePermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	if _, err := Load(path); err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&0077 != 0 {
		t.Errorf("config file has group/other perms: %o", info.Mode())
	}
}

func TestRebaseDataPath(t *testing.T) {
	base := DataDir() // resolved once per process

	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"data", base},
		{"./data", base},
		{"data/models", DataPath("models")},
		{"./data/memory", DataPath("memory")},
		{"./data/sync_token.json", DataPath("sync_token.json")},
		{"custom/dir", "custom/dir"}, // not under data/ — unchanged
	}
	for _, c := range cases {
		if got := rebaseDataPath(c.in); got != c.want {
			t.Errorf("rebaseDataPath(%q) = %q, want %q", c.in, got, c.want)
		}
	}

	// Absolute paths must be returned unchanged.
	abs := filepath.Join(t.TempDir(), "data", "models")
	if got := rebaseDataPath(abs); got != abs {
		t.Errorf("rebaseDataPath(%q) = %q, want unchanged", abs, got)
	}
}

func TestDefault_AuthModeDefaultsToToken(t *testing.T) {
	cfg := Default()
	if cfg.RemoteAccess.AuthMode != "token" {
		t.Errorf("AuthMode = %q, want %q", cfg.RemoteAccess.AuthMode, "token")
	}
}

func TestValidate_DefaultsEmptyAuthModeToToken(t *testing.T) {
	cfg := Default()
	cfg.RemoteAccess.AuthMode = "" // simulate a pre-Faz-2 config with no auth_mode key at all
	fixes := cfg.validate()
	if cfg.RemoteAccess.AuthMode != "token" {
		t.Errorf("AuthMode = %q, want %q", cfg.RemoteAccess.AuthMode, "token")
	}
	found := false
	for _, f := range fixes {
		if f == "RemoteAccess.AuthMode" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected validate() to report RemoteAccess.AuthMode as fixed, got %v", fixes)
	}
}

// TestLoad_MigratesLegacyPlaintextToken is the core Faz 2 backward-compat
// guarantee: an existing user's pre-upgrade config.yaml (plaintext token,
// no devices list) must silently migrate to a hashed device record on
// load, with the plaintext never touching disk again — no manual action,
// no re-pairing required, same token value still works.
func TestLoad_MigratesLegacyPlaintextToken(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	const legacyToken = "memo-aaaaaaaaaaaaaaaaaaaaaaaa"
	yamlContent := "remote_access:\n  enabled: true\n  port: 8090\n  token: \"" + legacyToken + "\"\n"
	if err := os.WriteFile(path, []byte(yamlContent), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.RemoteAccess.Token != "" {
		t.Errorf("expected plaintext Token to be cleared after migration, got %q", cfg.RemoteAccess.Token)
	}
	if len(cfg.RemoteAccess.Devices) != 1 {
		t.Fatalf("expected exactly one migrated device, got %d", len(cfg.RemoteAccess.Devices))
	}
	dev := cfg.RemoteAccess.Devices[0]
	if dev.Name != "Legacy" {
		t.Errorf("migrated device Name = %q, want %q", dev.Name, "Legacy")
	}
	if !remoteauth.VerifyTokenHash(dev.TokenHash, legacyToken) {
		t.Error("expected migrated device's hash to verify against the original legacy token")
	}

	// Re-read the file from disk directly (not through Load's in-memory
	// cfg) to confirm the plaintext was actually rewritten, not just
	// scrubbed from the returned struct.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(legacyToken)) {
		t.Error("expected the persisted config.yaml to no longer contain the plaintext legacy token")
	}
}

func TestLoad_NoMigrationWhenNoLegacyToken(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(cfg.RemoteAccess.Devices) != 0 {
		t.Errorf("expected no devices on a fresh config, got %d", len(cfg.RemoteAccess.Devices))
	}
}

// ── Faz 5.1 (yapacam.md): legacy single-credential → Accounts migration ─

func TestLoad_MigratesLegacyPasswordCredentialIntoAdminAccount(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	yamlContent := "remote_access:\n  auth_mode: password\n  username: alice\n  password_hash: \"$argon2id$fakehash$\"\n"
	if err := os.WriteFile(path, []byte(yamlContent), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(cfg.RemoteAccess.Accounts) != 1 {
		t.Fatalf("expected exactly one migrated account, got %d", len(cfg.RemoteAccess.Accounts))
	}
	acc := cfg.RemoteAccess.Accounts[0]
	if acc.Username != "alice" {
		t.Errorf("migrated account Username = %q, want %q", acc.Username, "alice")
	}
	if acc.Role != "admin" {
		t.Errorf("migrated account Role = %q, want %q", acc.Role, "admin")
	}
	if acc.PasswordHash != "$argon2id$fakehash$" {
		t.Errorf("migrated account PasswordHash = %q, want the original hash carried over unchanged", acc.PasswordHash)
	}
	// Unlike migrateLegacyRemoteToken, the legacy fields must survive —
	// GetRemoteAccessStatus and the desktop Settings tab still read them.
	if cfg.RemoteAccess.Username != "alice" || cfg.RemoteAccess.PasswordHash == "" {
		t.Error("expected legacy Username/PasswordHash to remain set after migration, not be blanked")
	}
}

func TestLoad_NoAccountMigrationWhenNoLegacyPassword(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(cfg.RemoteAccess.Accounts) != 0 {
		t.Errorf("expected no accounts on a fresh config with no legacy password, got %d", len(cfg.RemoteAccess.Accounts))
	}
}

func TestMigrateLegacyRemoteAccount_NoOpWhenAccountsAlreadyPresent(t *testing.T) {
	cfg := Default()
	cfg.RemoteAccess.Username = "alice"
	cfg.RemoteAccess.PasswordHash = "somehash"
	cfg.RemoteAccess.Accounts = []Account{{ID: "existing", Username: "bob", PasswordHash: "otherhash", Role: "admin"}}

	if migrateLegacyRemoteAccount(cfg) {
		t.Error("expected no migration when Accounts is already non-empty")
	}
	if len(cfg.RemoteAccess.Accounts) != 1 || cfg.RemoteAccess.Accounts[0].Username != "bob" {
		t.Error("expected the existing Accounts list to be left untouched")
	}
}

func TestLoadEmbeddingAutoStartPreservesExplicitStop(t *testing.T) {
	for _, value := range []string{"", "    embedding_auto_start: false\n", "    embedding_auto_start: true\n"} {
		t.Run(value, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte("memory:\n    memory_enabled: true\n"+value), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			want := value != "    embedding_auto_start: false\n"
			if cfg.Memory.EmbeddingAutoStart != want {
				t.Fatalf("auto-start=%v, want %v", cfg.Memory.EmbeddingAutoStart, want)
			}
		})
	}
}

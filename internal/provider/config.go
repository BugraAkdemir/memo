package provider

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"memo/internal/logx"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"time"

	"memo/internal/config"
	"memo/internal/fileutil"
)

// ConfigManager manages provider configurations with encrypted API keys.
type ConfigManager struct {
	mu        sync.RWMutex
	filePath  string
	configs   []ProviderConfig
	masterKey []byte
}

// NewConfigManager creates a new provider config manager.
// masterKey is used to encrypt/decrypt API keys (32 bytes for AES-256).
func NewConfigManager(filePath string, masterKey []byte) *ConfigManager {
	if len(masterKey) == 0 {
		// Fallback: derive from machine ID or use a hardware-bound key
		masterKey = defaultMachineKey()
	}
	// Ensure we have a 32-byte key for AES-256
	key := make([]byte, 32)
	copy(key, masterKey)

	cm := &ConfigManager{
		filePath:  filePath,
		configs:   []ProviderConfig{},
		masterKey: key,
	}
	cm.Load()
	return cm
}

// Load reads provider configs from the JSON file.
func (cm *ConfigManager) Load() {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	data, err := os.ReadFile(cm.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			cm.configs = defaultConfigs()
			if err := cm.saveLocked(); err != nil {
				logx.Printf("PROVIDER: failed to initialize config: %v", err)
			}
			return
		}
		logx.Printf("PROVIDER: failed to load config: %v", err)
		cm.configs = defaultConfigs()
		return
	}

	var stored struct {
		Configs []providerConfigStored `json:"providers"`
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		logx.Printf("PROVIDER: failed to parse config: %v", err)
		cm.configs = defaultConfigs()
		return
	}

	cm.configs = make([]ProviderConfig, 0, len(stored.Configs))
	droppedLegacy := 0
	for _, s := range stored.Configs {
		if legacySubscriptionTypes[s.Type] {
			droppedLegacy++
			continue
		}
		apiKey, err := cm.decrypt(s.APIKeyEncrypted)
		if err != nil {
			logx.Printf("PROVIDER: failed to decrypt key for %s: %v", s.Type, err)
			apiKey = ""
		}
		cm.configs = append(cm.configs, ProviderConfig{
			Type:          s.Type,
			Name:          s.Name,
			APIKey:        apiKey,
			BaseURL:       s.BaseURL,
			Model:         s.Model,
			Models:        append([]ConfiguredModel(nil), s.Models...),
			Enabled:       s.Enabled,
			Priority:      s.Priority,
			Temperature:   s.Temperature,
			TopP:          s.TopP,
			MaxTokens:     s.MaxTokens,
			EffortLevel:   s.EffortLevel,
			ContextTokens: s.ContextTokens,
		})
	}
	if droppedLegacy > 0 {
		// Persist the cleanup now, so a stale entry cannot come back on the next
		// load (or ride along into a backup) once nothing reads it any more.
		logx.Printf("PROVIDER: removed %d legacy subscription provider(s) (gemini-sub / claude-sub); sign in under Settings > Subscriptions instead", droppedLegacy)
		if err := cm.saveLocked(); err != nil {
			logx.Printf("PROVIDER: failed to persist legacy cleanup: %v", err)
		}
	}
}

// legacySubscriptionTypes are provider types that no longer exist: the per-vendor
// subscription providers were replaced by the single "Subscriptions" provider that
// fronts the bundled CLIProxyAPI sidecar. A providers.json written by an older
// build (or restored from a backup) can still carry them; they are dropped on load
// rather than left as dead entries that fail with "unsupported provider type" and
// that routing, the gateway model list and the UI would all still see.
var legacySubscriptionTypes = map[ProviderType]bool{
	"gemini-sub": true,
	"claude-sub": true,
}

// Save persists provider configs to the JSON file with encrypted API keys.
func (cm *ConfigManager) Save() error {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	return cm.saveLocked()
}

func (cm *ConfigManager) saveLocked() error {
	stored := struct {
		Configs []providerConfigStored `json:"providers"`
	}{
		Configs: make([]providerConfigStored, 0, len(cm.configs)),
	}

	for _, cfg := range cm.configs {
		encrypted, err := cm.encrypt(cfg.APIKey)
		if err != nil {
			return fmt.Errorf("encrypt provider key: %w", err)
		}
		stored.Configs = append(stored.Configs, providerConfigStored{
			Type:            cfg.Type,
			Name:            cfg.Name,
			APIKeyEncrypted: encrypted,
			BaseURL:         cfg.BaseURL,
			Model:           cfg.Model,
			Models:          cfg.Models,
			Enabled:         cfg.Enabled,
			Priority:        cfg.Priority,
			Temperature:     cfg.Temperature,
			TopP:            cfg.TopP,
			MaxTokens:       cfg.MaxTokens,
			EffortLevel:     cfg.EffortLevel,
			ContextTokens:   cfg.ContextTokens,
		})
	}

	data, err := json.MarshalIndent(stored, "", "  ")
	if err != nil {
		return fmt.Errorf("encode provider configuration: %w", err)
	}

	dir := filepath.Dir(cm.filePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create provider configuration directory: %w", err)
	}

	if err := fileutil.AtomicWrite(cm.filePath, data, 0600); err != nil {
		return fmt.Errorf("write provider configuration: %w", err)
	}
	return nil
}

// GetAll returns a copy of all provider configs (API keys in plaintext).
func (cm *ConfigManager) GetAll() []ProviderConfig {
	cm.mu.RLock()
	defer cm.mu.RUnlock()

	configs := make([]ProviderConfig, len(cm.configs))
	copy(configs, cm.configs)
	for i := range configs {
		configs[i].Models = append([]ConfiguredModel(nil), configs[i].Models...)
	}
	return configs
}

// GetEnabled returns only enabled provider configs, sorted by Priority
// descending (higher number = tried first) — matching Router.UpdateConfigs/
// getActiveEntries's actual sort direction (router.go) and the Settings UI's
// own documented convention (l10n.dart's priority_hint: "Higher = preferred.
// Empty = 0."). This used to sort ascending with a comment claiming the
// opposite was true, so a caller that falls back to GetEnabled()[0] when the
// configured active provider isn't found (resolveAgentProvider,
// WhatsApp self-chat's equivalent fallback) picked the LEAST-preferred
// enabled provider instead of the most-preferred one.
func (cm *ConfigManager) GetEnabled() []ProviderConfig {
	cm.mu.RLock()
	defer cm.mu.RUnlock()

	var enabled []ProviderConfig
	for _, cfg := range cm.configs {
		if cfg.Enabled {
			cfg.Models = append([]ConfiguredModel(nil), cfg.Models...)
			enabled = append(enabled, cfg)
		}
	}
	sort.Slice(enabled, func(i, j int) bool {
		return enabled[i].Priority > enabled[j].Priority
	})
	return enabled
}

// Set sets a provider config (add or update).
func (cm *ConfigManager) Set(cfg ProviderConfig) error {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	cfg.Models = append([]ConfiguredModel(nil), cfg.Models...)

	// Match on Name (user-facing unique label) first, fall back to Type for legacy.
	key := cfg.Name
	if key == "" {
		key = string(cfg.Type)
	}
	for i, c := range cm.configs {
		matchKey := c.Name
		if matchKey == "" {
			matchKey = string(c.Type)
		}
		if matchKey == key {
			cm.configs[i] = cfg
			if err := cm.saveLocked(); err != nil {
				cm.configs[i] = c
				return err
			}
			return nil
		}
	}
	cm.configs = append(cm.configs, cfg)
	if err := cm.saveLocked(); err != nil {
		cm.configs = cm.configs[:len(cm.configs)-1]
		return err
	}
	return nil
}

// ErrNameTaken says that another provider already carries the wanted name.
var ErrNameTaken = errors.New("another provider has this name")

// Rename replaces the provider called oldName with cfg, which carries the new
// name, in one save and at the same place in the list.
func (cm *ConfigManager) Rename(oldName string, cfg ProviderConfig) error {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	at := -1
	for i, c := range cm.configs {
		switch c.Name {
		case oldName:
			at = i
		case cfg.Name:
			return ErrNameTaken
		}
	}
	if at < 0 {
		return fmt.Errorf("no provider is called %q", oldName)
	}
	previous := cm.configs[at]
	cfg.Models = append([]ConfiguredModel(nil), cfg.Models...)
	cm.configs[at] = cfg
	if err := cm.saveLocked(); err != nil {
		cm.configs[at] = previous
		return err
	}
	return nil
}

// Delete removes a provider config by type or name.
// If name is non-empty, it matches on Name first. Falls back to Type match.
func (cm *ConfigManager) Delete(pt ProviderType, name ...string) error {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	if len(name) > 0 && name[0] != "" {
		for i, cfg := range cm.configs {
			if cfg.Name == name[0] {
				return cm.deleteLocked(i)
			}
		}
		return nil
	}

	for i, cfg := range cm.configs {
		if cfg.Type == pt {
			return cm.deleteLocked(i)
		}
	}
	return nil
}

// Keep the old slice intact until the replacement is durably written.
func (cm *ConfigManager) deleteLocked(i int) error {
	previous := cm.configs
	cm.configs = append(append([]ProviderConfig(nil), previous[:i]...), previous[i+1:]...)
	if err := cm.saveLocked(); err != nil {
		cm.configs = previous
		return err
	}
	return nil
}

// encrypt encrypts plaintext with AES-256-GCM.
func (cm *ConfigManager) encrypt(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}

	block, err := aes.NewCipher(cm.masterKey)
	if err != nil {
		return "", err
	}

	aesGCM, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}

	nonce := make([]byte, aesGCM.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}

	ciphertext := aesGCM.Seal(nonce, nonce, []byte(plaintext), nil)
	return hex.EncodeToString(ciphertext), nil
}

// decrypt decrypts hex-encoded AES-256-GCM ciphertext.
func (cm *ConfigManager) decrypt(encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}

	ciphertext, err := hex.DecodeString(encoded)
	if err != nil {
		return "", err
	}

	block, err := aes.NewCipher(cm.masterKey)
	if err != nil {
		return "", err
	}

	aesGCM, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}

	nonceSize := aesGCM.NonceSize()
	if len(ciphertext) < nonceSize {
		return "", fmt.Errorf("ciphertext too short")
	}

	nonce, ciphertext := ciphertext[:nonceSize], ciphertext[nonceSize:]
	plaintext, err := aesGCM.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", err
	}

	return string(plaintext), nil
}

// TestConnection tests a provider config and returns the result.
func (cm *ConfigManager) TestConnection(cfg *ProviderConfig) error {
	p, err := NewProvider(*cfg)
	if err != nil {
		return err
	}
	// A web chat has no "reachable" to test: the only probe is a real message
	// in the person's real account. Its readiness (signed in or not) is shown
	// in Settings › Web chat instead.
	if IsOptInOnly(cfg.Type) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Try a simple chat completion (more reliable than ListModels for testing)
	_, err = p.ChatCompletion(ctx, ChatRequest{
		Model: cfg.Model,
		Messages: []Message{
			TextMessage("user", "Say exactly 'ok' and nothing else"),
		},
		MaxTokens:   10,
		Temperature: 0,
	})
	if err != nil {
		// Fallback: try listing models
		ctx2, cancel2 := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel2()
		_, listErr := p.ListModels(ctx2)
		if listErr != nil {
			return fmt.Errorf("chat: %v; list: %v", err, listErr)
		}
		return fmt.Errorf("server is reachable, but the selected model did not answer: %w", err)
	}
	return nil
}

type providerConfigStored struct {
	Models          []ConfiguredModel `json:"models,omitempty"`
	Type            ProviderType      `json:"type"`
	Name            string            `json:"name"`
	APIKeyEncrypted string            `json:"api_key_encrypted"`
	BaseURL         string            `json:"base_url,omitempty"`
	Model           string            `json:"model"`
	Enabled         bool              `json:"enabled"`
	Priority        int               `json:"priority"`
	Temperature     float64           `json:"temperature,omitempty"`
	TopP            float64           `json:"top_p,omitempty"`
	MaxTokens       int               `json:"max_tokens,omitempty"`
	EffortLevel     string            `json:"effort_level,omitempty"`
	ContextTokens   int               `json:"context_tokens,omitempty"`
}

// defaultConfigs is what a fresh install's providers.json starts as. Used
// to seed every known provider type as a disabled placeholder entry — the
// Settings > API Providers list showed OpenAI/Gemini/Grok/Claude/
// OpenRouter/Groq/Ollama/OpenCode Zen/OpenCode Go as "Disabled" cards
// before the user had ever touched any of them, which only grew more
// cluttered as new provider types (Kilo, ...) were added. Direct user
// feedback: this list should show only what was actually added via "Add
// Provider," nothing pre-populated. Existing installs whose providers.json
// already has these seeded entries aren't touched here (Load() only calls
// this when the file doesn't exist yet or fails to parse) — see
// providers_tab.dart's own filter for how an already-cluttered existing
// list is handled without a destructive migration.
func defaultConfigs() []ProviderConfig {
	return []ProviderConfig{}
}

// defaultMachineKey derives a machine-specific key from hardware info.
// It first tries to load a previously generated random key from disk,
// then falls back to platform-specific machine IDs. If all fail, a new
// random key is generated and persisted for future use.
func defaultMachineKey() []byte {
	// 1. Try to load a previously generated random key. Route through the
	// canonical data dir (honours MEMO_DATA_DIR and %ProgramData% on Windows)
	// rather than a CWD-relative "data" folder, so a different launch directory
	// can't miss the key and silently re-key the encrypted provider secrets.
	keyDir := config.DataDir()
	keyPath := filepath.Join(keyDir, "machine.key")
	if data, err := os.ReadFile(keyPath); err == nil && len(data) >= 32 {
		return data[:32]
	}
	// Legacy fallback: the key used to be stored under a CWD-relative "data" dir.
	// If found there, migrate it to the canonical location so it survives.
	if legacyPath := filepath.Join("data", "machine.key"); legacyPath != keyPath {
		if data, err := os.ReadFile(legacyPath); err == nil && len(data) >= 32 {
			if err := os.MkdirAll(keyDir, 0700); err == nil {
				_ = os.WriteFile(keyPath, data[:32], 0600)
			}
			return data[:32]
		}
	}

	// 2. Generate a cryptographically random key and persist it with strict permissions.
	// Predictable machine IDs (/etc/machine-id, Registry MachineGuid, IOPlatformUUID)
	// are intentionally not used as key material — they are not secret.
	randomKey := make([]byte, 32)
	if _, err := rand.Read(randomKey); err != nil {
		logx.Printf("provider: crypto/rand failed: %v", err)
		return randomKey
	}
	if err := os.MkdirAll(keyDir, 0700); err != nil {
		logx.Printf("provider: cannot create key dir %s: %v", keyDir, err)
		return randomKey
	}
	if err := os.WriteFile(keyPath, randomKey, 0600); err != nil {
		logx.Printf("provider: cannot persist machine key: %v", err)
		return randomKey
	}
	// On Windows, restrict the file to the current user via icacls.
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("icacls", keyPath, "/inheritance:r",
			"/grant:r", os.Getenv("USERNAME")+":F").CombinedOutput(); err != nil {
			logx.Printf("provider: icacls failed for machine key: %v — %s", err, out)
		}
	}
	return randomKey
}

// DefaultMachineKey exposes defaultMachineKey to other packages that need
// to encrypt secrets with the same machine-bound key providers.json already
// uses (e.g. internal/tts's own ConfigManager for TTS provider API keys) —
// without this, a second package deriving its own "default" key would
// either duplicate the machine.key read/generate/persist logic verbatim or,
// worse, silently mint a second key file and make two independent claims
// about what "the machine key" is.
func DefaultMachineKey() []byte {
	return defaultMachineKey()
}

// SetMasterKey allows setting a custom master key from outside.
func (cm *ConfigManager) SetMasterKey(key []byte) {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	k := make([]byte, 32)
	copy(k, key)
	cm.masterKey = k
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"memo/internal/cliproxy"
	"memo/internal/config"
	"memo/internal/llama"
	"memo/internal/provider"
	"memo/internal/signin"
	"memo/internal/webserver"
)

// SetupChoice is what a person answered in the setup of an operating system that
// brings Memo: how Memo should think. It arrives before Memo's first start.
type SetupChoice struct {
	Mode     string `json:"mode"`     // free, key, subscription, local, agents or later
	Provider string `json:"provider"` // key: which vendor; "" = told by the key
	APIKey   string `json:"api_key"`
	Model    string `json:"model"`    // key: a model of the vendor; local: an id in the catalogue; "" = Memo picks one
	Service  string `json:"service"`  // subscription: which one, an id in the catalogue
	Language string `json:"language"` // tr or en; "" = that of the system
	// Agents of other makers to have beside Memo, whatever the mode.
	Agents []string `json:"agents"`
	// State is what `setup login` left when the person signed in while installing.
	State *signin.State `json:"state"`
}

// SetupResult is the answer to SetUp and CheckSetup. It never holds the key.
type SetupResult struct {
	OK         bool          `json:"ok"`
	Configured bool          `json:"configured"`
	Mode       string        `json:"mode,omitempty"`
	Provider   string        `json:"provider,omitempty"`
	Model      string        `json:"model,omitempty"`
	KeyChecked bool          `json:"key_checked"`
	Pending    string        `json:"pending,omitempty"` // "sign_in": after the first login
	Problem    *SetupProblem `json:"problem,omitempty"`
}

// SetupProblem is a stable code and a sentence for the person in both languages.
// With OK the choice was saved all the same.
type SetupProblem struct {
	Code string `json:"code"`
	TR   string `json:"tr"`
	EN   string `json:"en"`
}

func (p *SetupProblem) Error() string { return p.Code + ": " + p.EN }

// SetupCatalogue is the part of the system's setup.json that Memo needs: the file
// that also gives the setup its choices and their descriptions.
type SetupCatalogue struct {
	Free struct {
		Provider      provider.ProviderType `json:"provider"`
		Name          string                `json:"name"`
		Model         string                `json:"model"`
		ContextTokens int                   `json:"context_tokens"`
	} `json:"free"`
	Providers []struct {
		ID          provider.ProviderType `json:"id"`
		Name        string                `json:"name"`
		KeyPrefixes []string              `json:"key_prefixes"`
		Model       string                `json:"model"` // to start with, while the vendor has it
	} `json:"providers"`
	Models   []SetupModel `json:"models"`
	Services []struct {
		ID    string `json:"id"`
		Agent string `json:"agent"` // the maker's own program, where the subscription works in no other
		// DuringInstall: the service can be signed in to with a second device.
		DuringInstall bool `json:"during_install"`
	} `json:"services"`
	Agents []SetupAgent `json:"agents"`
}

// SetupAgent is an agent of another maker that the person can have fetched.
type SetupAgent struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Source string `json:"source"` // the maker's own installer
	// Command starts it in a terminal.
	Command string `json:"command"`
}

// SetupModel is a model that can run on this computer.
type SetupModel struct {
	ID       string `json:"id"`
	Repo     string `json:"repo"`
	File     string `json:"file"`
	Bytes    int64  `json:"bytes"`
	MemoryMB int    `json:"memory_mb"` // the smallest computer it is meant for
	// GraphicsMB is the memory of the graphics card that makes it quick enough. On a
	// computer without one it is there to be chosen, but not chosen by itself.
	GraphicsMB int `json:"graphics_mb"`
}

// LoadSetupCatalogue reads the catalogue.
func LoadSetupCatalogue(path string) (SetupCatalogue, error) {
	var c SetupCatalogue
	raw, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(raw, &c)
	}
	return c, err
}

// firstSetup is one run: what will be saved, once everything is known.
type firstSetup struct {
	res      SetupResult
	provider *provider.ProviderConfig
	model    *chosenModel
	service  *chosenService
	signedIn *signin.State
	agents   []string
}

// CheckSetup tries a choice without saving anything.
func CheckSetup(ctx context.Context, c SetupCatalogue, choice SetupChoice) SetupResult {
	return prepareSetup(ctx, c, choice).res
}

// SetUp saves a choice the way Memo itself would. It only runs before Memo does:
// a running Memo keeps its own copy of the settings and would write them back.
func SetUp(ctx context.Context, c SetupCatalogue, choice SetupChoice) SetupResult {
	s := prepareSetup(ctx, c, choice)
	if !s.res.OK {
		return s.res
	}
	err := s.saveAgents()
	if err == nil && s.res.Mode != "later" {
		err = s.save(setupLanguage(choice.Language))
	}
	if err != nil {
		return SetupResult{Mode: s.res.Mode, Problem: &SetupProblem{Code: "not_saved",
			TR: "Ayarlar kaydedilemedi: " + err.Error(), EN: "The settings could not be saved: " + err.Error()}}
	}
	return s.res
}

func prepareSetup(ctx context.Context, c SetupCatalogue, choice SetupChoice) firstSetup {
	s := firstSetup{res: SetupResult{OK: true, Mode: choice.Mode}}
	err := s.prepareAgents(c, choice.Agents)
	switch {
	case err != nil:
	case choice.Mode == "later":
		return s
	case choice.Mode == "free":
		s.provider = &provider.ProviderConfig{Type: c.Free.Provider, Name: c.Free.Name, Model: c.Free.Model, ContextTokens: c.Free.ContextTokens}
		err = s.provider.Validate()
	case choice.Mode == "key":
		err = s.prepareKey(ctx, c, choice)
	case choice.Mode == "subscription":
		err = s.prepareSubscription(c, choice.Service, choice.State)
	case choice.Mode == "agents":
		if len(s.agents) == 0 {
			err = &SetupProblem{"agent_missing", "Memo'yu kullanacak aracı seç.", "Choose the agent that will use Memo."}
		}
	case choice.Mode == "local":
		err = s.prepareLocal(c, choice.Model)
	default:
		err = &SetupProblem{"unknown_mode", "Bu seçenek tanınmadı.", "This choice is not known."}
	}
	if err != nil {
		s.res.OK = false
		if !errors.As(err, &s.res.Problem) {
			s.res.Problem = &SetupProblem{"broken", "Memo'nun kurulum dosyası eksik.", "Memo's setup file is incomplete."}
		}
		return s
	}
	s.res.Configured = s.res.Mode != "agents" // Memo itself answers nothing then
	if s.provider != nil {
		s.res.Provider, s.res.Model = string(s.provider.Type), s.provider.Model
	}
	return s
}

var tryProviderKey = webserver.TryProviderKey // a test seam

func (s *firstSetup) prepareKey(ctx context.Context, c SetupCatalogue, choice SetupChoice) error {
	key := strings.TrimSpace(choice.APIKey)
	if key == "" {
		return &SetupProblem{"key_missing", "Bir API anahtarı gerekiyor.", "An API key is needed."}
	}
	cfg := provider.ProviderConfig{APIKey: key, Model: strings.TrimSpace(choice.Model)}
	start := ""
	for _, p := range c.Providers {
		byKey := false
		for _, prefix := range p.KeyPrefixes {
			byKey = byKey || strings.HasPrefix(key, prefix)
		}
		if string(p.ID) == choice.Provider || choice.Provider == "" && byKey {
			cfg.Type, cfg.Name, start = p.ID, p.Name, p.Model
			break
		}
	}
	if cfg.Type == "" {
		return &SetupProblem{"unknown_provider", "Bu anahtarın hangi sağlayıcıya ait olduğu anlaşılamadı. Sağlayıcıyı seç.",
			"It is not clear which provider this key belongs to. Choose the provider."}
	}
	models, checked, err := tryProviderKey(ctx, cfg)
	switch {
	case err != nil:
		s.res.Problem = keyProblem(err)
		if s.res.Problem.Code == "key" {
			return s.res.Problem // saving it would only move the disappointment to the first question
		}
	case cfg.Model == "" && !slices.Contains(provider.ChatModels(cfg.Type, models), start):
		cfg.Model = provider.ModelToStartWith(cfg.Type, models)
	}
	if cfg.Model == "" {
		cfg.Model = start
	}
	s.res.KeyChecked, s.provider = checked, &cfg
	return cfg.Validate()
}

// keyProblem says in both languages what a vendor answered.
func keyProblem(err error) *SetupProblem {
	words := App{cfg: &config.AppConfig{}}
	words.cfg.Identity.UILanguage = "tr"
	code, tr := words.ProviderProblem(err.Error())
	words.cfg.Identity.UILanguage = "en"
	_, en := words.ProviderProblem(err.Error())
	return &SetupProblem{Code: code, TR: tr, EN: en}
}

var (
	computerMemoryMB   = llama.SystemRAMMb // test seams
	computerGraphicsMB = func() int { return llama.DetectGPU().VRAM }
)

// graphicsCardMB is the least memory of a graphics card that carries a model. Less
// is the slice of main memory that the graphics of a processor reserve.
const graphicsCardMB = 2048

// modelForThisComputer is the largest model that this computer's memory carries and
// that answers in good time, "" when there is none. A computer that does not tell
// its memory gets the smallest.
func (c SetupCatalogue) modelForThisComputer() string {
	memory := computerMemoryMB()
	graphics := sync.OnceValue(computerGraphicsMB)
	best := SetupModel{}
	for _, m := range c.Models {
		if m.GraphicsMB > 0 && graphics() < m.GraphicsMB {
			continue
		}
		switch {
		case memory <= 0 && (best.ID == "" || m.Bytes < best.Bytes), m.MemoryMB <= memory && m.Bytes > best.Bytes:
			best = m
		}
	}
	return best.ID
}

func (s *firstSetup) prepareLocal(c SetupCatalogue, id string) error {
	if id == "" {
		if id = c.modelForThisComputer(); id == "" {
			return &SetupProblem{"too_small", "Bu bilgisayarın belleği, burada çalışacak bir modele yetmiyor.",
				"This computer does not have enough memory to run a model itself."}
		}
	}
	for _, m := range c.Models {
		if m.ID == id && m.Repo != "" && m.File != "" {
			s.model = &chosenModel{Repo: m.Repo, File: m.File, Bytes: m.Bytes}
			s.res.Provider, s.res.Model = "local", m.ID
			return nil
		}
	}
	return &SetupProblem{"unknown_model", "Bu model listede yok.", "This model is not in the list."}
}

func (s *firstSetup) save(language string) error {
	if err := os.MkdirAll(config.DataDir(), 0o700); err != nil {
		return err
	}
	cfg, err := config.Load(config.ConfigFilePath())
	if err != nil {
		return err
	}
	if s.provider != nil {
		s.provider.Enabled = true
		if err := provider.NewConfigManager(config.DataPath("providers.json"), nil).Set(*s.provider); err != nil {
			return err
		}
		cfg.ActiveProvider = s.provider.Name
	}
	if s.res.Mode == "free" {
		// Whoever runs a free model may keep what it is sent, so the daily pass over
		// everything Memo has learned about the person does not go there by itself.
		cfg.Memory.DreamEnabled = false
	}
	if s.service != nil {
		if err := s.service.save(); err != nil {
			return err
		}
		if s.signedIn != nil {
			if err := cliproxy.New(config.DataPath("cliproxy")).AddCredential(s.signedIn.File, s.signedIn.Credential); err != nil {
				return err
			}
		}
		cfg.ActiveProvider = ""
	}
	if s.res.Mode == "agents" {
		cfg.ActiveProvider, cfg.MCP.Enabled = "", true
		if err := noteAgentsOnly(); err != nil {
			return err
		}
	}
	if s.model != nil {
		if err := s.model.save(); err != nil {
			return err
		}
		cfg.ActiveProvider = ""
		if computerGraphicsMB() < graphicsCardMB {
			// A processor alone writes ten words or so a second. A model that thinks
			// first would leave the person waiting for a minute or more; the chat has a
			// menu to turn it on.
			cfg.Llama.EffortLevel = "none"
		}
	}
	if language != "" {
		cfg.Identity.UILanguage = language
	}
	cfg.Onboarding.Completed = true // nothing left to ask: no setup in the window
	return config.Save(cfg)
}

// SystemLanguage is tr or en, "" when the system does not say.
func SystemLanguage() string { return setupLanguage("") }

// setupLanguage is the language Memo starts in: the one asked for, or the
// system's.
func setupLanguage(asked string) string {
	candidates := []string{asked, os.Getenv("LC_ALL"), os.Getenv("LC_MESSAGES"), os.Getenv("LANG")}
	if raw, err := os.ReadFile("/etc/locale.conf"); err == nil {
		for line := range strings.Lines(string(raw)) {
			if value, ok := strings.CutPrefix(strings.TrimSpace(line), "LANG="); ok {
				candidates = append(candidates, strings.Trim(value, `"`))
			}
		}
	}
	for _, c := range candidates {
		switch lang, _, _ := strings.Cut(strings.ToLower(c), "_"); {
		case lang == "" || lang == "c" || strings.HasPrefix(lang, "c.") || lang == "posix":
		case lang == "tr" || strings.HasPrefix(lang, "tr."):
			return "tr"
		default:
			return "en"
		}
	}
	return ""
}

// SetupStatus says whether Memo has what it needs to answer, whoever set it up. It
// reads only: before the first start there is nothing, and that stays so.
func SetupStatus(c SetupCatalogue) SetupResult {
	res := SetupResult{OK: true}
	if _, err := os.Stat(config.ConfigFilePath()); err != nil {
		return res
	}
	cfg, err := config.Load(config.ConfigFilePath())
	if err != nil {
		return SetupResult{Problem: &SetupProblem{"unreadable", "Memo'nun ayarları okunamadı.", "Memo's settings could not be read."}}
	}
	var enabled []provider.ProviderConfig
	if _, err := os.Stat(config.DataPath("providers.json")); err == nil {
		enabled = provider.NewConfigManager(config.DataPath("providers.json"), nil).GetEnabled()
	}
	res.Configured = true
	for _, p := range enabled {
		if p.Name == cfg.ActiveProvider {
			return res.with(c, p)
		}
	}
	file := cfg.Llama.LastModelPath
	if m, ok := readChosenModel(); ok {
		file = m.File
	} else if !isRegularFile(file) {
		file = ""
	}
	switch {
	case file != "":
		res.Mode, res.Provider, res.Model = "local", "local", c.modelID(file)
	case len(enabled) > 0:
		return res.with(c, enabled[0])
	default:
		if chosen, ok := readChosenService(); ok {
			if !hasCredential(chosen.Service) {
				res.Pending = pendingSignIn
			}
			return res.subscription(chosen.Service)
		}
		if isRegularFile(agentsOnlyFile()) {
			res.Mode = "agents"
		}
		res.Configured = false
	}
	return res
}

// with fills in the provider that answers.
func (r SetupResult) with(c SetupCatalogue, p provider.ProviderConfig) SetupResult {
	r.Mode, r.Provider, r.Model = "key", string(p.Type), p.Model
	if service := serviceOf(p); service != "" {
		return r.subscription(service)
	}
	if p.Type == c.Free.Provider && p.Model == c.Free.Model && p.APIKey == "" {
		r.Mode = "free"
	}
	return r
}

// modelID is the name of a model file in the catalogue, or the file's own.
func (c SetupCatalogue) modelID(file string) string {
	for _, m := range c.Models {
		if filepath.Base(m.File) == filepath.Base(file) {
			return m.ID
		}
	}
	return filepath.Base(file)
}

// SetupFilePath is where the system puts the catalogue: beside the program.
func SetupFilePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("setup: %w", err)
	}
	return filepath.Join(filepath.Dir(exe), "setup.json"), nil
}

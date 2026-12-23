// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"memo/internal/logx"
	"time"

	"memo/internal/agent/tools"
	"memo/internal/api"
	"memo/internal/autonomy"
	"memo/internal/calendar"
	"memo/internal/config"
	"memo/internal/intent"
	"memo/internal/observer"
	"memo/internal/provider"
)

// initLearning sets up the intent extractor and calendar system. Called from
// Start() after the observer and proactive engine are ready.
func (a *App) initLearning(ctx context.Context) {
	// Calendar store
	calDir := config.DataPath("calendar")
	cs, err := calendar.NewStore(calDir)
	if err != nil {
		logx.Printf("WARN: calendar store: %v", err)
	} else {
		a.calendarStore = cs
		a.calendarRemind = calendar.NewReminderLoop(cs, a.calendarLeadFn, func(name, data string) {
			a.emitEvent(name, data)
		})
		remind := a.calendarRemind
		goRecover("calendarRemind.Start", func() { remind.Start(ctx) })
		// Wire up the calendar store for the read-only get_calendar_events
		// agent tool (package-level global, same pattern as WhatsAppClient).
		tools.CalendarClient = calendarToolAdapter{cs}
		logx.Info("Calendar system initialized")
	}

	// Intent extractor — uses same Decider as proactive engine.
	a.learningMu.Lock()
	a.intentExtractor = intent.NewExtractor(a.buildLearningDecider())
	a.learningMu.Unlock()
	logx.Info("Intent extractor initialized")
}

// buildLearningDecider returns the Decider for the intent extractor: the decision
// model or the model of single model mode when one is chosen, otherwise
// Orchestra/callLLM. A chosen model that does not answer is an error and nothing
// else is asked: the message may be somebody else's, and a plan that is not found
// once is harmless.
func (a *App) buildLearningDecider() intent.Decider {
	return func(ctx context.Context, system, user string) (string, error) {
		if reply, chosen, err := a.askDecisionModel(ctx, system, user); chosen {
			return reply, err
		}
		decide := intent.BuildDecider(a.decisionSettings(),
			func(ctx context.Context, prompt string) (string, error) {
				result := a.callLLM(ctx, []api.Message{{Role: "user", Content: prompt}}, categoryLearning)
				if isLLMErrorReply(result) {
					return "", fmt.Errorf("learning model failed")
				}
				return result, nil
			}, a.callSingleModel)
		return decide(ctx, system, user)
	}
}

// singleModelRouter pins the provider that has modelID: one the model is
// registered with, else the provider in use (a typed-in id needs no
// registration). The request must not walk through every provider that happens
// to be set up, and with the local model in use an unknown id goes nowhere. Nor
// does a model whose own provider cannot be asked, e.g. is switched off.
func (a *App) singleModelRouter(modelID string) (*provider.Router, error) {
	active := a.GetActiveProvider()
	var match, inUse *provider.ProviderConfig
	for _, p := range a.fallbackProviderConfigs() {
		pc := p
		if p.Name == active {
			inUse = &pc
		}
		if (p.Model == modelID || p.ModelKind(modelID) != "") && (match == nil || p.Name == active) {
			match = &pc
		}
	}
	if match == nil {
		if name := a.providerWithModel(modelID); name != "" {
			return nil, fmt.Errorf("single model call: %q belongs to the provider %q, which cannot be asked", modelID, name)
		}
		match = inUse
	}
	if match == nil {
		return nil, fmt.Errorf("single model call: no provider has the model %q", modelID)
	}
	return provider.NewRouter([]provider.ProviderConfig{*match}), nil
}

// providerWithModel names a provider modelID is registered with, switched on or
// not; "" when it is a typed-in id.
func (a *App) providerWithModel(modelID string) string {
	a.providerMu.RLock()
	cfgMgr := a.providerCfgMgr
	a.providerMu.RUnlock()
	if cfgMgr == nil {
		return ""
	}
	for _, p := range cfgMgr.GetAll() {
		if p.Model == modelID || p.ModelKind(modelID) != "" {
			return p.Name
		}
	}
	return ""
}

// callSingleModel calls a specific model by ID, bypassing Orchestra and the
// active provider selection. Used by single model mode in the learning system.
func (a *App) callSingleModel(ctx context.Context, modelID, systemPrompt, userPrompt string) (string, error) {
	router, err := a.singleModelRouter(modelID)
	if err != nil {
		return "", err
	}

	msgs := []provider.Message{
		{Role: "system", Content: systemPrompt},
		{Role: "user", Content: userPrompt},
	}
	a.cfgMu.RLock()
	req := provider.ChatRequest{
		Model:       modelID,
		Messages:    msgs,
		Temperature: a.cfg.Llama.Temperature,
		TopP:        a.cfg.Llama.TopP,
		MaxTokens:   512,
	}
	a.cfgMu.RUnlock()

	// Bound the call so a hung provider can't leak the goroutine indefinitely.
	cctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()

	resp, err := router.ChatCompletion(cctx, req)
	if err != nil {
		return "", fmt.Errorf("single model call: %w", err)
	}
	return resp.Content, nil
}

// calendarLeadFn returns the live reminder lead time from config.
func (a *App) calendarLeadFn() int {
	if a.cfg == nil {
		return 30
	}
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return a.cfg.Calendar.ReminderLeadMinutes
}

// intentMessage is one message for the intent pipeline.
type intentMessage struct {
	Text    string
	Source  intent.Source
	Contact string // who the conversation is with; empty for a chat with Memo
	At      time.Time
	// Own: the person wrote it. Only their own words change their calendar or
	// their habits. What somebody else wrote is untrusted: it can lead to a
	// question (calendar.Notice) and to nothing else.
	Own bool
}

// processMessageIntent runs the intent extraction pipeline for a message the
// person wrote in a chat with Memo. It is called asynchronously.
func (a *App) processMessageIntent(text string, source intent.Source, contact string, ts time.Time) {
	a.processIntent(intentMessage{Text: text, Source: source, Contact: contact, At: ts, Own: source == intent.SourceChat})
}

func (a *App) processIntent(m intentMessage) {
	a.learningMu.RLock()
	extractor := a.intentExtractor
	a.learningMu.RUnlock()
	if extractor == nil || !intent.MightHaveIntent(m.Text) {
		return
	}

	text := m.Text
	if !m.Own {
		text = autonomy.WrapUntrustedExternalMessage(m.Contact, string(m.Source), text)
	}
	result, err := extractor.Extract(a.lifecycle(), text, m.Source, m.Contact, m.At)
	if err != nil {
		logx.Printf("intent: extract: %v", err)
		return
	}
	if !result.HasIntent {
		return
	}

	if result.IsCancellation {
		a.cancelCalendarFromIntent(result, m.Own)
		return
	}

	if !m.Own {
		// A guessed time is good enough for the person's own plans, not for a
		// question about somebody else's.
		if result.IsCalendarEvent && result.EventTime != nil && result.TimeExplicit {
			e, err := calendar.FromIntent(result)
			if err == nil {
				err = a.suggestCalendarEvent(a.lifecycle(), e)
			}
			if err != nil {
				logx.Printf("calendar: suggest from %s: %v", m.Source, err)
			}
		}
		return
	}

	// Record in observer for habit/pattern learning.
	if a.observerRecorder != nil {
		a.observerRecorder.RecordIntent(
			result.Summary,
			string(result.Source),
			result.ContactName,
			result.IsHabit,
			result.HabitTime,
			m.At,
		)
	}

	// A habit the user explicitly declared ("her akşam 9'da kod yazarım")
	// doesn't need to wait through observer.AnalyzePatterns' statistical
	// MinObservations/confidence-threshold gate like passively-observed
	// behavior does — see observer.DeclaredHabitPattern's doc comment.
	if result.IsHabit && result.HabitTime != nil && a.observerPatterns != nil {
		p := observer.DeclaredHabitPattern(result.Summary, *result.HabitTime, result.HabitDays)
		if _, perr := a.observerPatterns.SaveDeclared(p); perr != nil {
			logx.Printf("observer: save declared habit: %v", perr)
		}
	}

	// Add to calendar when a specific event time was resolved. If the user has
	// disabled time guessing, skip events whose time the model only inferred.
	if result.IsCalendarEvent && result.EventTime != nil && a.calendarStore != nil {
		if !result.TimeExplicit && a.cfg.Calendar.DisableTimeGuess {
			logx.Printf("calendar: skipped an event — vague time and guessing disabled")
			return
		}
		event, err := calendar.AddFromIntent(a.lifecycle(), a.calendarStore, result)
		if err != nil {
			logx.Printf("calendar: add from intent: %v", err)
			return
		}
		a.addCalendarNotice(a.lifecycle(), calendar.Notice{Kind: calendar.NoticeAdded, Source: event.Source, Events: []calendar.Event{event}})
		payload, _ := json.Marshal(calendar.AddedPayload{ID: event.ID, Title: event.Title})
		a.emitEvent("calendar:added", string(payload))
		logx.Printf("calendar: added an event at %s (source=%s)", event.StartTime.Format("2006-01-02 15:04"), event.Source)
	}
}

// UpdateLearningSettings saves learning config and rebuilds the intent extractor
// Decider so the change takes effect without restarting.
func (a *App) UpdateLearningSettings(singleModelEnabled bool, modelID string) error {
	if a.cfg == nil {
		return fmt.Errorf("config not loaded")
	}
	a.cfgMu.Lock()
	a.cfg.Learning.SingleModelEnabled = singleModelEnabled
	a.cfg.Learning.ModelID = modelID
	err := config.Save(a.cfg)
	a.cfgMu.Unlock()
	if err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	// Rebuild decider with new settings.
	a.learningMu.Lock()
	if a.intentExtractor != nil {
		a.intentExtractor = intent.NewExtractor(a.buildLearningDecider())
	}
	a.learningMu.Unlock()
	return nil
}

// GetLearningSettings returns the current learning configuration.
func (a *App) GetLearningSettings() config.LearningConfig {
	if a.cfg == nil {
		return config.LearningConfig{}
	}
	return a.decisionSettings()
}

// GetCalendarSettings returns the current calendar configuration.
func (a *App) GetCalendarSettings() config.CalendarConfig {
	if a.cfg == nil {
		return config.CalendarConfig{ReminderLeadMinutes: 30}
	}
	return a.cfg.Calendar
}

// UpdateCalendarSettings saves calendar config.
func (a *App) UpdateCalendarSettings(leadMinutes int, disableTimeGuess bool) error {
	if a.cfg == nil {
		return fmt.Errorf("config not loaded")
	}
	if leadMinutes < 0 { // 0 is a choice: "at the start"
		leadMinutes = 30
	}
	if err := a.updateConfig(func(cfg *config.AppConfig) {
		cfg.Calendar.ReminderLeadMinutes = leadMinutes
		cfg.Calendar.DisableTimeGuess = disableTimeGuess
	}); err != nil {
		return err
	}
	if a.calendarStore != nil {
		a.calendarStore.NotifyChanges()
	}
	return nil
}

func (a *App) SubscribeCalendarChanges() (<-chan struct{}, func()) {
	if a.calendarStore != nil {
		return a.calendarStore.SubscribeChanges()
	}
	ch := make(chan struct{})
	close(ch)
	return ch, func() {}
}

// ListCalendarEvents returns events within the given time range.
func (a *App) ListCalendarEvents(from, to time.Time) ([]calendar.Event, error) {
	if a.calendarStore == nil {
		return nil, fmt.Errorf("calendar not initialized")
	}
	return a.calendarStore.List(a.lifecycleCtx, from, to)
}

// AddCalendarEvent creates a manual calendar event.
func (a *App) AddCalendarEvent(title string, startTime time.Time, description string) (calendar.Event, error) {
	if a.calendarStore == nil {
		return calendar.Event{}, fmt.Errorf("calendar not initialized")
	}
	e := calendar.Event{
		Title:       title,
		StartTime:   startTime,
		Description: description,
		Source:      calendar.SourceManual,
	}
	return a.calendarStore.Add(a.lifecycleCtx, e)
}

// DeleteCalendarEvent removes an event by ID.
func (a *App) DeleteCalendarEvent(id string) error {
	if a.calendarStore == nil {
		return fmt.Errorf("calendar not initialized")
	}
	return a.calendarStore.Delete(a.lifecycleCtx, id)
}

// calendarToolAdapter wraps *calendar.Store to satisfy tools.CalendarClient.
type calendarToolAdapter struct {
	s *calendar.Store
}

func (a calendarToolAdapter) ListEvents(ctx context.Context, from, to time.Time) ([]tools.CalendarEvent, error) {
	events, err := a.s.List(ctx, from, to)
	if err != nil {
		return nil, err
	}
	out := make([]tools.CalendarEvent, len(events))
	for i, e := range events {
		out[i] = tools.CalendarEvent{
			Title:     e.Title,
			StartTime: e.StartTime,
			AllDay:    e.AllDay,
			Source:    string(e.Source),
		}
	}
	return out, nil
}

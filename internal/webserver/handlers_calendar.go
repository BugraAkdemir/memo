// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"memo/internal/calendar"
	"memo/internal/config"
)

// Read-only, permission-gated notifications for mobile alarm reconciliation.
func (s *Server) handleCalendarChanges(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	bridge, ok := s.bridge.(interface {
		SubscribeCalendarChanges() (<-chan struct{}, func())
	})
	if !ok {
		http.Error(w, "calendar changes unavailable", http.StatusNotImplemented)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	ch, unsubscribe := bridge.SubscribeCalendarChanges()
	defer unsubscribe()
	flusher.Flush()
	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case _, ok := <-ch:
			if !ok {
				return
			}
			if _, err := fmt.Fprint(w, "data: {\"changed\":true}\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// CalendarBridge is the subset of App methods required by calendar handlers.
type CalendarBridge interface {
	ListCalendarEvents(from, to time.Time) ([]calendar.Event, error)
	AddCalendarEvent(title string, startTime time.Time, description string) (calendar.Event, error)
	DeleteCalendarEvent(id string) error
	GetCalendarSettings() config.CalendarConfig
	UpdateCalendarSettings(leadMinutes int, disableTimeGuess bool) error
	GetLearningSettings() config.LearningConfig
	UpdateLearningSettings(singleModelEnabled bool, modelID string) error
}

// handleCalendarEvents handles GET /api/calendar/events and POST /api/calendar/events.
func (s *Server) handleCalendarEvents(w http.ResponseWriter, r *http.Request) {
	bridge, ok := s.bridge.(CalendarBridge)
	if !ok {
		http.Error(w, "calendar not available", http.StatusNotImplemented)
		return
	}

	switch r.Method {
	case http.MethodGet:
		fromStr := r.URL.Query().Get("from")
		toStr := r.URL.Query().Get("to")

		from := startOfLocalDay(time.Now())
		to := from.AddDate(0, 0, 30)

		if fromStr != "" {
			if t, err := time.Parse(time.RFC3339, fromStr); err == nil {
				from = t
			}
		}
		if toStr != "" {
			if t, err := time.Parse(time.RFC3339, toStr); err == nil {
				to = t
			}
		}

		events, err := bridge.ListCalendarEvents(from, to)
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if events == nil {
			events = []calendar.Event{}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(events)

	case http.MethodPost:
		var body struct {
			Title       string `json:"title"`
			StartTime   string `json:"start_time"`
			Description string `json:"description"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			jsonError(w, "invalid request body", http.StatusBadRequest)
			return
		}
		body.Title = strings.TrimSpace(body.Title)
		if body.Title == "" {
			// Whitespace-only used to pass and create an event with an
			// invisible title (found live).
			jsonError(w, "title is required", http.StatusBadRequest)
			return
		}
		startTime, err := time.Parse(time.RFC3339, body.StartTime)
		if err != nil {
			jsonError(w, "invalid start_time: use RFC3339", http.StatusBadRequest)
			return
		}
		event, err := bridge.AddCalendarEvent(body.Title, startTime, body.Description)
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(event)

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleCalendarEvent handles DELETE /api/calendar/events/{id}.
func (s *Server) handleCalendarEvent(w http.ResponseWriter, r *http.Request) {
	bridge, ok := s.bridge.(CalendarBridge)
	if !ok {
		http.Error(w, "calendar not available", http.StatusNotImplemented)
		return
	}

	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	id := strings.TrimPrefix(r.URL.Path, "/api/calendar/events/")
	if id == "" {
		jsonError(w, "event id required", http.StatusBadRequest)
		return
	}

	if err := bridge.DeleteCalendarEvent(id); err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleCalendarSettings handles GET/PUT /api/calendar/settings.
func (s *Server) handleCalendarSettings(w http.ResponseWriter, r *http.Request) {
	bridge, ok := s.bridge.(CalendarBridge)
	if !ok {
		http.Error(w, "calendar not available", http.StatusNotImplemented)
		return
	}

	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(bridge.GetCalendarSettings())

	case http.MethodPut:
		var body struct {
			// Pointers: 0 minutes is a choice, a field left out is not.
			ReminderLeadMinutes *int  `json:"reminder_lead_minutes"`
			DisableTimeGuess    *bool `json:"disable_time_guess"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			jsonError(w, "invalid request body", http.StatusBadRequest)
			return
		}
		settings := bridge.GetCalendarSettings()
		if body.ReminderLeadMinutes != nil {
			settings.ReminderLeadMinutes = *body.ReminderLeadMinutes
		}
		if body.DisableTimeGuess != nil {
			settings.DisableTimeGuess = *body.DisableTimeGuess
		}
		if err := bridge.UpdateCalendarSettings(settings.ReminderLeadMinutes, settings.DisableTimeGuess); err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(bridge.GetCalendarSettings())

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleLearningSettings handles GET/PUT /api/learning/settings.
func (s *Server) handleLearningSettings(w http.ResponseWriter, r *http.Request) {
	bridge, ok := s.bridge.(CalendarBridge)
	if !ok {
		http.Error(w, "learning not available", http.StatusNotImplemented)
		return
	}

	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(bridge.GetLearningSettings())

	case http.MethodPut:
		var body struct {
			VerificationEnabled   *bool  `json:"verification_enabled"`
			VerificationThreshold *int   `json:"verification_threshold"`
			VerificationMaxRisk   *int   `json:"verification_max_risk"`
			DecisionEnabled       *bool  `json:"decision_enabled"`
			DecisionProvider      string `json:"decision_provider"`
			DecisionModel         string `json:"decision_model"`
			SingleModelEnabled    bool   `json:"single_model_enabled"`
			ModelID               string `json:"model_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			jsonError(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if body.VerificationEnabled != nil || body.VerificationThreshold != nil || body.VerificationMaxRisk != nil {
			reviewBridge, ok := s.bridge.(interface {
				UpdateDecisionReviewSettings(bool, string, string, bool, int, int) error
			})
			if !ok {
				jsonError(w, "verification settings unavailable", http.StatusNotImplemented)
				return
			}
			cfg := bridge.GetLearningSettings()
			if body.DecisionEnabled != nil {
				cfg.DecisionEnabled = *body.DecisionEnabled
				cfg.DecisionProvider = body.DecisionProvider
				cfg.DecisionModel = body.DecisionModel
			}
			if body.VerificationEnabled != nil {
				cfg.VerificationEnabled = *body.VerificationEnabled
			}
			if body.VerificationThreshold != nil {
				cfg.VerificationThreshold = *body.VerificationThreshold
			}
			if body.VerificationMaxRisk != nil {
				cfg.VerificationMaxRisk = *body.VerificationMaxRisk
			}
			if err := reviewBridge.UpdateDecisionReviewSettings(cfg.DecisionEnabled, cfg.DecisionProvider, cfg.DecisionModel, cfg.VerificationEnabled, cfg.VerificationThreshold, cfg.VerificationMaxRisk); err != nil {
				jsonError(w, err.Error(), http.StatusBadRequest)
				return
			}
		} else if body.DecisionEnabled != nil {
			decisions, ok := s.bridge.(interface {
				UpdateDecisionSettings(bool, string, string) error
			})
			if !ok {
				jsonError(w, "decision settings unavailable", http.StatusNotImplemented)
				return
			}
			if err := decisions.UpdateDecisionSettings(*body.DecisionEnabled, body.DecisionProvider, body.DecisionModel); err != nil {
				jsonError(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if err := bridge.UpdateLearningSettings(body.SingleModelEnabled, body.ModelID); err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(bridge.GetLearningSettings())

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func jsonError(w http.ResponseWriter, msg string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// startOfLocalDay is midnight of t's day in t's own location. The default
// listing window used time.Now().Truncate(24*time.Hour), which truncates to
// midnight *UTC* — in Turkey (UTC+3) that is 03:00 local, so after 03:00 a
// client relying on the default window lost that day's 00:00–03:00 events.
func startOfLocalDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

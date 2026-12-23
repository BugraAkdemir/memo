// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"memo/internal/routine"
)

// RoutineBridge is the subset of App methods required by routine handlers,
// mirroring CalendarBridge's independent-interface pattern in
// handlers_calendar.go.
type RoutineBridge interface {
	ListRoutines() []routine.Routine
	GetRoutine(id string) (*routine.Routine, error)
	ParseRoutineText(ctx context.Context, text string) (routine.Draft, error)
	CreateRoutineFromDraft(originalText string, d routine.Draft, whatsAppTargetJID string, autoApproveTools bool, language string, utcOffsetMinutes *int) (*routine.Routine, error)
	UpdateRoutine(r routine.Routine) (*routine.Routine, error)
	DeleteRoutine(id string) error
	SyncRoutineUTCOffsets(minutes int) (int, error)
}

// RoutineRunBridge is what the app shows and does about routines beyond keeping
// them. *app.App implements it (asserted there).
type RoutineRunBridge interface {
	RoutineChannels() routine.Channels
	RunRoutineNow(id string) error
	RoutineRunning(id string) bool
	RoutineNoticeSeen(id string) error
}

// routineView is a routine with what a client cannot work out from it.
type routineView struct {
	routine.Routine
	NextRun time.Time `json:"next_run,omitzero"`
	Running bool      `json:"running"`
}

func (s *Server) routineView(r routine.Routine) routineView {
	v := routineView{Routine: r, NextRun: r.NextRun(time.Now())}
	if runs, ok := s.bridge.(RoutineRunBridge); ok {
		v.Running = runs.RoutineRunning(r.ID)
	}
	return v
}

// handleRoutines handles GET /api/routines (list) and POST /api/routines (create).
func (s *Server) handleRoutines(w http.ResponseWriter, r *http.Request) {
	bridge, ok := s.bridge.(RoutineBridge)
	if !ok {
		http.Error(w, "routines not available", http.StatusNotImplemented)
		return
	}

	switch r.Method {
	case http.MethodGet:
		views := []routineView{}
		for _, r := range bridge.ListRoutines() {
			views = append(views, s.routineView(r))
		}
		writeJSON(w, views)

	case http.MethodPost:
		var body struct {
			OriginalText      string        `json:"original_text"`
			Draft             routine.Draft `json:"draft"`
			WhatsAppTargetJID string        `json:"whatsapp_target_jid"`
			AutoApproveTools  bool          `json:"auto_approve_tools"`
			// Language is the client's current UI locale ("tr"/"en") at the
			// moment of creation — see routine.Routine.Language's doc comment
			// (BUG-M1). Optional: an old client that never sends it leaves the
			// routine defaulting to Turkish everywhere it's read.
			Language string `json:"language"`
			// UTCOffsetMinutes is the client's current UTC offset in minutes at
			// the moment of creation — see Schedule.UTCOffsetMinutes's doc
			// comment (BUG-M4). Optional: an old client that never sends it
			// leaves the routine falling back to the backend host's own local
			// time, exactly matching pre-fix behavior.
			UTCOffsetMinutes *int `json:"utc_offset_minutes"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			jsonError(w, "invalid request body", http.StatusBadRequest)
			return
		}
		created, err := bridge.CreateRoutineFromDraft(body.OriginalText, body.Draft, body.WhatsAppTargetJID, body.AutoApproveTools, body.Language, body.UTCOffsetMinutes)
		if err != nil {
			jsonError(w, err.Error(), routineErrStatus(err))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(s.routineView(*created))

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleParseRoutine handles POST /api/routines/parse — turns free text into
// a Draft for the confirmation-card UI step.
func (s *Server) handleParseRoutine(w http.ResponseWriter, r *http.Request) {
	bridge, ok := s.bridge.(RoutineBridge)
	if !ok {
		http.Error(w, "routines not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var body struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Text) == "" {
		jsonError(w, "text is required", http.StatusBadRequest)
		return
	}

	draft, err := bridge.ParseRoutineText(r.Context(), body.Text)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(draft)
}

// handleRoutineChannels handles GET /api/routines/channels: where a result can
// be sent besides the app.
func (s *Server) handleRoutineChannels(w http.ResponseWriter, r *http.Request) {
	bridge, ok := s.bridge.(RoutineRunBridge)
	if !ok {
		http.Error(w, "routines not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, bridge.RoutineChannels())
}

// handleRoutineNotices handles GET /api/routines/notices: the routines the
// person has not been told about yet (a result that went nowhere else, or a run
// that failed for good). POST /api/routines/{id}/seen takes one off the list.
func (s *Server) handleRoutineNotices(w http.ResponseWriter, r *http.Request) {
	bridge, ok := s.bridge.(RoutineBridge)
	if !ok {
		http.Error(w, "routines not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	views := []routineView{}
	for _, rt := range bridge.ListRoutines() {
		if rt.Notice != "" {
			views = append(views, s.routineView(rt))
		}
	}
	writeJSON(w, views)
}

// routineAction handles POST /api/routines/{id}/run and /api/routines/{id}/seen.
func (s *Server) routineAction(w http.ResponseWriter, r *http.Request, id, action string) {
	bridge, ok := s.bridge.(RoutineRunBridge)
	if !ok {
		http.Error(w, "routines not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var err error
	status := http.StatusOK
	switch action {
	case "run":
		err = bridge.RunRoutineNow(id)
		status = http.StatusAccepted
	case "seen":
		err = bridge.RoutineNoticeSeen(id)
	default:
		http.NotFound(w, r)
		return
	}
	switch {
	case errors.Is(err, routine.ErrRunning):
		jsonError(w, s.t("Bu rutin zaten çalışıyor.", "This routine is already running."), http.StatusConflict)
	case err != nil:
		jsonError(w, err.Error(), http.StatusNotFound)
	default:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	}
}

// handleRoutine handles PUT /api/routines/{id} and DELETE /api/routines/{id},
// and hands /api/routines/{id}/{action} on to routineAction.
func (s *Server) handleRoutine(w http.ResponseWriter, r *http.Request) {
	bridge, ok := s.bridge.(RoutineBridge)
	if !ok {
		http.Error(w, "routines not available", http.StatusNotImplemented)
		return
	}

	path := strings.Replace(r.URL.Path, "/api/v1/", "/api/", 1)
	id, action, _ := strings.Cut(strings.TrimPrefix(path, "/api/routines/"), "/")
	if id == "" {
		jsonError(w, "routine id required", http.StatusBadRequest)
		return
	}
	if action != "" {
		s.routineAction(w, r, id, action)
		return
	}

	switch r.Method {
	case http.MethodPut:
		// Decode onto a copy of the existing stored routine rather than a
		// fresh zero-value struct — encoding/json's Decode only overwrites
		// fields actually present in the request body, so any field a caller
		// omits (e.g. a client whose model only round-trips a subset of
		// fields, like a bare enable/disable toggle) keeps its current
		// persisted value instead of silently zeroing (BUG-C2: this used to
		// wipe weekdays/context_source/auto_approve_tools/whatsapp_target_jid
		// on every update that didn't explicitly resend them).
		existing, err := bridge.GetRoutine(id)
		if err != nil {
			jsonError(w, err.Error(), http.StatusNotFound)
			return
		}
		rt := *existing
		if err := json.NewDecoder(r.Body).Decode(&rt); err != nil {
			jsonError(w, "invalid request body", http.StatusBadRequest)
			return
		}
		rt.ID = id
		updated, err := bridge.UpdateRoutine(rt)
		if err != nil {
			jsonError(w, err.Error(), routineErrStatus(err))
			return
		}
		writeJSON(w, s.routineView(*updated))

	case http.MethodDelete:
		if err := bridge.DeleteRoutine(id); err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleRoutinesSyncOffset handles POST /api/routines/sync-offset — a client
// reports its current wall-clock UTC offset every time it (re)connects (see
// connectionStatusProvider in chat_provider.dart), and every routine's
// Schedule.UTCOffsetMinutes is updated to match (routine.Store.SyncUTCOffset).
// This is what lets a DST transition, or a permanent relocation, self-correct
// the next time the client talks to the backend, rather than staying frozen
// at whatever offset was in effect the moment each routine was created
// (BUG_REPORT TD-1).
func (s *Server) handleRoutinesSyncOffset(w http.ResponseWriter, r *http.Request) {
	bridge, ok := s.bridge.(RoutineBridge)
	if !ok {
		http.Error(w, "routines not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var body struct {
		UTCOffsetMinutes int `json:"utc_offset_minutes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}

	changed, err := bridge.SyncRoutineUTCOffsets(body.UTCOffsetMinutes)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]int{"changed": changed})
}

// routineErrStatus maps a create/update error to its HTTP status: invalid
// input (routine.ErrInvalid) is the caller's to fix, anything else is ours.
func routineErrStatus(err error) int {
	if errors.Is(err, routine.ErrInvalid) {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

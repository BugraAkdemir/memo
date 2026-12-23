// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"memo/internal/routine"
)

// routineTestBridge implements the minimal AppBridge surface (unused by
// these tests, stubbed out) plus RoutineBridge, backed by an in-memory map —
// enough to exercise handleRoutine's PUT merge behavior end-to-end.
type routineTestBridge struct {
	routines map[string]routine.Routine

	syncOffsetCalledWith int
	syncOffsetReturn     int
	syncOffsetErr        error

	started []string
	seen    []string
	runErr  error
}

func (b *routineTestBridge) RoutineChannels() routine.Channels {
	return routine.Channels{WhatsApp: true, WhatsAppSelfJID: "me@s.whatsapp.net"}
}

func (b *routineTestBridge) RunRoutineNow(id string) error {
	b.started = append(b.started, id)
	return b.runErr
}

func (b *routineTestBridge) RoutineRunning(id string) bool { return id == "busy" }

func (b *routineTestBridge) RoutineNoticeSeen(id string) error {
	b.seen = append(b.seen, id)
	return nil
}

func (b *routineTestBridge) ListRoutines() []routine.Routine {
	out := make([]routine.Routine, 0, len(b.routines))
	for _, r := range b.routines {
		out = append(out, r)
	}
	return out
}

func (b *routineTestBridge) GetRoutine(id string) (*routine.Routine, error) {
	r, ok := b.routines[id]
	if !ok {
		return nil, errRoutineNotFound
	}
	out := r
	return &out, nil
}

func (b *routineTestBridge) ParseRoutineText(ctx context.Context, text string) (routine.Draft, error) {
	return routine.Draft{}, nil
}

func (b *routineTestBridge) CreateRoutineFromDraft(originalText string, d routine.Draft, whatsAppTargetJID string, autoApproveTools bool, language string, utcOffsetMinutes *int) (*routine.Routine, error) {
	return nil, nil
}

func (b *routineTestBridge) UpdateRoutine(r routine.Routine) (*routine.Routine, error) {
	if _, ok := b.routines[r.ID]; !ok {
		return nil, errRoutineNotFound
	}
	b.routines[r.ID] = r
	out := r
	return &out, nil
}

func (b *routineTestBridge) DeleteRoutine(id string) error {
	delete(b.routines, id)
	return nil
}

func (b *routineTestBridge) SyncRoutineUTCOffsets(minutes int) (int, error) {
	b.syncOffsetCalledWith = minutes
	return b.syncOffsetReturn, b.syncOffsetErr
}

// Minimal no-op AppBridge implementation — handleRoutine only ever type-asserts
// s.bridge to RoutineBridge, but s.bridge's static field type is AppBridge.
func (b *routineTestBridge) SendMessage(userMsg string) string                     { return "" }
func (b *routineTestBridge) SendMessageWithImage(userMsg, imagePath string) string { return "" }
func (b *routineTestBridge) SendMessageWithFile(userMsg, filePath string) string   { return "" }
func (b *routineTestBridge) NewChat() string                                       { return "" }
func (b *routineTestBridge) WebListChats() any                                     { return nil }
func (b *routineTestBridge) SwitchChat(id string) error                            { return nil }
func (b *routineTestBridge) DeleteChat(id string) error                            { return nil }
func (b *routineTestBridge) RenameChat(id, title string) error                     { return nil }
func (b *routineTestBridge) UpdateMessage(index int, content string) error         { return nil }
func (b *routineTestBridge) DeleteMessage(index int) error                         { return nil }
func (b *routineTestBridge) AppendMessage(role, content string) error              { return nil }
func (b *routineTestBridge) WebGetActiveMessages() any                             { return nil }
func (b *routineTestBridge) GetActiveChatID() string                               { return "" }
func (b *routineTestBridge) WebCheckConnection() any                               { return nil }
func (b *routineTestBridge) GetMemoryCount() int                                   { return 0 }
func (b *routineTestBridge) GetIncognito() bool                                    { return false }
func (b *routineTestBridge) ToggleIncognito(enabled bool)                          {}
func (b *routineTestBridge) TranscribeAudio(audioData []byte) (string, error)      { return "", nil }
func (b *routineTestBridge) RegisterClient() string                                { return "" }
func (b *routineTestBridge) HeartbeatClient(clientID string) error                 { return nil }
func (b *routineTestBridge) UnregisterClient(clientID string)                      {}

var errRoutineNotFound = &routineNotFoundErr{}

type routineNotFoundErr struct{}

func (e *routineNotFoundErr) Error() string { return "routine not found" }

// TestHandleRoutine_PUT_MergesOntoExistingRoutine is the regression test for
// BUG-C2: a PUT body that only carries a subset of fields (e.g. a bare
// enable/disable toggle) used to be decoded into a fresh zero-value
// routine.Routine and stored as-is, silently wiping weekdays/context_source/
// auto_approve_tools/whatsapp_target_jid. handleRoutine now decodes the body
// onto a copy of the *existing* stored routine, so an omitted field keeps
// its current value instead of zeroing.
func TestHandleRoutine_PUT_MergesOntoExistingRoutine(t *testing.T) {
	original := routine.Routine{
		ID:     "r1",
		Prompt: "original prompt",
		Schedule: routine.Schedule{
			TimeOfDay: "08:00",
			Weekdays:  []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday},
		},
		AgentMode:         true,
		AutoApproveTools:  true,
		WhatsAppTargetJID: "1234@s.whatsapp.net",
		DeliveryWhatsApp:  true,
		Enabled:           true,
	}
	bridge := &routineTestBridge{routines: map[string]routine.Routine{"r1": original}}
	s := &Server{bridge: bridge}

	// Simulate exactly what the (pre-fix) desktop/mobile enable/disable
	// toggle sent: only id + enabled, nothing else.
	body := `{"id":"r1","enabled":false}`
	req := httptest.NewRequest(http.MethodPut, "/api/routines/r1", strings.NewReader(body))
	w := httptest.NewRecorder()

	s.handleRoutine(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}

	var got routine.Routine
	if err := json.NewDecoder(w.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if got.Enabled {
		t.Error("Enabled should have been updated to false")
	}
	if got.Prompt != "original prompt" {
		t.Errorf("Prompt = %q, want unchanged %q (BUG-C2 regression)", got.Prompt, "original prompt")
	}
	if len(got.Schedule.Weekdays) != 5 {
		t.Errorf("Weekdays = %v, want 5 unchanged weekdays (BUG-C2 regression)", got.Schedule.Weekdays)
	}
	if !got.AutoApproveTools {
		t.Error("AutoApproveTools should remain true (BUG-C2 regression)")
	}
	if got.WhatsAppTargetJID != "1234@s.whatsapp.net" {
		t.Errorf("WhatsAppTargetJID = %q, want unchanged (BUG-C2 regression)", got.WhatsAppTargetJID)
	}

	// Also verify the store itself (not just the HTTP response) was updated
	// with the merged value.
	stored := bridge.routines["r1"]
	if stored.Enabled {
		t.Error("stored routine should have Enabled=false persisted")
	}
	if len(stored.Schedule.Weekdays) != 5 {
		t.Errorf("stored Weekdays = %v, want 5 unchanged", stored.Schedule.Weekdays)
	}
}

func TestHandleRoutine_PUT_UnknownID_Returns404(t *testing.T) {
	bridge := &routineTestBridge{routines: map[string]routine.Routine{}}
	s := &Server{bridge: bridge}

	req := httptest.NewRequest(http.MethodPut, "/api/routines/nope", strings.NewReader(`{"enabled":true}`))
	w := httptest.NewRecorder()
	s.handleRoutine(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", w.Code)
	}
}

// TestHandleRoutinesSyncOffset_ForwardsOffsetAndReportsChanged confirms the
// handler decodes utc_offset_minutes, passes it through to
// SyncRoutineUTCOffsets unchanged (including a negative offset, since UTC-
// west-of-Greenwich offsets are entirely normal), and reports the bridge's
// "changed" count back to the caller — this is the endpoint
// connectionStatusProvider (chat_provider.dart) calls on every client
// (re)connect to self-correct routines after a DST transition (BUG_REPORT
// TD-1).
func TestHandleRoutinesSyncOffset_ForwardsOffsetAndReportsChanged(t *testing.T) {
	bridge := &routineTestBridge{routines: map[string]routine.Routine{}, syncOffsetReturn: 2}
	s := &Server{bridge: bridge}

	req := httptest.NewRequest(http.MethodPost, "/api/routines/sync-offset", strings.NewReader(`{"utc_offset_minutes":-300}`))
	w := httptest.NewRecorder()
	s.handleRoutinesSyncOffset(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if bridge.syncOffsetCalledWith != -300 {
		t.Errorf("SyncRoutineUTCOffsets called with %d, want -300", bridge.syncOffsetCalledWith)
	}
	var got struct {
		Changed int `json:"changed"`
	}
	if err := json.NewDecoder(w.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Changed != 2 {
		t.Errorf("changed = %d, want 2", got.Changed)
	}
}

func TestHandleRoutinesSyncOffset_InvalidBody_Returns400(t *testing.T) {
	bridge := &routineTestBridge{routines: map[string]routine.Routine{}}
	s := &Server{bridge: bridge}

	req := httptest.NewRequest(http.MethodPost, "/api/routines/sync-offset", strings.NewReader(`not json`))
	w := httptest.NewRecorder()
	s.handleRoutinesSyncOffset(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
}

func TestHandleRoutinesSyncOffset_WrongMethod_Returns405(t *testing.T) {
	bridge := &routineTestBridge{routines: map[string]routine.Routine{}}
	s := &Server{bridge: bridge}

	req := httptest.NewRequest(http.MethodGet, "/api/routines/sync-offset", nil)
	w := httptest.NewRecorder()
	s.handleRoutinesSyncOffset(w, req)

	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", w.Code)
	}
}

func TestHandleRoutine_RunAndSeen(t *testing.T) {
	bridge := &routineTestBridge{routines: map[string]routine.Routine{"r1": {ID: "r1"}}}
	s := &Server{bridge: bridge}
	post := func(method, path string) int {
		w := httptest.NewRecorder()
		s.handleRoutine(w, httptest.NewRequest(method, path, nil))
		return w.Code
	}
	if code := post(http.MethodPost, "/api/routines/r1/run"); code != http.StatusAccepted {
		t.Errorf("run = %d, want 202", code)
	}
	if code := post(http.MethodPost, "/api/v1/routines/r1/seen"); code != http.StatusOK {
		t.Errorf("seen = %d, want 200", code)
	}
	if code := post(http.MethodGet, "/api/routines/r1/run"); code != http.StatusMethodNotAllowed {
		t.Errorf("GET run = %d, want 405", code)
	}
	if code := post(http.MethodPost, "/api/routines/r1/dance"); code != http.StatusNotFound {
		t.Errorf("unknown action = %d, want 404", code)
	}
	bridge.runErr = routine.ErrRunning
	if code := post(http.MethodPost, "/api/routines/r1/run"); code != http.StatusConflict {
		t.Errorf("run while running = %d, want 409", code)
	}
	if len(bridge.started) != 2 || bridge.started[0] != "r1" || len(bridge.seen) != 1 || bridge.seen[0] != "r1" {
		t.Errorf("started %v, seen %v", bridge.started, bridge.seen)
	}
}

func TestHandleRoutines_ListSaysWhenItRunsNextAndNoticesAreFiltered(t *testing.T) {
	bridge := &routineTestBridge{routines: map[string]routine.Routine{
		"busy": {ID: "busy", Enabled: true, Schedule: routine.Schedule{TimeOfDay: "08:00"}},
	}}
	s := &Server{bridge: bridge}
	list := func(handler http.HandlerFunc) []map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		handler(w, httptest.NewRequest(http.MethodGet, "/api/routines", nil))
		var got []map[string]any
		if err := json.NewDecoder(w.Body).Decode(&got); err != nil {
			t.Fatalf("status %d: %v", w.Code, err)
		}
		return got
	}
	got := list(s.handleRoutines)
	if len(got) != 1 || got[0]["running"] != true || got[0]["next_run"] == nil {
		t.Fatalf("list = %v, want one running routine with its next run", got)
	}
	if got := list(s.handleRoutineNotices); len(got) != 0 {
		t.Errorf("notices = %v, want none", got)
	}
	told := bridge.routines["busy"]
	told.Notice = routine.NoticeFailed
	told.LastError = "no model"
	bridge.routines["busy"] = told
	if got := list(s.handleRoutineNotices); len(got) != 1 || got[0]["last_error"] != "no model" {
		t.Errorf("notices = %v, want the failed one", got)
	}
}

func TestHandleRoutineChannels(t *testing.T) {
	s := &Server{bridge: &routineTestBridge{}}
	w := httptest.NewRecorder()
	s.handleRoutineChannels(w, httptest.NewRequest(http.MethodGet, "/api/routines/channels", nil))
	var got routine.Channels
	if err := json.NewDecoder(w.Body).Decode(&got); err != nil {
		t.Fatalf("status %d: %v", w.Code, err)
	}
	if !got.WhatsApp || got.Telegram || got.WhatsAppSelfJID != "me@s.whatsapp.net" {
		t.Errorf("channels = %+v", got)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"memo/internal/config"
	"memo/internal/routine"
)

// routineDraftBridge also notes what is created and what was understood.
type routineDraftBridge struct {
	routineTestBridge
	drafts []routine.Draft
	draft  routine.Draft
}

func (b *routineDraftBridge) ParseRoutineText(context.Context, string) (routine.Draft, error) {
	return b.draft, nil
}

func (b *routineDraftBridge) CreateRoutineFromDraft(_ string, d routine.Draft, _ string, _ bool, _ string, _ *int) (*routine.Routine, error) {
	b.drafts = append(b.drafts, d)
	return &routine.Routine{ID: "new", Prompt: d.Prompt}, nil
}

// startRoutines serves b to some accounts, each named after its boxes besides
// Routines, to an admin, and to a caller without a session (token "").
func startRoutines(t *testing.T, b *routineDraftBridge) string {
	t.Helper()
	perms := map[string]config.AccountPermissions{
		"nothing":        {Routines: true},
		"agent":          {Routines: true, Agent: true},
		"agent+whatsapp": {Routines: true, Agent: true, WhatsApp: true},
		"agent+memory":   {Routines: true, Agent: true, Memory: true},
		"agent+calendar": {Routines: true, Agent: true, Calendar: true},
	}
	accounts := &swarmStubBridge{
		sessionRole: func(token string) (string, bool) {
			if token == "admin" {
				return "admin", true
			}
			_, ok := perms[token]
			return "user", ok
		},
		sessionPermissions: func(token string) (config.AccountPermissions, bool) {
			if token == "admin" {
				return config.AccountPermissions{Agent: true, WhatsApp: true, Memory: true, Routines: true, Calendar: true}, true
			}
			p, ok := perms[token]
			return p, ok
		},
	}
	port := freePort(t)
	s := New(b)
	s.fullBridge = accounts
	if err := s.StartHTTPWithAddr(port, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Stop() })
	waitForListening(t, port)
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}

func routineKinds() map[string]routine.Routine {
	return map[string]routine.Routine{
		"plain":   {ID: "plain", Prompt: "p", Enabled: true},
		"reads":   {ID: "reads", ContextSource: routine.ContextSource{Type: routine.ContextWhatsApp, WhatsAppJID: "fam@g.us"}},
		"writes":  {ID: "writes", DeliveryWhatsApp: true, WhatsAppTargetJID: "fam@g.us"},
		"insight": {ID: "insight", ContextSource: routine.ContextSource{Type: routine.ContextInsight}},
		"agenda":  {ID: "agenda", ContextSource: routine.ContextSource{Type: routine.ContextCalendar}},
	}
}

// With nothing but the Routines box an account could have any command run: a
// routine runs as the agent, with the rights of Memo itself and, if it wants,
// without a question.
func TestRoutines_NeedThePermissionsOfTheirRun(t *testing.T) {
	b := &routineDraftBridge{}
	base := startRoutines(t, b)
	const (
		everybody = "nothing agent agent+whatsapp agent+memory agent+calendar admin "
		agents    = "agent agent+whatsapp agent+memory agent+calendar admin "
		whatsApp  = "agent+whatsapp admin "
		memory    = "agent+memory admin "
		calendar  = "agent+calendar admin "
	)
	for _, c := range []struct{ method, path, body, may string }{
		{"POST", "", `{"draft":{"prompt":"p","time_of_day":"08:00"},"auto_approve_tools":true}`, agents},
		{"POST", "", `{"draft":{"prompt":"p","context_source_type":"whatsapp","whatsapp_source_jid":"fam@g.us"}}`, whatsApp},
		{"POST", "", `{"draft":{"prompt":"p","delivery_whatsapp":true},"whatsapp_target_jid":"fam@g.us"}`, whatsApp},
		{"POST", "", `{"draft":{"prompt":"p","context_source_type":"insight"}}`, memory},
		{"POST", "", `{"draft":{"prompt":"p","context_source_type":"calendar"}}`, calendar},
		{"POST", "/parse", `{"text":"every morning"}`, agents},
		{"PUT", "/plain", `{"prompt":"run a command","auto_approve_tools":true}`, agents},
		{"PUT", "/plain", `{"enabled":false}`, agents},
		{"PUT", "/plain", `{"context_source":{"type":"whatsapp","whatsapp_jid":"fam@g.us"}}`, whatsApp},
		{"PUT", "/plain", `{"delivery_whatsapp":true,"whatsapp_target_jid":"fam@g.us"}`, whatsApp},
		{"PUT", "/plain", `{"context_source":{"type":"insight"}}`, memory},
		{"PUT", "/plain", `{"context_source":{"type":"calendar"}}`, calendar},
		{"PUT", "/reads", `{"context_source":{"type":"none"}}`, whatsApp},
		{"PUT", "/writes", `{"enabled":true}`, whatsApp},
		{"POST", "/plain/run", "", agents},
		{"POST", "/reads/run", "", whatsApp},
		{"POST", "/writes/run", "", whatsApp},
		{"POST", "/insight/run", "", memory},
		{"POST", "/agenda/run", "", calendar},
		// The list and deleting stay with the Routines box.
		{"GET", "", "", everybody},
		{"GET", "/notices", "", everybody},
		{"POST", "/plain/seen", "", everybody},
		{"DELETE", "/plain", "", everybody},
		{"DELETE", "/writes", "", everybody},
	} {
		for _, account := range strings.Fields(everybody) {
			b.routines, b.drafts, b.started = routineKinds(), nil, nil
			before, _ := json.Marshal(b.routines)
			status, answer := do(t, c.method, base+"/api/routines"+c.path, account, c.body)
			if may := strings.Contains(c.may, account+" "); may != (status != http.StatusForbidden) || (may && status >= 400) {
				t.Errorf("%s %q %s as %s: %d %s, allowed = %v", c.method, c.path, c.body, account, status, answer, may)
				continue
			}
			if status != http.StatusForbidden {
				continue
			}
			if after, _ := json.Marshal(b.routines); string(after) != string(before) || len(b.drafts)+len(b.started) != 0 {
				t.Errorf("%s %q as %s was refused and done", c.method, c.path, account)
			}
			if !strings.Contains(answer, "This account does not have") {
				t.Errorf("%s %q as %s answers %s, want a sentence for the person", c.method, c.path, account, answer)
			}
		}
	}

	// What was understood names a chat of the owner.
	b.draft = routine.Draft{ContextSourceType: "whatsapp", WhatsAppSourceName: "Family", WhatsAppSourceJID: "fam@g.us"}
	if status, answer := do(t, "POST", base+"/api/routines/parse", "agent", `{"text":"x"}`); status != http.StatusForbidden || strings.Contains(answer, "Family") {
		t.Errorf("parse without the WhatsApp box: %d %s", status, answer)
	}
	if status, answer := do(t, "POST", base+"/api/routines/parse", "", `{"text":"x"}`); status != http.StatusOK || !strings.Contains(answer, "Family") {
		t.Errorf("parse at the computer itself: %d %s", status, answer)
	}
}

// What an account writes runs with no more rights than its chats have.
func TestRoutines_RememberWhatTheirAccountMayNot(t *testing.T) {
	b := &routineDraftBridge{}
	base := startRoutines(t, b)
	for account, want := range map[string]routine.Limits{
		"agent":          {NoMemory: true, NoMessages: true, NoCalendar: true},
		"agent+memory":   {NoMessages: true, NoCalendar: true},
		"agent+calendar": {NoMemory: true, NoMessages: true},
		"admin":          {},
		"":               {},
	} {
		b.routines, b.drafts = routineKinds(), nil
		status, answer := do(t, "POST", base+"/api/routines", account, `{"draft":{"prompt":"p","limits":{"no_memory":false},"Limits":{"no_memory":true}}}`)
		if status != http.StatusCreated || len(b.drafts) != 1 || b.drafts[0].Limits != want {
			t.Errorf("created as %q: %d %s, %+v; want limits %+v", account, status, answer, b.drafts, want)
		}
		if status, answer := do(t, "PUT", base+"/api/routines/plain", account, `{"prompt":"read the mail"}`); status != http.StatusOK || b.routines["plain"].Limits != want {
			t.Errorf("changed as %q: %d %s; want limits %+v", account, status, answer, want)
		}
	}

	// The owner's routine keeps its rights when somebody only switches it or
	// gives it another time.
	for _, body := range []string{`{"enabled":false}`, `{"schedule":{"time_of_day":"09:00","weekdays":[1]}}`} {
		b.routines = routineKinds()
		if status, answer := do(t, "PUT", base+"/api/routines/plain", "agent", body); status != http.StatusOK || b.routines["plain"].Limits != (routine.Limits{}) {
			t.Errorf("PUT %s: %d %s, limits %+v; want none", body, status, answer, b.routines["plain"].Limits)
		}
	}
}

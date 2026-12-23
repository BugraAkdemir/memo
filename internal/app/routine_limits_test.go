// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"memo/internal/agent/tools"
	"memo/internal/routine"
	"memo/internal/telegram"
)

// limitedRoutineApp has a mailbox, a linked Telegram bot and a model that says
// answer.
func limitedRoutineApp(t *testing.T, answer string) (*App, *fakeProvider) {
	t.Helper()
	fp := newFakeProvider(t, func(int, map[string]any) map[string]any { return respText("fake-model", answer, 10, 5) })
	a := newLongSessionApp(t, fp, false).a
	a.cfg.AgentMode.OnDemandTools = false // so that every tool is named
	seedCommunicationMail(t, a)
	a.tgStore = telegram.NewStore(t.TempDir()+"/telegram.json", testMasterKey)
	a.tgStore.SetOwner(999, "Owner")
	st, err := routine.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.routineStore = st
	return a, fp
}

// A routine runs with the rights of Memo itself. One written by an account that
// may read neither the mail nor the memory got both this way.
func TestRunRoutine_GetsWhatAChatOfItsAccountGets(t *testing.T) {
	for name, c := range map[string]struct {
		limits       routine.Limits
		mail, memory bool
		calendar     bool
	}{
		"the owner's":            {routine.Limits{}, true, true, true},
		"without the memory":     {routine.Limits{NoMemory: true}, true, false, true},
		"without the messages":   {routine.Limits{NoMessages: true}, false, true, true},
		"without the calendar":   {routine.Limits{NoCalendar: true}, true, true, false},
		"without one or another": {routine.Limits{NoMemory: true, NoMessages: true, NoCalendar: true}, false, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			a, fp := limitedRoutineApp(t, "done")
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if _, err := a.runRoutineGenerate(ctx, routine.Routine{Prompt: "what is new", Limits: c.limits}); err != nil {
				t.Fatal(err)
			}
			offered := strings.Join(fp.reqBodies(), "\n")
			for tool, want := range map[string]bool{"run_command": true, "mail_read": c.mail, "remember_fact": c.memory, "get_calendar_events": c.calendar} {
				if got := strings.Contains(offered, `"name":"`+tool+`"`); got != want {
					t.Errorf("%s offered = %v, want %v", tool, got, want)
				}
			}
		})
	}
}

func TestUpdateRoutine_AnEditNeverGivesItMoreRights(t *testing.T) {
	a, _ := limitedRoutineApp(t, "")
	r, err := a.CreateRoutineFromDraft("x", routine.Draft{
		TimeOfDay: "09:00", Prompt: "p", Limits: routine.Limits{NoMessages: true},
	}, "", false, "en", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Limits = routine.Limits{NoMemory: true}
	r.Prompt = "read the mail"
	if _, err := a.UpdateRoutine(*r); err != nil {
		t.Fatal(err)
	}
	got, err := a.GetRoutine(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := (routine.Limits{NoMemory: true, NoMessages: true}); got.Limits != want || got.Prompt != "read the mail" {
		t.Errorf("stored %+v with prompt %q, want %+v", got.Limits, got.Prompt, want)
	}
}

// The other door: create_routine in a chat.
func TestCreateRoutineFromChat_KeepsTheLimitsOfTheChat(t *testing.T) {
	limited := tools.WithMemoryAccess(tools.WithCommunicationAccess(context.Background(), false), false)
	limited = tools.WithCalendarAccess(limited, false)
	draft := func(source string) string {
		return `{"time_of_day":"08:00","weekdays":[],"prompt":"p","context_source_type":"` + source + `","whatsapp_chat_hint":"Family","delivery_telegram":true}`
	}

	a, _ := limitedRoutineApp(t, draft("none"))
	if _, err := a.CreateRoutineFromChat(limited, "every morning"); err != nil {
		t.Fatal(err)
	}
	if got := a.ListRoutines(); len(got) != 1 || got[0].DeliveryTelegram ||
		got[0].Limits != (routine.Limits{NoMemory: true, NoMessages: true, NoCalendar: true}) {
		t.Errorf("a limited account's chat made %+v, want its limits and no message to the owner", got)
	}
	for _, source := range []string{"whatsapp", "insight", "calendar"} {
		a, _ := limitedRoutineApp(t, draft(source))
		if out, err := a.CreateRoutineFromChat(limited, "every morning"); err == nil || len(a.ListRoutines()) != 0 {
			t.Errorf("%s: %q, %v, and %d routines; want it refused", source, out, err, len(a.ListRoutines()))
		}
	}

	a, _ = limitedRoutineApp(t, draft("none"))
	if _, err := a.CreateRoutineFromChat(context.Background(), "every morning"); err != nil {
		t.Fatal(err)
	}
	if got := a.ListRoutines(); len(got) != 1 || !got[0].DeliveryTelegram || got[0].Limits != (routine.Limits{}) {
		t.Errorf("the owner's chat made %+v, want no limits and the result on Telegram", got)
	}
}

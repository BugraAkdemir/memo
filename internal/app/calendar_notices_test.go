package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"memo/internal/calendar"
	"memo/internal/config"
	"memo/internal/intent"
	"memo/internal/mail"
	"memo/internal/observer"
	"memo/internal/webserver"
)

// intentApp is an App with a calendar, a habit list and an extractor that always
// answers reply. calls counts the model calls.
func intentApp(t *testing.T, reply *string) (a *App, calls *int) {
	t.Helper()
	cs, err := calendar.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	calls = new(int)
	a = &App{
		cfg:              &config.AppConfig{},
		lifecycleCtx:     context.Background(),
		calendarStore:    cs,
		observerPatterns: observer.NewPatternStore(t.TempDir() + "/patterns.json"),
	}
	a.intentExtractor = intent.NewExtractor(func(context.Context, string, string) (string, error) {
		*calls++
		return *reply, nil
	})
	return a, calls
}

func addTestEvent(t *testing.T, a *App, title string, at time.Time) calendar.Event {
	t.Helper()
	e, err := a.AddCalendarEvent(title, at, "")
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func eventTitles(t *testing.T, a *App) []string {
	t.Helper()
	list, err := a.calendarStore.ListUpcoming(context.Background(), time.Now(), 50)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range list {
		out = append(out, e.Title)
	}
	return out
}

func calendarNoticesOf(t *testing.T, a *App) []calendar.Notice {
	t.Helper()
	out, err := a.CalendarNotices()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func cancelReply(title string, at time.Time) string {
	return fmt.Sprintf(`{"has_intent":true,"is_cancellation":true,"event_title":%q,"event_time_iso":%q}`, title, at.Format(time.RFC3339))
}

func eventReply(title string, at time.Time, explicit bool) string {
	return fmt.Sprintf(`{"has_intent":true,"is_calendar_event":true,"summary":%q,"event_title":%q,"event_time_iso":%q,"time_explicit":%v}`, title, title, at.Format(time.RFC3339), explicit)
}

// What somebody else writes never changes the calendar or the habits by itself.
func TestOtherPeoplesMessagesOnlySuggest(t *testing.T) {
	at := time.Now().Add(26 * time.Hour).Truncate(time.Second)
	for _, source := range []intent.Source{intent.SourceWhatsApp, intent.Source("mail")} {
		t.Run(string(source), func(t *testing.T) {
			reply := cancelReply("Meeting", at)
			a, _ := intentApp(t, &reply)
			e := addTestEvent(t, a, "Meeting", at)
			from := func(text string) {
				a.processIntent(intentMessage{Text: text, Source: source, Contact: "Ali", At: time.Now()})
			}

			from("tomorrow's meeting is cancelled")
			if got := eventTitles(t, a); len(got) != 1 {
				t.Fatalf("somebody else's message removed an event: %v", got)
			}
			asked := calendarNoticesOf(t, a)
			if len(asked) != 1 || asked[0].Kind != calendar.NoticeSuggestRemove || asked[0].Who != "Ali" || asked[0].Events[0].ID != e.ID {
				t.Fatalf("notices = %+v", asked)
			}

			reply = `{"has_intent":true,"is_habit":true,"summary":"runs","habit_time_hhmm":"07:00","habit_days":[]}`
			from("I go running every morning at 7:00")
			if p, err := a.observerPatterns.Load(); err != nil || len(p) != 0 {
				t.Fatalf("somebody else's habit became the person's: %v %v", p, err)
			}

			reply = eventReply("Dinner", at.Add(5*time.Hour), true)
			from("dinner tomorrow at 19:00?")
			if got := eventTitles(t, a); len(got) != 1 {
				t.Fatalf("somebody else's message added an event: %v", got)
			}
			asked = calendarNoticesOf(t, a)
			if len(asked) != 2 || asked[1].Kind != calendar.NoticeSuggestAdd || asked[1].Conflict {
				t.Fatalf("notices = %+v", asked)
			}
			// A guessed time is not worth a question.
			reply = eventReply("Something", at.Add(9*time.Hour), false)
			from("let's meet tomorrow")
			if got := calendarNoticesOf(t, a); len(got) != 2 {
				t.Fatalf("a vague plan was suggested: %+v", got)
			}

			// The person decides.
			if err := a.AnswerCalendarNotice(asked[1].ID, "accept", ""); err != nil {
				t.Fatal(err)
			}
			if err := a.AnswerCalendarNotice(asked[0].ID, "accept", ""); err != nil {
				t.Fatal(err)
			}
			if got := eventTitles(t, a); len(got) != 1 || got[0] != "Dinner" {
				t.Fatalf("after both answers: %v", got)
			}
			if got := calendarNoticesOf(t, a); len(got) != 0 {
				t.Fatalf("answered notices are still shown: %+v", got)
			}
		})
	}
}

// Told to Memo itself, one clear match is removed, said and can be undone.
func TestOwnCancellationIsToldAndCanBeUndone(t *testing.T) {
	at := time.Now().Add(26 * time.Hour).Truncate(time.Second)
	reply := cancelReply("dentist", at)
	a, _ := intentApp(t, &reply)
	addTestEvent(t, a, "Dentist appointment", at)
	addTestEvent(t, a, "Dinner", at.Add(time.Hour))

	a.processMessageIntent("my dentist appointment tomorrow is cancelled", intent.SourceChat, "", time.Now())
	if got := eventTitles(t, a); len(got) != 1 || got[0] != "Dinner" {
		t.Fatalf("events = %v", got)
	}
	told := calendarNoticesOf(t, a)
	if len(told) != 1 || told[0].Kind != calendar.NoticeRemoved || told[0].Events[0].Title != "Dentist appointment" {
		t.Fatalf("notices = %+v", told)
	}
	if err := a.AnswerCalendarNotice(told[0].ID, "accept", ""); !errors.Is(err, webserver.ErrCalendarNoticeAction) {
		t.Fatalf("nonsense answer: %v", err)
	}
	if err := a.AnswerCalendarNotice(told[0].ID, "undo", ""); err != nil {
		t.Fatal(err)
	}
	if got := eventTitles(t, a); len(got) != 2 {
		t.Fatalf("undo did not bring it back: %v", got)
	}
	if err := a.AnswerCalendarNotice(told[0].ID, "undo", ""); !errors.Is(err, calendar.ErrNoticeNotFound) {
		t.Fatalf("second answer: %v", err)
	}
}

// Not clear which event is meant: ask, never guess.
func TestOwnCancellationAsksWhenItIsNotClear(t *testing.T) {
	at := time.Now().Add(26 * time.Hour).Truncate(time.Second)
	reply := cancelReply("meeting", at)
	a, _ := intentApp(t, &reply)
	first := addTestEvent(t, a, "Meeting with Ali", at)
	second := addTestEvent(t, a, "Budget meeting", at.Add(time.Hour))
	a.processMessageIntent("tomorrow's meeting is cancelled", intent.SourceChat, "", time.Now())
	asked := calendarNoticesOf(t, a)
	if len(eventTitles(t, a)) != 2 || len(asked) != 1 || asked[0].Kind != calendar.NoticeSuggestRemove || len(asked[0].Events) != 2 || asked[0].Who != "" {
		t.Fatalf("notices = %+v", asked)
	}
	if err := a.AnswerCalendarNotice(asked[0].ID, "accept", ""); !errors.Is(err, webserver.ErrCalendarNoticeAction) {
		t.Fatalf("accept without a choice: %v", err)
	}
	if err := a.AnswerCalendarNotice(asked[0].ID, "accept", second.ID); err != nil {
		t.Fatal(err)
	}
	if got := eventTitles(t, a); len(got) != 1 || got[0] != first.Title {
		t.Fatalf("events = %v", got)
	}

	// The only event at that time has another name. It used to be deleted.
	reply = cancelReply("", at)
	a.processMessageIntent("tomorrow at 12:00 is cancelled", intent.SourceChat, "", time.Now())
	if asked = calendarNoticesOf(t, a); len(eventTitles(t, a)) != 1 || len(asked) != 1 || asked[0].Kind != calendar.NoticeSuggestRemove {
		t.Fatalf("notices = %+v", asked)
	}
}

func TestOwnPlanIsAddedAndToldWithUndo(t *testing.T) {
	at := time.Now().Add(26 * time.Hour).Truncate(time.Second)
	reply := eventReply("Football", at, true)
	a, calls := intentApp(t, &reply)
	a.processMessageIntent("football tomorrow at 11:00", intent.SourceChat, "", time.Now())
	told := calendarNoticesOf(t, a)
	if len(eventTitles(t, a)) != 1 || len(told) != 1 || told[0].Kind != calendar.NoticeAdded {
		t.Fatalf("notices = %+v", told)
	}
	if err := a.AnswerCalendarNotice(told[0].ID, "undo", ""); err != nil {
		t.Fatal(err)
	}
	if got := eventTitles(t, a); len(got) != 0 {
		t.Fatalf("undo left %v", got)
	}
	// A message without any sign of a time never reaches a model, whoever wrote
	// it: the text Memo wraps around other people's messages must not count.
	*calls = 0
	a.processIntent(intentMessage{Text: "how are you?", Source: intent.SourceWhatsApp, Contact: "Ali", At: time.Now()})
	if *calls != 0 {
		t.Fatal("a message without a plan went to the model")
	}
}

func TestCancelledInvitationAsksInsteadOfAddingTheEvent(t *testing.T) {
	at := time.Now().Add(26 * time.Hour).Truncate(time.Second)
	reply := `{"has_intent":false}`
	a, _ := intentApp(t, &reply)
	addTestEvent(t, a, "Project meeting", at)
	invite := func(method string) {
		a.extractMailStructuredToCalendar(context.Background(), &mail.MessageDetail{From: "Merve <merve@example.com>", Structured: mail.StructuredExtraction{CalendarInvites: []mail.CalendarInvite{{Method: method, Summary: "Project meeting", StartTime: at}}}})
	}
	invite("REPLY")
	invite("REQUEST") // already on the calendar
	if got := calendarNoticesOf(t, a); len(got) != 0 {
		t.Fatalf("notices = %+v", got)
	}
	invite("CANCEL")
	got := calendarNoticesOf(t, a)
	if len(eventTitles(t, a)) != 1 || len(got) != 1 || got[0].Kind != calendar.NoticeSuggestRemove || got[0].Who != "Merve <merve@example.com>" {
		t.Fatalf("notices = %+v", got)
	}
}

package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"memo/internal/calendar"
	"memo/internal/intent"
	"memo/internal/logx"
	"memo/internal/webserver"
)

var _ webserver.CalendarNoticeBridge = (*App)(nil)

// CalendarNotices returns what a message changed on the calendar and what Memo
// asks before it changes anything.
func (a *App) CalendarNotices() ([]calendar.Notice, error) {
	if a.calendarStore == nil {
		return []calendar.Notice{}, nil
	}
	return a.calendarStore.Notices(a.lifecycle(), time.Now())
}

// AnswerCalendarNotice does what the person chose: "dismiss" only closes the
// notice, "undo" takes back what Memo did, "accept" does what Memo suggested.
// eventID picks one of several events a notice asks about.
func (a *App) AnswerCalendarNotice(id, action, eventID string) error {
	if a.calendarStore == nil {
		return calendar.ErrNoticeNotFound
	}
	ctx := a.lifecycle()
	n, err := a.calendarStore.Notice(ctx, id)
	if err != nil {
		return err
	}
	if action != "dismiss" {
		if err := a.applyCalendarNotice(ctx, n, action, eventID); err != nil {
			return err
		}
	}
	return a.calendarStore.DropNotice(ctx, id)
}

func (a *App) applyCalendarNotice(ctx context.Context, n calendar.Notice, action, eventID string) error {
	event := n.Events[0]
	switch {
	case action == "undo" && n.Kind == calendar.NoticeAdded:
		return a.calendarStore.Delete(ctx, event.ID)
	case action == "undo" && n.Kind == calendar.NoticeRemoved:
		return a.calendarStore.Restore(ctx, event.ID)
	case action == "accept" && n.Kind == calendar.NoticeSuggestAdd:
		// Put: a second invitation for the same meeting moves it.
		if _, err := a.calendarStore.Put(ctx, event); err != nil {
			return err
		}
		if event.Source == calendar.SourceMail {
			a.recordMailCalendarAdded()
		}
		return nil
	case action == "accept" && n.Kind == calendar.NoticeSuggestRemove:
		if eventID == "" && len(n.Events) == 1 {
			eventID = event.ID
		}
		for _, e := range n.Events {
			if e.ID == eventID {
				return a.calendarStore.Delete(ctx, e.ID)
			}
		}
	}
	return webserver.ErrCalendarNoticeAction
}

// addCalendarNotice stores a notice and wakes whoever listens. The event bus
// carries the kind only: the texts of other people do not belong into the log.
func (a *App) addCalendarNotice(ctx context.Context, n calendar.Notice) {
	added, err := a.calendarStore.AddNotice(ctx, n)
	if err != nil {
		logx.Printf("calendar: notice: %v", err)
		return
	}
	if added {
		a.emitEvent("calendar:notice", n.Kind)
	}
}

// suggestCalendarEvent asks the person whether e, which comes from a message
// somebody else wrote, belongs on their calendar. It writes nothing there.
func (a *App) suggestCalendarEvent(ctx context.Context, e calendar.Event) error {
	if a.calendarStore == nil {
		return errors.New("calendar not initialized")
	}
	if strings.TrimSpace(e.Title) == "" || e.StartTime.IsZero() {
		return errors.New("suggested event without a title or a time")
	}
	if e.StartTime.Add(24 * time.Hour).Before(time.Now()) {
		return nil // over: nobody needs to be asked
	}
	// Already there, for example because the person told Memo about it first.
	same, err := a.calendarStore.List(ctx, e.StartTime, e.StartTime)
	if err != nil {
		return err
	}
	for _, have := range same {
		if strings.EqualFold(strings.TrimSpace(have.Title), strings.TrimSpace(e.Title)) {
			return nil
		}
	}
	end := e.StartTime.Add(time.Hour)
	if e.EndTime != nil {
		end = *e.EndTime
	}
	busy, err := a.calendarStore.ListOverlapping(ctx, e.StartTime, end)
	if err != nil {
		return err
	}
	if e.ID == "" {
		e.ID = uuid.NewString()
	}
	a.addCalendarNotice(ctx, calendar.Notice{Kind: calendar.NoticeSuggestAdd, Source: e.Source, Who: e.ContactName, Conflict: len(busy) > 0, Events: []calendar.Event{e}})
	return nil
}

// askAboutCancelledInvitation handles a mail that calls a meeting off.
func (a *App) askAboutCancelledInvitation(title string, start time.Time, from string) {
	if start.IsZero() {
		return
	}
	a.cancelCalendarFromIntent(intent.IntentResult{IsCancellation: true, EventTitle: title, EventTime: &start, Source: intent.Source("mail"), ContactName: from}, false)
}

// suggestionCalendar is the calendar the reply automation works with. It reads
// the real one, but an event it "adds" comes from somebody else's message and
// therefore only becomes a question.
type suggestionCalendar struct{ a *App }

func (c suggestionCalendar) ListOverlapping(ctx context.Context, from, to time.Time) ([]calendar.Event, error) {
	return c.a.calendarStore.ListOverlapping(ctx, from, to)
}

func (c suggestionCalendar) Add(ctx context.Context, e calendar.Event) (calendar.Event, error) {
	if e.ID == "" {
		e.ID = uuid.NewString()
	}
	e.Description = "" // "pending review" no longer holds once the person accepted it
	return e, c.a.suggestCalendarEvent(ctx, e)
}

// cancelCalendarFromIntent handles a message saying that a plan is cancelled.
// Only what the person told Memo itself, and only when exactly one event can be
// meant, takes an event off the calendar; they are told and can undo it. In
// every other case Memo asks.
func (a *App) cancelCalendarFromIntent(r intent.IntentResult, own bool) {
	if a.calendarStore == nil {
		return
	}
	ctx := a.lifecycle()
	title := strings.ToLower(strings.TrimSpace(r.EventTitle))
	if title == "" && r.EventTime == nil {
		return // nothing says which plan
	}

	// With a time: what is on the calendar around it. Without: everything ahead.
	var candidates []calendar.Event
	var err error
	if r.EventTime != nil {
		candidates, err = a.calendarStore.List(ctx, r.EventTime.Add(-3*time.Hour), r.EventTime.Add(3*time.Hour))
	} else {
		candidates, err = a.calendarStore.ListUpcoming(ctx, time.Now(), 200)
	}
	if err != nil {
		logx.Printf("calendar: cancel list: %v", err)
		return
	}
	var matched []calendar.Event
	for _, e := range candidates {
		et := strings.ToLower(strings.TrimSpace(e.Title))
		if title != "" && et != "" && (strings.Contains(et, title) || strings.Contains(title, et)) {
			matched = append(matched, e)
		}
	}

	if len(matched) == 1 && own && r.Source == intent.SourceChat {
		e := matched[0]
		if err := a.calendarStore.Delete(ctx, e.ID); err != nil {
			logx.Printf("calendar: cancel delete %s: %v", e.ID, err)
			return
		}
		a.addCalendarNotice(ctx, calendar.Notice{Kind: calendar.NoticeRemoved, Source: calendar.Source(r.Source), Events: []calendar.Event{e}})
		logx.Printf("calendar: cancelled an event at %s", e.StartTime.Format("2006-01-02 15:04"))
		return
	}
	if len(matched) == 0 && own && r.EventTime != nil {
		// "Tomorrow's meeting is off", and at that time there is something with
		// another name: worth a question, not a guess.
		matched = candidates
	}
	if len(matched) == 0 {
		return
	}
	if len(matched) > 5 {
		matched = matched[:5]
	}
	who := ""
	if !own {
		who = r.ContactName
	}
	a.addCalendarNotice(ctx, calendar.Notice{Kind: calendar.NoticeSuggestRemove, Source: calendar.Source(r.Source), Who: who, Events: matched})
}

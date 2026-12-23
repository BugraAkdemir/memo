package app

import (
	"context"
	"time"

	"memo/internal/twin"
)

// reminderState is what the app has to show the person now, on whatever screen
// they are: the newest unread briefing or meeting note, and promises whose date
// has come. Each stays until it was answered or is no longer of use.
type reminderState struct {
	Briefing *twin.Briefing `json:"briefing"`
	Promises []waitingView  `json:"promises"`
}

// How long a due promise is worth a card.
const promiseReminderFor = 24 * time.Hour

func (a *App) twinReminders(ctx context.Context, s *twin.Store, now time.Time) (reminderState, error) {
	out := reminderState{Promises: []waitingView{}}
	if a.EverythingPaused() {
		return out, nil
	}
	prefs, err := s.Preferences(ctx)
	if err != nil {
		return out, err
	}
	loc, err := time.LoadLocation(prefs.Timezone)
	if err != nil {
		loc = time.Local
	}
	briefings, err := s.Briefings(ctx, 10)
	if err != nil {
		return out, err
	}
	for _, b := range briefings {
		if b.Read {
			continue
		}
		current := b.CreatedAt.In(loc).Format("2006-01-02") == now.In(loc).Format("2006-01-02")
		if b.Kind == "meeting" {
			// Up to a little after the meeting has begun.
			current = now.Sub(b.CreatedAt) < time.Duration(prefs.Briefing.PreMeetingMinutes+10)*time.Minute
		}
		if current {
			out.Briefing = &b
			break
		}
	}
	due, err := s.RemindedPromises(ctx, now.Add(-promiseReminderFor))
	if err != nil {
		return out, err
	}
	out.Promises = waitingViews(due)
	return out, nil
}

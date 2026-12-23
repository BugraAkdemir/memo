// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"memo/internal/calendar"
	"memo/internal/logx"
	"memo/internal/routine"
	"memo/internal/webserver"
)

var _ webserver.CalendarEditBridge = (*App)(nil)

var errNoCalendar = errors.New("calendar not initialized")

// personZone returns the zone the person set for the digital twin, "" when there
// is none. It is "UTC" until somebody chooses one, so it is only a candidate.
func (a *App) personZone() string {
	a.twinMu.RLock()
	store := a.twinStore
	a.twinMu.RUnlock()
	if store == nil {
		return ""
	}
	prefs, err := store.Preferences(a.lifecycle())
	if err != nil {
		return ""
	}
	return prefs.Timezone
}

// CreateCalendarEvent adds an event somebody entered.
func (a *App) CreateCalendarEvent(e calendar.Event) (calendar.Event, error) {
	if a.calendarStore == nil {
		return calendar.Event{}, errNoCalendar
	}
	e.Source = calendar.SourceManual
	e.TimeZone = calendar.ZoneFor(e.StartTime, "", a.personZone())
	return a.calendarStore.Add(a.lifecycle(), e)
}

// UpdateCalendarEvent changes an event; all includes the rest of its series.
func (a *App) UpdateCalendarEvent(id string, e calendar.Event, all bool) (calendar.Event, error) {
	if a.calendarStore == nil {
		return calendar.Event{}, errNoCalendar
	}
	e.TimeZone = calendar.ZoneFor(e.StartTime, "", a.personZone())
	return a.calendarStore.Update(a.lifecycle(), id, e, all)
}

// DraftCalendarEvent reads an event from a sentence without saving it. Without a
// model, or when nothing was understood, the sentence is the title and the person
// picks the time.
func (a *App) DraftCalendarEvent(ctx context.Context, text string, now time.Time) calendar.Draft {
	a.learningMu.RLock()
	extractor := a.intentExtractor
	a.learningMu.RUnlock()
	if extractor == nil {
		return calendar.Draft{Title: text}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	result, err := extractor.ExtractEvent(ctx, text, now)
	if err != nil {
		logx.Printf("calendar: quick add: %v", err)
		return calendar.Draft{Title: text}
	}
	return calendar.DraftFromIntent(text, result, now)
}

// ExportCalendar returns every event as an .ics file.
func (a *App) ExportCalendar(ctx context.Context) (string, error) {
	if a.calendarStore == nil {
		return "", errNoCalendar
	}
	events, err := a.calendarStore.All(ctx)
	if err != nil {
		return "", err
	}
	now := time.Now()
	return calendar.ExportICS(events, now, calendar.OwnZoneName(now, a.personZone())), nil
}

// ImportCalendar adds the events of an .ics file that are not in the calendar yet.
func (a *App) ImportCalendar(ctx context.Context, data string) (calendar.ImportResult, error) {
	if a.calendarStore == nil {
		return calendar.ImportResult{}, errNoCalendar
	}
	events, simplified, err := calendar.ParseICS(data, "", a.t("Etkinlik", "Event"))
	if errors.Is(err, calendar.ErrNotICS) {
		return calendar.ImportResult{}, routine.WithText(err, a.t(
			"Bu bir takvim dosyası değil. Diğer takviminden .ics olarak dışa aktardığın dosyayı seç.",
			"This is not a calendar file. Choose the .ics file you exported from your other calendar."))
	}
	if err != nil {
		return calendar.ImportResult{}, fmt.Errorf("read calendar file: %w", err)
	}
	added, err := a.calendarStore.Import(ctx, events)
	if err != nil {
		return calendar.ImportResult{}, err
	}
	return calendar.ImportResult{Added: added, Known: len(events) - added, Simplified: simplified}, nil
}

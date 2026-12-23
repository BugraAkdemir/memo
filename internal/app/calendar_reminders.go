// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"fmt"
	"time"

	"memo/internal/calendar"
	"memo/internal/webserver"
)

var _ webserver.CalendarReminderBridge = (*App)(nil)

// CalendarReminders returns the reminders the person should see now.
func (a *App) CalendarReminders() ([]calendar.DueReminder, error) {
	if a.calendarStore == nil {
		return nil, fmt.Errorf("calendar not initialized")
	}
	return a.calendarStore.DueReminders(a.lifecycle(), time.Now(), a.calendarLeadFn())
}

// AnswerCalendarReminder takes the reminder of the event starting at start away:
// for good, or with a snooze until that much time has passed.
func (a *App) AnswerCalendarReminder(eventID string, start time.Time, snooze time.Duration) error {
	if a.calendarStore == nil {
		return fmt.Errorf("calendar not initialized")
	}
	if snooze > 0 {
		return a.calendarStore.SnoozeReminder(a.lifecycle(), eventID, start, time.Now().Add(snooze))
	}
	return a.calendarStore.DismissReminder(a.lifecycle(), eventID, start)
}

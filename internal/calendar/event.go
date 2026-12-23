// SPDX-License-Identifier: AGPL-3.0-or-later

// Package calendar manages time-bound events extracted from user messages and
// fires reminder notifications via the app event system before they occur.
package calendar

import "time"

// Source identifies how an event was created.
type Source string

const (
	SourceChat     Source = "chat"
	SourceWhatsApp Source = "whatsapp"
	SourceMail     Source = "mail"
	SourceManual   Source = "manual"
	SourceImport   Source = "import" // from an .ics file
)

// Event is a single calendar entry.
type Event struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	StartTime time.Time `json:"start_time"`
	// EndTime of an all-day event is the midnight after its last day.
	EndTime     *time.Time `json:"end_time,omitempty"`
	AllDay      bool       `json:"all_day,omitempty"`
	Description string     `json:"description,omitempty"`
	Source      Source     `json:"source"`
	ContactName string     `json:"contact_name,omitempty"`
	// CreatedAt is when the event was given its time; a reminder that was due
	// before that is not news to anybody.
	CreatedAt    time.Time `json:"created_at"`
	ReminderSent bool      `json:"reminder_sent"`

	// Repeat is set on every event of a series.
	Repeat *Repeat `json:"repeat,omitempty"`
	// SeriesID is set on what List returns for a series: one event per day, each
	// with an id of its own ("<series>@<unix start>"). With that id one event is
	// changed or deleted, with SeriesID all of them.
	SeriesID string `json:"series_id,omitempty"`

	// TimeZone is where the clock of a series or an all-day event is read, see
	// ZoneFor. "" is this computer's own zone.
	TimeZone string `json:"-"`
	// Skipped are the days taken out of a series ("2006-01-02").
	Skipped []string `json:"-"`
	// UID is the event's id in the calendar it was imported from.
	UID string `json:"-"`

	// remindedUntil is the start of the last event of a series that was claimed.
	remindedUntil int64
}

// Draft is an event read from a sentence, for the person to confirm.
type Draft struct {
	Title string `json:"title"`
	// StartTime is nil when no time was understood.
	StartTime *time.Time `json:"start_time,omitempty"`
	// TimeGuessed marks a time the sentence did not name.
	TimeGuessed bool    `json:"time_guessed,omitempty"`
	Repeat      *Repeat `json:"repeat,omitempty"`
}

// ImportResult says what became of the events of an .ics file.
type ImportResult struct {
	Added int `json:"added"`
	// Known were in the calendar already and are left as they are.
	Known int `json:"known"`
	// Simplified repeat in a way Memo cannot; only their first date was added.
	Simplified int `json:"simplified"`
}

// ReminderPayload is the JSON body of a "calendar:reminder" AppEvent.
type ReminderPayload struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	StartTime   string `json:"start_time"` // RFC3339
	MinutesLeft int    `json:"minutes_left"`
}

// AddedPayload is the JSON body of a "calendar:added" AppEvent.
type AddedPayload struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

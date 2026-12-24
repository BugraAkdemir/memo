// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"fmt"
	"time"

	"memo/internal/bysystem"
	"memo/internal/calendar"
	"memo/internal/deskbus"
	"memo/internal/logx"
	"memo/internal/routine"
)

// Memo's window says what is due, and puts it on the desktop when the person looks
// elsewhere (frontend/lib/core/desktop_alert.dart). The Memo of an operating
// system goes on working when the window is closed. Then it says it itself.

const (
	deskNotesEvery = 30 * time.Second
	deskNotesMost  = 3 // new ones at a time
	snoozeFor      = 10 * time.Minute
)

type deskNote struct {
	key string // what it is about, so that it is said once
	deskbus.Message
}

// desk is the part of deskbus.Desktop used here.
type desk interface {
	Connected() bool
	Running(name string) bool
	Show(ctx context.Context, m deskbus.Message) (uint32, error)
	Take(id uint32)
	Close()
}

func (a *App) followDeskNotes(ctx context.Context) {
	if !bysystem.Installed() {
		return
	}
	n := deskNotes{told: map[string]uint32{}, connect: func() (desk, error) {
		return deskbus.Connect(deskbus.Program{Name: "Memo", Icon: "memo", Entry: bysystem.Window})
	}}
	defer n.leave()
	for {
		n.tell(ctx, a.dueDeskNotes())
		select {
		case <-ctx.Done():
			return
		case <-time.After(deskNotesEvery):
		}
	}
}

type deskNotes struct {
	connect func() (desk, error)
	desk    desk              // nil while there is nothing to say
	told    map[string]uint32 // the number of the message, 0 when the window said it
	broken  bool
}

// tell shows what is new in due and takes away what was answered elsewhere.
func (n *deskNotes) tell(ctx context.Context, due []deskNote) {
	open := map[string]bool{}
	for _, d := range due {
		open[d.key] = true
	}
	for key, id := range n.told {
		if !open[key] {
			if id != 0 && n.desk != nil {
				n.desk.Take(id)
			}
			delete(n.told, key)
		}
	}
	said := 0
	for _, d := range due {
		if _, known := n.told[d.key]; known {
			continue
		}
		if said++; said > deskNotesMost {
			break
		}
		id, err := n.say(ctx, d.Message)
		if err != nil {
			// The desktop may still be starting: the next round tries again.
			if !n.broken {
				logx.Printf("desktop: could not show a message: %v", err)
			}
			n.broken = true
			break
		}
		n.told[d.key], n.broken = id, false
	}
	if len(n.told) == 0 {
		n.leave()
	}
}

func (n *deskNotes) say(ctx context.Context, m deskbus.Message) (uint32, error) {
	if n.desk != nil && !n.desk.Connected() {
		n.leave()
	}
	if n.desk == nil {
		d, err := n.connect()
		if err != nil {
			return 0, err
		}
		n.desk = d
	}
	if n.desk.Running(bysystem.Window) {
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return n.desk.Show(ctx, m)
}

func (n *deskNotes) leave() {
	if n.desk != nil {
		n.desk.Close()
		n.desk = nil
	}
}

// dueDeskNotes is what the window would show on a card now.
func (a *App) dueDeskNotes() []deskNote {
	var notes []deskNote
	if a.calendarStore != nil {
		due, err := a.CalendarReminders()
		if err != nil {
			logx.Printf("desktop: reminders: %v", err)
		}
		for _, r := range due {
			notes = append(notes, a.reminderNote(r))
		}
	}
	for _, r := range a.ListRoutines() {
		if r.Notice != "" {
			notes = append(notes, a.routineNote(r))
		}
	}
	return notes
}

func (a *App) reminderNote(r calendar.DueReminder) deskNote {
	title := r.Title
	if title == "" {
		title = a.t("Hatırlatma", "Reminder")
	}
	return deskNote{
		key: fmt.Sprintf("%s@%d", r.ID, r.StartTime.Unix()), // moved to another time it is another one
		Message: deskbus.Message{Title: title, Text: a.reminderWhen(r), Stay: true,
			Choices: []deskbus.Choice{
				{Key: deskbus.Open},
				{Key: "later", Label: a.t("10 dk sonra hatırlat", "Remind me in 10 min")},
				{Key: "done", Label: a.t("Tamam", "OK")},
			},
			Chosen: func(key, token string) {
				var err error
				switch key {
				case "later":
					err = a.AnswerCalendarReminder(r.ID, r.StartTime, snoozeFor)
				case "done":
					err = a.AnswerCalendarReminder(r.ID, r.StartTime, 0)
				default:
					err = bysystem.OpenWindow(token)
				}
				if err != nil {
					logx.Printf("desktop: reminder: %v", err)
				}
			}},
	}
}

func (a *App) reminderWhen(r calendar.DueReminder) string {
	at := r.StartTime.Local().Format("15:04")
	switch {
	case r.AllDay:
		return a.t("Bugün", "Today")
	case r.MinutesLeft > 0:
		return fmt.Sprintf(a.t("%d dk sonra · %s", "In %d min · %s"), r.MinutesLeft, at)
	case r.MinutesLeft > -2:
		return a.t("Şimdi · ", "Now · ") + at
	}
	return a.t("Başladı · ", "Began at ") + at
}

func (a *App) routineNote(r routine.Routine) deskNote {
	title, text := a.t("Rutinin hazır: ", "Your routine is ready: "), r.LastGeneratedContent
	if r.Notice == routine.NoticeFailed {
		title, text = a.t("Rutin çalışamadı: ", "A routine did not work: "), r.LastError
	}
	return deskNote{
		key: fmt.Sprintf("%s@%d@%s", r.ID, r.LastAttemptAt.Unix(), r.Notice), // the next run is news again
		Message: deskbus.Message{Title: title + r.Prompt, Text: text,
			Choices: []deskbus.Choice{{Key: deskbus.Open}, {Key: "done", Label: a.t("Tamam", "OK")}},
			Chosen: func(key, token string) {
				var err error
				if key == "done" {
					err = a.RoutineNoticeSeen(r.ID)
				} else {
					err = bysystem.OpenWindow(token)
				}
				if err != nil {
					logx.Printf("desktop: routine: %v", err)
				}
			}},
	}
}

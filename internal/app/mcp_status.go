// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"time"

	"memo/internal/calendar"
	"memo/internal/mcpserver"
	"memo/internal/memory"
)

// What memo_status and `memo mcp doctor` report (mcpserver.StatusBackend).

func (b mcpBackend) MemoryState(ctx context.Context) mcpserver.MemoryState {
	return b.a.mcpMemoryState(ctx)
}

func (a *App) mcpMemoryState(ctx context.Context) mcpserver.MemoryState {
	st := mcpserver.MemoryState{On: a.GetMemoryEnabled()}
	a.storeMu.RLock()
	defer a.storeMu.RUnlock()
	st.Ready = a.store != nil
	if st.On && st.Ready {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		// Asking for no results only embeds the question: exactly the step
		// that fails when a search has to fall back to words.
		_, err := a.store.RetrieveContext(ctx, memory.ProjectScope(""), "status", 0, 0)
		st.ByMeaning = err == nil
	}
	return st
}

func (b mcpBackend) GroupProblem(ctx context.Context, group string) string {
	a := b.a
	mail := func() bool { return len(a.MailListAccounts()) > 0 }
	whatsApp := func() bool {
		a.waMu.Lock()
		defer a.waMu.Unlock()
		return a.waClient != nil && a.waClient.IsConnected() && a.waClient.IsLoggedIn()
	}
	telegram := func() bool {
		a.tgMu.Lock()
		defer a.tgMu.Unlock()
		return a.tgStore != nil && a.tgStore.Get().Linked()
	}
	switch group {
	case mcpserver.GroupWeb:
		if !a.GetBrowserInstalled(ctx) {
			return "works, but pages that need JavaScript cannot be read: no browser is installed. The user can install one in Memo's settings"
		}
	case mcpserver.GroupMemory:
		if st := a.mcpMemoryState(ctx); !st.On || !st.Ready {
			return st.Describe()
		}
	case mcpserver.GroupCalendar:
		if a.calendarStore == nil {
			return "Memo's calendar did not open; restarting Memo may help"
		}
	case mcpserver.GroupDev, mcpserver.GroupContacts:
		a.twinMu.RLock()
		defer a.twinMu.RUnlock()
		if a.twinStore == nil {
			return "Memo's digital twin did not open; restarting Memo may help"
		}
		if group == mcpserver.GroupDev {
			if p, err := a.twinStore.Preferences(ctx); err == nil && !p.AllowProjectInspection {
				return "project inspection is off. The user can allow it in Memo's digital twin settings"
			}
		}
	case mcpserver.GroupMail:
		if !mail() {
			return "no mail account is connected in Memo"
		}
	case mcpserver.GroupMessages:
		if !whatsApp() {
			return "WhatsApp is not connected in Memo"
		}
	case mcpserver.GroupAsk:
		if len(b.AskModels()) == 0 {
			return "no model is running or configured in Memo"
		}
	case mcpserver.GroupActions:
		if !mail() && !whatsApp() && !telegram() {
			return "only the calendar works: no mail account, WhatsApp or Telegram is connected in Memo"
		}
	}
	return ""
}

// AddCalendarEvent saves an event the user approved.
func (b mcpBackend) AddCalendarEvent(ctx context.Context, e mcpserver.CalendarEntry) (int, error) {
	if !mcpserver.Approved(ctx) {
		return 0, errMCPNotApproved
	}
	if b.a.calendarStore == nil {
		return 0, errMCPNoCalendar
	}
	ev := calendar.Event{Title: e.Title, StartTime: e.Start, Description: e.Description, Source: calendar.SourceManual}
	if !e.End.IsZero() {
		ev.EndTime = &e.End
	}
	if _, err := b.a.calendarStore.Add(ctx, ev); err != nil {
		return 0, err
	}
	b.a.noteFeature("mcp_server")
	return b.a.GetCalendarSettings().ReminderLeadMinutes, nil
}

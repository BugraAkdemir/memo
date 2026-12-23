// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// CalendarEntry is an event an agent adds for the user. A zero End means the
// event has no known end.
type CalendarEntry struct {
	Title       string
	Start, End  time.Time
	Description string
}

// CalendarBackend writes to Memo's calendar.
type CalendarBackend interface {
	// AddCalendarEvent saves the event and returns how many minutes before
	// it Memo reminds the user. It refuses a ctx without the user's approval.
	AddCalendarEvent(ctx context.Context, e CalendarEntry) (reminderMinutes int, err error)
}

var weekdaysTR = [...]string{"Pazar", "Pazartesi", "Salı", "Çarşamba", "Perşembe", "Cuma", "Cumartesi"}

// parseEventTime reads a time the way agents write it; without a zone it is
// the user's local time. A date alone is refused: Memo's calendar has no
// all-day events, and midnight would remind the user in the night.
func parseEventTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.Local(), nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, errors.New("write date and time as YYYY-MM-DDTHH:MM (the user's local time)")
}

func addCalendarEventTool() nativeTool {
	no := false
	return nativeTool{
		tool: mcp.Tool{
			Name: "add_calendar_event",
			Description: "Add an event or a reminder to the user's Memo calendar; Memo reminds the user before it starts, also on their phone. " +
				"Use it when the user asks to be reminded or to put something into the calendar. The user is asked to approve every call.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"title":{"type":"string","description":"Short, one line"},"start":{"type":"string","description":"YYYY-MM-DDTHH:MM in the user's local time"},"end":{"type":"string","description":"YYYY-MM-DDTHH:MM (optional)"},"description":{"type":"string","description":"Details, e.g. a link (optional)"}},"required":["title","start"]}`),
			Annotations: &mcp.ToolAnnotations{DestructiveHint: &no, OpenWorldHint: &no},
		},
		handler: func(b Backend, c Client) mcp.ToolHandler {
			return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				const name = "add_calendar_event"
				// Checked before the user is asked about it.
				if _, err := calendarEntry(orEmpty(req.Params.Arguments)); err != nil {
					return textResult(true, "%s was not run: %v", name, err), nil
				}
				args, refused := askFirst(ctx, b, c, req, name, orEmpty(req.Params.Arguments))
				if refused != nil {
					return refused, nil
				}
				e, err := calendarEntry(args)
				if err != nil {
					return textResult(true, "%s was not run: %v", name, err), nil
				}
				minutes, err := b.AddCalendarEvent(withApproved(ctx), e)
				if err != nil {
					return textResult(true, "the event was not added: %v", err), nil
				}
				return textResult(false, "Added to the user's calendar: %s, %s. Memo reminds them %d minutes before.", e.Title, e.Start.Format("Monday 2006-01-02 15:04"), minutes), nil
			}
		},
	}
}

func calendarEntry(raw json.RawMessage) (CalendarEntry, error) {
	var args struct {
		Title       string `json:"title"`
		Start       string `json:"start"`
		End         string `json:"end"`
		Description string `json:"description"`
	}
	if json.Unmarshal(raw, &args) != nil {
		return CalendarEntry{}, errors.New("title, start, end and description are texts")
	}
	e := CalendarEntry{Title: strings.TrimSpace(args.Title), Description: strings.TrimSpace(args.Description)}
	if e.Title == "" || strings.TrimSpace(args.Start) == "" {
		return CalendarEntry{}, errors.New("title and start are required")
	}
	var err error
	if e.Start, err = parseEventTime(args.Start); err != nil {
		return CalendarEntry{}, err
	}
	if strings.TrimSpace(args.End) != "" {
		if e.End, err = parseEventTime(args.End); err != nil {
			return CalendarEntry{}, err
		}
		if !e.End.After(e.Start) {
			return CalendarEntry{}, errors.New("end must be after start")
		}
	}
	return e, nil
}

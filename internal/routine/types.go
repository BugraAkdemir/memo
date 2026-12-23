// SPDX-License-Identifier: AGPL-3.0-or-later

package routine

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// ContextSourceType names where a routine pulls extra context from before
// asking the LLM to produce its content — the "simple prompt" execution path
// (see Routine.AgentMode) fetches this deterministically in Go rather than
// relying on an unattended LLM tool call to fetch it correctly.
type ContextSourceType string

const (
	ContextNone     ContextSourceType = "none"
	ContextCalendar ContextSourceType = "calendar"
	ContextWhatsApp ContextSourceType = "whatsapp"
	// ContextInsight pre-fetches a time-windowed slice of the user's own
	// conversation memory + mood trend (see internal/app/insight.go) instead
	// of calendar/WhatsApp data — for routines like a weekly self-insight
	// digest ("geçen hafta kendimle ilgili ne fark ettim").
	ContextInsight ContextSourceType = "insight"
	// ContextWebSearch deterministically runs a web search (internal/websearch,
	// the same DuckDuckGo-backed search plain chat's web_search tool uses) and
	// hands the results to the LLM as read-only context — for routines like
	// "her gün 9'da yapay zeka haberlerini getir". This guaranteed, Go-side
	// fetch is kept even now that every routine also gets the full agent/tool
	// pipeline on top (BUG-M6, see internal/app/routine.go's
	// runRoutineGenerate): it's a floor, not a substitute — a baseline that
	// doesn't depend on the model remembering to call web_search itself.
	ContextWebSearch ContextSourceType = "websearch"
)

// Schedule describes when a routine fires. Weekdays is empty for "every day".
type Schedule struct {
	TimeOfDay string         `json:"time_of_day"` // "HH:MM", in UTCOffsetMinutes if set, else backend host local time
	Weekdays  []time.Weekday `json:"weekdays,omitempty"`

	// UTCOffsetMinutes is the client's UTC offset in minutes (e.g. 180 for
	// UTC+3), captured at the moment TimeOfDay was set. ParseFireTime
	// interprets TimeOfDay against this offset instead of the backend host's
	// own local timezone (BUG-M4): without it, a routine created while the
	// user is in a different timezone than wherever the backend process
	// happens to be running (e.g. remote access while traveling) always
	// fired at the *host's* local "HH:MM", not the user's. nil for any
	// routine created before this field existed, or a client that never
	// sends it — ParseFireTime falls back to the previous host-local-time
	// behavior exactly in that case.
	//
	// Deliberately a fixed offset, not a full IANA zone name: it does not
	// self-correct across a DST transition the user's real zone would
	// observe (a routine set in summer stays on summer time through
	// winter) — capturing a real IANA zone would need a platform
	// timezone-name plugin on the Flutter side (device timezone name isn't
	// available from pure Dart), which isn't worth the added dependency for
	// this. Accepted, documented limitation, not silently wrong.
	UTCOffsetMinutes *int `json:"utc_offset_minutes,omitempty"`
}

// ErrInvalid marks a routine that could never fire as specified — returned
// (wrapped) by Validate so a caller can tell "fix your input" from a
// storage failure.
var ErrInvalid = errors.New("routine: invalid")

// WithText returns an error that is kind (ErrInvalid, ErrBusy) and whose text is
// shown to the person as it is.
func WithText(kind error, text string) error { return textError{kind, text} }

type textError struct {
	kind error
	text string
}

func (e textError) Error() string { return e.text }
func (e textError) Unwrap() error { return e.kind }

// Validate reports whether the schedule can fire: TimeOfDay in the exact
// "HH:MM" form ParseFireTime reads, every weekday 0 (Sunday)..6. Without
// this, a routine created with "25:99", "20.00", "8 PM", weekday 9 or no
// time at all was stored as enabled, never fired, and only left a
// "bad schedule" log line on every scheduler tick (found live).
func (s Schedule) Validate() error {
	if _, err := time.Parse("15:04", s.TimeOfDay); err != nil {
		return fmt.Errorf("%w: time_of_day %q is not HH:MM", ErrInvalid, s.TimeOfDay)
	}
	for _, d := range s.Weekdays {
		if d < time.Sunday || d > time.Saturday {
			return fmt.Errorf("%w: weekday %d is not 0 (Sunday) to 6 (Saturday)", ErrInvalid, int(d))
		}
	}
	return nil
}

// Validate reports whether r can run: a valid schedule and a non-empty
// prompt (an empty one runs a turn with nothing to do).
func (r Routine) Validate() error {
	if err := r.Schedule.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(r.Prompt) == "" {
		return fmt.Errorf("%w: prompt is empty", ErrInvalid)
	}
	return nil
}

// FiresOn reports whether the schedule includes the given weekday.
func (s Schedule) FiresOn(day time.Weekday) bool {
	if len(s.Weekdays) == 0 {
		return true
	}
	return slices.Contains(s.Weekdays, day)
}

// ContextSource optionally attaches deterministic context to a routine's
// prompt (today's calendar agenda, a specific WhatsApp chat's recent
// messages, or a web search) without requiring the LLM to call a tool for it
// unattended.
type ContextSource struct {
	Type         ContextSourceType `json:"type"`
	WhatsAppJID  string            `json:"whatsapp_jid,omitempty"`  // the chat that is read, not the one written to
	WhatsAppName string            `json:"whatsapp_name,omitempty"` // display only
	// WebSearchQuery is the query internal/websearch.Search runs when Type is
	// ContextWebSearch — extracted from the routine's own free-text
	// description (e.g. "yapay zeka haberleri" from "her gün yapay zeka
	// haberlerini getir"), not the full Prompt itself, since Prompt is the
	// instruction handed to the LLM alongside the results, not a search
	// query.
	WebSearchQuery string `json:"web_search_query,omitempty"`
}

// Channels says where a routine can send its result besides the app itself.
type Channels struct {
	WhatsApp bool `json:"whatsapp"`
	// WhatsAppSelfJID is the account's own "message yourself" chat.
	WhatsAppSelfJID string `json:"whatsapp_self_jid,omitempty"`
	Telegram        bool   `json:"telegram"`
}

// Limits is what the runs of a routine may not touch, because a chat of the
// account that wrote it may not either: a run comes later, when nobody asks for
// the account any more. The backend sets it, a client cannot take it away.
// Empty for the owner, and for routines from before it existed.
type Limits struct {
	NoMemory   bool `json:"no_memory,omitempty"`
	NoMessages bool `json:"no_messages,omitempty"` // mail, WhatsApp, Telegram, contacts
	NoCalendar bool `json:"no_calendar,omitempty"`
}

// Plus returns what l or o forbids.
func (l Limits) Plus(o Limits) Limits {
	return Limits{NoMemory: l.NoMemory || o.NoMemory, NoMessages: l.NoMessages || o.NoMessages, NoCalendar: l.NoCalendar || o.NoCalendar}
}

// Routine is a single user-defined scheduled automation.
type Routine struct {
	ID              string   `json:"id"`
	CreatedFromText string   `json:"created_from_text"`
	Schedule        Schedule `json:"schedule"`
	Prompt          string   `json:"prompt"`

	// AgentMode is always true for any routine created since BUG-M6 (see
	// internal/app/routine.go's CreateRoutineFromDraft) — every routine runs
	// the full agent/tool pipeline (ContextSource's deterministic pre-fetch
	// still happens on top, unconditionally). The field is kept, rather than
	// removed, for two reasons: routines persisted before BUG-M6 may still
	// have it false, and runRoutineGenerate now deliberately ignores it
	// either way (ignoring stale false values there is what makes the fix
	// retroactive for already-existing routines too); and the create-routine
	// UI (frontend/lib/screens/routines_screen.dart) still reads the
	// extractor's own NeedsAgentMode guess (a separate, draft-only signal,
	// not this field) to decide whether to surface the auto-approve-tools
	// toggle during creation. AutoApproveTools only matters for
	// Medium/Dangerous-DangerLevel tools — no human is present to answer a
	// permission prompt, so those must be granted explicitly at creation time
	// or the run asks over the routine's own delivery channel instead; Safe
	// tools (including web_search) never needed this and always run.
	AgentMode        bool          `json:"agent_mode"`
	AutoApproveTools bool          `json:"auto_approve_tools"`
	ContextSource    ContextSource `json:"context_source"`

	DeliveryWhatsApp  bool   `json:"delivery_whatsapp"`
	WhatsAppTargetJID string `json:"whatsapp_target_jid,omitempty"`
	// WhatsAppTargetName is for display only.
	WhatsAppTargetName string `json:"whatsapp_target_name,omitempty"`
	// WhatsAppTargetSelf marks the target as the account's own "message
	// yourself" chat: only there may Memo write about itself (a permission
	// question, a failure), and only there does a late run still make sense.
	WhatsAppTargetSelf bool `json:"whatsapp_target_self,omitempty"`
	// DeliveryTelegram/TelegramTargetChatID mirror the WhatsApp pair above.
	// Unlike WhatsApp (any contact, human-picked from a chat list),
	// TelegramTargetChatID only ever has one legitimate value — the bot's
	// linked owner (telegram.State.OwnerChatID) — since a Telegram bot has no
	// concept of "other contacts" to pick from. Delivery asks for the owner of
	// that moment (app.routineTelegramTarget): this stored chat can belong to an
	// earlier owner after the bot was linked again.
	DeliveryTelegram     bool  `json:"delivery_telegram"`
	TelegramTargetChatID int64 `json:"telegram_target_chat_id,omitempty"`

	// Language is the UI locale ("tr" or "en") active on the client at the
	// moment this routine was created (frontend's MemoLocale, client-side-only
	// today — the backend otherwise has no notion of language at all). Drives
	// which language the backend uses for its own generated text: the "no
	// events/no messages" context filler and the system prompt handed to the
	// LLM for the non-agent execution path (see internal/app/routine.go). Empty for
	// any routine created before this field existed; callers must treat
	// empty (and any value other than "en") as "tr" — this codebase's
	// default target audience (see AGENTS.md's "Turkish + English mixed
	// user-facing text is intentional" note) — rather than requiring a
	// migration.
	Language string `json:"language,omitempty"`

	Limits Limits `json:"limits,omitzero"`

	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	RunState
}

// RunState is what Memo itself writes down about a routine's runs, as opposed
// to what the person set. An edit from a client never changes it.
type RunState struct {
	// EnabledAt is when the routine was created, last switched on or given
	// other times: earlier fire times do not count (see Routine.since). Zero in
	// routines saved before the field existed.
	EnabledAt time.Time `json:"enabled_at,omitzero"`

	// LastRunDate ("2026-07-17", where the person is) is the last day the
	// routine is done with: it ran, it failed for good, or it was missed.
	LastRunDate string `json:"last_run_date,omitempty"`

	LastGeneratedContent string    `json:"last_generated_content,omitempty"`
	LastGeneratedAt      time.Time `json:"last_generated_at"`
	// SentWhatsApp and SentTelegram mark a channel that already has the last
	// result while the other one failed: the next try leaves it out.
	SentWhatsApp bool `json:"sent_whatsapp,omitempty"`
	SentTelegram bool `json:"sent_telegram,omitempty"`

	// LastError says in words what went wrong with the last run; empty after a
	// run that worked.
	LastError     string    `json:"last_error,omitempty"`
	LastAttemptAt time.Time `json:"last_attempt_at,omitzero"`
	// Attempts counts the failed runs for the fire time on AttemptDay;
	// NextAttemptAt is when the next one is due, zero once it was the last.
	AttemptDay    string    `json:"attempt_day,omitempty"`
	Attempts      int       `json:"attempts,omitempty"`
	NextAttemptAt time.Time `json:"next_attempt_at,omitzero"`
	// MissedAt is the fire time that went by while Memo was not running.
	MissedAt time.Time `json:"missed_at,omitzero"`

	// Notice is what the person has not been told yet; empty once they were.
	Notice Notice `json:"notice,omitempty"`
}

// Notice names something about a routine to show in the app.
type Notice string

const (
	NoticeReady  Notice = "ready"  // there is a result, and no other channel carried it
	NoticeFailed Notice = "failed" // it will not be tried again for this time
)

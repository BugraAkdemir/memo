package twin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// BriefingSettings controls the morning briefing and the pre-meeting note.
// Both are off by default and are built without any model call.
type BriefingSettings struct {
	Morning           bool   `json:"morning"`
	MorningTime       string `json:"morning_time"`
	PreMeeting        bool   `json:"pre_meeting"`
	PreMeetingMinutes int    `json:"pre_meeting_minutes"`
	// Sections lists the built-in sections of the morning briefing. A missing
	// list (nil) means all of them, as before this field existed; an explicit
	// empty list means none (custom items only).
	Sections []string `json:"sections"`
	// Custom are the owner's own items: a title and an instruction.
	Custom []BriefingCustom `json:"custom"`
	// Channels are the places, besides the app itself, the morning briefing is
	// sent to: always the owner's own account on each.
	Channels []string `json:"channels"`
	// NotesToChannels also sends meeting notes and due promises there.
	NotesToChannels bool `json:"notes_to_channels"`
	// MailAccount is the connected mail account the briefing is mailed from, and
	// to (the account's own address). Empty means the first connected account.
	MailAccount string `json:"mail_account"`
	// Model optionally writes the briefing. Empty means no model is called.
	Model BriefingModel `json:"model"`
}

// BriefingCustom is one owner-defined briefing item.
type BriefingCustom struct {
	Title  string `json:"title"`
	Prompt string `json:"prompt"`
}

// BriefingModel is the provider/model pair that writes the briefing.
type BriefingModel struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

// Built-in morning sections and delivery channels the owner can pick from.
var (
	BriefingSectionIDs = []string{"meetings", "overnight", "drafts", "waiting", "promises", "code"}
	BriefingChannelIDs = []string{"telegram", "whatsapp", "mail"}
)

const (
	briefingMaxCustom       = 5
	briefingTitleRunes      = 60
	briefingPromptRunes     = 2000
	briefingCustomItemRunes = 16000
)

// SectionEnabled reports whether a built-in section belongs in the briefing.
func (b BriefingSettings) SectionEnabled(id string) bool {
	if b.Sections == nil {
		return true
	}
	return oneOf(b.Sections, id)
}

func oneOf(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// pickKnown validates ids against the allowed list and drops duplicates,
// keeping the owner's order. A nil list stays nil.
func pickKnown(in, allowed []string, what string) ([]string, error) {
	if in == nil {
		return nil, nil
	}
	out := make([]string, 0, len(in))
	for _, v := range in {
		if !oneOf(allowed, v) {
			return nil, fmt.Errorf("%w: %s", ErrInvalid, what)
		}
		if !oneOf(out, v) {
			out = append(out, v)
		}
	}
	return out, nil
}

// BriefingSection is one headed list of short lines.
//
// Heading is a code the UI translates; Items are language-neutral data (times,
// names, addresses) and Counts maps a state code to a number.
type BriefingSection struct {
	Heading string         `json:"heading"`
	Items   []string       `json:"items"`
	Counts  map[string]int `json:"counts,omitempty"`
	// Label is the owner's own title of a "custom" section; every other heading
	// is a code the UI translates.
	Label string `json:"label,omitempty"`
}

// Briefing is a generated card for the owner: kind "morning" or "meeting".
type Briefing struct {
	Key       string    `json:"key"`
	Kind      string    `json:"kind"`
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"created_at"`
	Read      bool      `json:"read"`
	// Summary is the briefing model's short prose, empty when no model wrote it.
	Summary  string            `json:"summary,omitempty"`
	Sections []BriefingSection `json:"sections"`
}

const (
	briefingKeep     = 30
	briefingMaxItems = 20
	briefingMaxLines = 12
)

func validBriefingSettings(b *BriefingSettings) error {
	if b.MorningTime == "" {
		b.MorningTime = "09:00"
	}
	if b.PreMeetingMinutes == 0 {
		b.PreMeetingMinutes = 15
	}
	// time.Parse("15:04") accepts only exactly hh:mm, so "9am" and "09:00:30" fail.
	if _, err := time.Parse("15:04", b.MorningTime); err != nil {
		return fmt.Errorf("%w: morning time", ErrInvalid)
	}
	if b.PreMeetingMinutes < 5 || b.PreMeetingMinutes > 120 {
		return fmt.Errorf("%w: pre-meeting minutes", ErrInvalid)
	}
	var err error
	if b.Sections, err = pickKnown(b.Sections, BriefingSectionIDs, "briefing section"); err != nil {
		return err
	}
	if b.Channels, err = pickKnown(b.Channels, BriefingChannelIDs, "briefing channel"); err != nil {
		return err
	}
	if len(b.Custom) > briefingMaxCustom {
		return fmt.Errorf("%w: too many custom items", ErrInvalid)
	}
	custom := make([]BriefingCustom, 0, len(b.Custom))
	for _, c := range b.Custom {
		c.Title = strings.TrimSpace(c.Title)
		c.Prompt = strings.TrimSpace(c.Prompt)
		if c.Title == "" && c.Prompt == "" {
			continue // an empty row the editor left behind
		}
		if c.Title == "" || c.Prompt == "" ||
			len([]rune(c.Title)) > briefingTitleRunes || len([]rune(c.Prompt)) > briefingPromptRunes {
			return fmt.Errorf("%w: custom item", ErrInvalid)
		}
		custom = append(custom, c)
	}
	b.Custom = custom
	b.MailAccount = strings.TrimSpace(b.MailAccount)
	if len(b.MailAccount) > 200 {
		return fmt.Errorf("%w: mail account", ErrInvalid)
	}
	b.Model.Provider = strings.TrimSpace(b.Model.Provider)
	b.Model.Model = strings.TrimSpace(b.Model.Model)
	if (b.Model.Provider == "") != (b.Model.Model == "") ||
		len(b.Model.Provider) > 200 || len(b.Model.Model) > 200 {
		return fmt.Errorf("%w: briefing model", ErrInvalid)
	}
	return nil
}

func clampBriefing(b Briefing) Briefing {
	b.Title = truncateRunes(strings.TrimSpace(b.Title), 200)
	b.Summary = truncateRunes(strings.TrimSpace(b.Summary), 2000)
	secs := make([]BriefingSection, 0, briefingMaxLines)
	for _, sec := range b.Sections {
		if len(secs) >= briefingMaxLines {
			break
		}
		maxItemRunes := 400
		if sec.Heading == "custom" {
			maxItemRunes = briefingCustomItemRunes
		}
		items := make([]string, 0, len(sec.Items))
		for _, it := range sec.Items {
			if len(items) >= briefingMaxItems {
				break
			}
			items = append(items, truncateRunes(strings.TrimSpace(it), maxItemRunes))
		}
		secs = append(secs, BriefingSection{Heading: truncateRunes(strings.TrimSpace(sec.Heading), 120), Items: items, Counts: sec.Counts, Label: truncateRunes(strings.TrimSpace(sec.Label), 120)})
	}
	b.Sections = secs
	return b
}

// SaveBriefing stores a briefing once per key and reports whether this call
// created it: a restart or a second scan can never brief the same morning or
// meeting twice. Only the most recent briefingKeep are retained.
func (s *Store) SaveBriefing(ctx context.Context, b Briefing) (bool, error) {
	if strings.TrimSpace(b.Key) == "" || len(b.Key) > 200 || (b.Kind != "morning" && b.Kind != "meeting") {
		return false, ErrInvalid
	}
	if b.CreatedAt.IsZero() {
		b.CreatedAt = time.Now()
	}
	b = clampBriefing(b)
	raw, err := json.Marshal(b)
	if err != nil {
		return false, err
	}
	created := false
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO briefings(key,kind,created_at,payload,read) VALUES(?,?,?,?,0)", b.Key, b.Kind, ts(b.CreatedAt), string(raw))
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return err
		}
		created = n == 1
		if !created {
			return nil
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM briefings WHERE key NOT IN (SELECT key FROM briefings ORDER BY created_at DESC, key DESC LIMIT ?)", briefingKeep); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM briefing_deliveries WHERE key NOT IN (SELECT key FROM briefings)")
		return err
	})
	return created, err
}

// Delivery states of one briefing on one channel. "sending" is claimed before
// the send starts; "uncertain" is a send a restart cut short.
const (
	DeliverySending   = "sending"
	DeliverySent      = "sent"
	DeliveryFailed    = "failed"
	DeliveryBlocked   = "blocked"
	DeliveryUncertain = "uncertain"

	deliveryMaxAttempts = 5
	deliveryRetryAfter  = 5 * time.Minute
)

// ClaimBriefingDelivery reserves a send of a briefing on a channel and reports
// whether the caller may send it now. It is claimed before the send, so a crash
// can never cause a second copy: only a send that is known to have failed is
// retried, at most deliveryMaxAttempts times and not sooner than
// deliveryRetryAfter after the last attempt.
func (s *Store) ClaimBriefingDelivery(ctx context.Context, key, channel string, now time.Time) (bool, error) {
	if !oneOf(BriefingChannelIDs, channel) || strings.TrimSpace(key) == "" {
		return false, ErrInvalid
	}
	won := false
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		var state, at string
		var attempts int
		err := tx.QueryRowContext(ctx, "SELECT state,attempts,updated_at FROM briefing_deliveries WHERE key=? AND channel=?", key, channel).Scan(&state, &attempts, &at)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			_, err = tx.ExecContext(ctx, "INSERT INTO briefing_deliveries(key,channel,state,attempts,updated_at) VALUES(?,?,?,1,?)", key, channel, DeliverySending, ts(now))
			won = err == nil
			return err
		case err != nil:
			return err
		}
		if state != DeliveryFailed || attempts >= deliveryMaxAttempts || now.Sub(parseTS(at)) < deliveryRetryAfter {
			return nil
		}
		_, err = tx.ExecContext(ctx, "UPDATE briefing_deliveries SET state=?,attempts=attempts+1,updated_at=? WHERE key=? AND channel=?", DeliverySending, ts(now), key, channel)
		won = err == nil
		return err
	})
	return won, err
}

// FinishBriefingDelivery records how a claimed send ended: sent, failed (it may
// be retried) or blocked (a guard refused the content, so it is not retried).
func (s *Store) FinishBriefingDelivery(ctx context.Context, key, channel, state string, now time.Time) error {
	if state != DeliverySent && state != DeliveryFailed && state != DeliveryBlocked {
		return ErrInvalid
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE briefing_deliveries SET state=?,updated_at=? WHERE key=? AND channel=? AND state=?", state, ts(now), key, channel, DeliverySending)
		return err
	})
}

// BriefingDeliveries maps each channel a briefing was sent on to its state.
func (s *Store) BriefingDeliveries(ctx context.Context, key string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT channel,state FROM briefing_deliveries WHERE key=?", key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var ch, st string
		if err := rows.Scan(&ch, &st); err != nil {
			return nil, err
		}
		out[ch] = st
	}
	return out, rows.Err()
}

// HasBriefing tells whether a key was already briefed.
func (s *Store) HasBriefing(ctx context.Context, key string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM briefings WHERE key=?", key).Scan(&n)
	return n > 0, err
}

// Briefings lists the newest briefings first.
func (s *Store) Briefings(ctx context.Context, limit int) ([]Briefing, error) {
	if limit <= 0 || limit > briefingKeep {
		limit = briefingKeep
	}
	rows, err := s.db.QueryContext(ctx, "SELECT payload,read FROM briefings ORDER BY created_at DESC, key DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Briefing{}
	for rows.Next() {
		var raw string
		var read bool
		if err := rows.Scan(&raw, &read); err != nil {
			return nil, err
		}
		var b Briefing
		if err := json.Unmarshal([]byte(raw), &b); err != nil {
			return nil, err
		}
		b.Read = read
		if b.Sections == nil {
			b.Sections = []BriefingSection{}
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// MarkBriefingRead records that the owner has seen a briefing.
func (s *Store) MarkBriefingRead(ctx context.Context, key string) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, "UPDATE briefings SET read=1 WHERE key=?", key)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

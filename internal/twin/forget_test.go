package twin

import (
	"context"
	"errors"
	"testing"
	"time"
)

func forgetFixture(t *testing.T) (*Store, map[string]string) {
	t.Helper()
	ctx := context.Background()
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.SavePreferences(ctx, Preferences{Timezone: "UTC", WorkStart: "09:00", WorkEnd: "18:00", Radar: RadarSettings{Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, m := range []Message{
		{Channel: "mail", Account: "one", Address: "ali@example.com", EventID: "1", Body: "SECRET", SentAt: time.Now()},
		{Channel: "mail", Account: "one", Address: "ali@example.com", EventID: "2", Body: "When?", Outgoing: true, SentAt: time.Now()},
		{Channel: "mail", Account: "two", Address: "veli@example.com", EventID: "3", Body: "Hi", SentAt: time.Now()},
		{Channel: "whatsapp", Account: "me", Address: "905551112233", EventID: "4", Body: "Selam", SentAt: time.Now()},
	} {
		if err := s.RecordMessage(ctx, m, m.Address); err != nil {
			t.Fatal(err)
		}
		ids[m.Address], _ = s.Resolve(ctx, Alias{m.Channel, m.Address})
	}
	return s, ids
}

func countRows(t *testing.T, s *Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.db.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func preparedReply(t *testing.T, s *Store, id, contact, account string) Action {
	t.Helper()
	ctx := context.Background()
	// As the engine does it: the contact is not known yet in the first record.
	if ok, err := s.ClaimIncomingAction(ctx, Action{ID: id, Channel: "mail", Account: account, State: "preparing"}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := s.SaveAction(ctx, Action{ID: id, ContactID: contact, Channel: "mail", Account: account, State: "pending", Body: "SECRET draft"}); err != nil {
		t.Fatal(err)
	}
	a, err := s.Action(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestDeleteContactForgetsEverythingAboutThatPersonOnly(t *testing.T) {
	ctx := context.Background()
	s, ids := forgetFixture(t)
	ali, veli := ids["ali@example.com"], ids["veli@example.com"]
	first := preparedReply(t, s, "a1", ali, "one")
	preparedReply(t, s, "v1", veli, "two")
	last := preparedReply(t, s, "a2", ali, "one")
	if ok, err := s.ClaimNotification(ctx, "a1", "pending", "telegram:1"); err != nil || !ok {
		t.Fatal(ok, err)
	}

	kept, err := s.DeleteContact(ctx, ali)
	if err != nil || kept {
		t.Fatal(kept, err)
	}
	if _, err := s.Resolve(ctx, Alias{"mail", "ali@example.com"}); !errors.Is(err, ErrNotFound) {
		t.Fatal("address still known", err)
	}
	for table, query := range map[string]string{
		"messages":      "SELECT COUNT(*) FROM contact_messages WHERE address='ali@example.com'",
		"commitments":   "SELECT COUNT(*) FROM commitments",
		"actions":       "SELECT COUNT(*) FROM pending_autonomous_actions WHERE payload LIKE '%SECRET%' AND id!='v1'",
		"notifications": "SELECT COUNT(*) FROM autonomy_notifications",
	} {
		if n := countRows(t, s, query); n != 0 {
			t.Errorf("%d %s left", n, table)
		}
	}
	list, err := s.Actions(ctx)
	if err != nil || len(list) != 1 || list[0].ID != "v1" {
		t.Fatalf("actions = %+v %v", list, err)
	}
	if n := countRows(t, s, "SELECT COUNT(*) FROM contacts"); n != 2 {
		t.Fatalf("%d other contacts left, want 2", n)
	}
	// "#approve <number>" of the old question must never mean a new reply.
	next := preparedReply(t, s, "v2", veli, "two")
	if next.ApprovalCode == first.ApprovalCode || next.ApprovalCode == last.ApprovalCode {
		t.Fatalf("number %d was given out twice", next.ApprovalCode)
	}
	if _, err := s.DeleteContact(ctx, ali); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestDeleteContactKeepsANeverRuleWithoutTheMessages(t *testing.T) {
	ctx := context.Background()
	s, ids := forgetFixture(t)
	ali := ids["ali@example.com"]
	reply := preparedReply(t, s, "a1", ali, "one")
	// The rule finds the reply although its contact was filled in later.
	if err := s.DenyActionContact(ctx, reply.ID); err != nil {
		t.Fatal(err)
	}
	kept, err := s.DeleteContact(ctx, ali)
	if err != nil || !kept {
		t.Fatal(kept, err)
	}
	if id, err := s.Resolve(ctx, Alias{"mail", "ali@example.com"}); err != nil || id != ali {
		t.Fatal("the rule lost its address", id, err)
	}
	if msgs, err := s.Timeline(ctx, ali, 10); err != nil || len(msgs) != 0 {
		t.Fatal(msgs, err)
	}
}

func TestDeleteContactWaitsForAReplyInProgress(t *testing.T) {
	ctx := context.Background()
	s, ids := forgetFixture(t)
	ali := ids["ali@example.com"]
	if err := s.SaveAction(ctx, Action{ID: "a1", ContactID: ali, Channel: "mail", Account: "one", State: "preparing"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteContact(ctx, ali); !errors.Is(err, ErrContactBusy) {
		t.Fatal(err)
	}
	if msgs, err := s.Timeline(ctx, ali, 10); err != nil || len(msgs) != 2 {
		t.Fatal("half deleted", msgs, err)
	}
}

func TestDeleteHistoryByAccountAndChannel(t *testing.T) {
	ctx := context.Background()
	s, ids := forgetFixture(t)
	preparedReply(t, s, "a1", ids["ali@example.com"], "one")
	preparedReply(t, s, "v1", ids["veli@example.com"], "two")
	if err := s.DeleteHistory(ctx, "mail", "one"); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, "SELECT COUNT(*) FROM contact_messages"); n != 2 {
		t.Fatalf("%d messages left, want those of the other mailbox and WhatsApp", n)
	}
	if n := countRows(t, s, "SELECT COUNT(*) FROM contacts"); n != 2 {
		t.Fatalf("%d contacts left, want 2", n)
	}
	if list, err := s.Actions(ctx); err != nil || len(list) != 1 || list[0].ID != "v1" {
		t.Fatalf("actions = %+v %v", list, err)
	}
	// Somebody with a rule stays, the messages do not.
	if _, err := s.SaveContact(ctx, Contact{ID: ids["veli@example.com"], Name: "Veli", AutonomyPolicy: "draft_only", Aliases: []Alias{{"mail", "veli@example.com"}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteHistory(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, "SELECT COUNT(*) FROM contact_messages"); n != 0 {
		t.Fatalf("%d messages left", n)
	}
	contacts, err := s.Contacts(ctx)
	if err != nil || len(contacts) != 1 || contacts[0].Name != "Veli" {
		t.Fatalf("contacts = %+v %v", contacts, err)
	}
	if list, err := s.Actions(ctx); err != nil || len(list) != 0 {
		t.Fatalf("actions = %+v %v", list, err)
	}
}

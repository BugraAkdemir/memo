package twin

import (
	"context"
	"testing"
)

func TestReplyModelPersistsIndependentlyOfAutonomyPreferences(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.ReplyModel(ctx); err != nil || got.Provider != "" || got.Model != "" {
		t.Fatal(got, err)
	}
	choice := ReplyModel{Provider: "writer", Model: "reply-model"}
	if err = s.SaveReplyModel(ctx, choice); err != nil {
		t.Fatal(err)
	}
	p, err := s.Preferences(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p.Autonomy.Mail = true
	if err = s.SavePreferences(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, err := s.ReplyModel(ctx); err != nil || got != choice {
		t.Fatal(got, err)
	}
	if err = s.SaveReplyModel(ctx, ReplyModel{Provider: "only-half"}); err == nil {
		t.Fatal("incomplete pair accepted")
	}
	if err = s.SaveReplyModel(ctx, ReplyModel{}); err != nil {
		t.Fatal(err)
	}
}

func TestRenameProvider_ReplyAndBriefingModelFollow(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()
	if err := s.RenameProvider(ctx, "old", "new"); err != nil {
		t.Fatalf("nothing saved yet: %v", err)
	}
	p, err := s.Preferences(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p.Briefing.Model = BriefingModel{Provider: "old", Model: "m"}
	if err := s.SavePreferences(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveReplyModel(ctx, ReplyModel{Provider: "untouched", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameProvider(ctx, "old", "new"); err != nil {
		t.Fatal(err)
	}
	if p, err = s.Preferences(ctx); err != nil || p.Briefing.Model != (BriefingModel{Provider: "new", Model: "m"}) {
		t.Errorf("briefing model = %+v, %v", p.Briefing.Model, err)
	}
	if m, err := s.ReplyModel(ctx); err != nil || m.Provider != "untouched" {
		t.Errorf("reply model = %+v, %v", m, err)
	}
}

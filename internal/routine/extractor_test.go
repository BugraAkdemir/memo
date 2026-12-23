// SPDX-License-Identifier: AGPL-3.0-or-later

package routine

import (
	"context"
	"testing"
	"time"
)

func TestExtractor_ParsesCleanJSON(t *testing.T) {
	canned := `{
		"time_of_day": "08:00",
		"weekdays": [],
		"prompt": "bugünkü takvim ajandamı özetle",
		"needs_agent_mode": false,
		"context_source_type": "calendar",
		"whatsapp_chat_hint": "",
		"delivery_whatsapp": true,
		"delivery_telegram": false
	}`
	e := NewExtractor(func(ctx context.Context, system, user string) (string, error) {
		return canned, nil
	})

	d, err := e.Extract(context.Background(), "her sabah 8'de takvimimi özetle", time.Now())
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if d.TimeOfDay != "08:00" {
		t.Errorf("TimeOfDay = %q, want 08:00", d.TimeOfDay)
	}
	if d.ContextSourceType != "calendar" {
		t.Errorf("ContextSourceType = %q, want calendar", d.ContextSourceType)
	}
	if d.NeedsAgentMode {
		t.Error("NeedsAgentMode = true, want false")
	}
}

func TestExtractor_ParsesJSONWrappedInProseAndFences(t *testing.T) {
	canned := "Elbette, işte istenen JSON:\n```json\n" + `{
		"time_of_day": "18:00",
		"weekdays": [1,2,3,4,5],
		"prompt": "git pull at, durumu raporla",
		"needs_agent_mode": true,
		"context_source_type": "none",
		"whatsapp_chat_hint": "",
		"delivery_whatsapp": true,
		"delivery_telegram": false
	}` + "\n```\nUmarım işine yarar!"

	e := NewExtractor(func(ctx context.Context, system, user string) (string, error) {
		return canned, nil
	})

	d, err := e.Extract(context.Background(), "hafta içi her akşam 6'da projeye git pull at", time.Now())
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if !d.NeedsAgentMode {
		t.Error("NeedsAgentMode = false, want true (mentions git pull)")
	}
	if len(d.Weekdays) != 5 {
		t.Errorf("Weekdays = %v, want 5 weekdays", d.Weekdays)
	}
}

// Without a channel the result is shown in the app. WhatsApp used to be the
// default, which a person who never connected it could not even save.
func TestExtractor_NoChannelWhenUnspecified(t *testing.T) {
	canned := `{"time_of_day":"09:00","weekdays":[],"prompt":"x","needs_agent_mode":false,"context_source_type":"none","delivery_whatsapp":false,"delivery_telegram":false}`
	e := NewExtractor(func(ctx context.Context, system, user string) (string, error) {
		return canned, nil
	})

	d, err := e.Extract(context.Background(), "her sabah 9'da bir şey söyle", time.Now())
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if d.DeliveryWhatsApp || d.DeliveryTelegram {
		t.Errorf("whatsapp=%v telegram=%v, want neither when nothing was said", d.DeliveryWhatsApp, d.DeliveryTelegram)
	}
}

// Which chat is read or written to is never the model's to decide.
func TestExtractor_IgnoresChatIdsFromTheModel(t *testing.T) {
	canned := `{"time_of_day":"09:00","weekdays":[],"prompt":"x","context_source_type":"whatsapp","whatsapp_chat_hint":"Aile","whatsapp_source_jid":"1@g.us","whatsapp_source_name":"Aile","whatsapp_target_name":"Aile","not_connected":["telegram"]}`
	e := NewExtractor(func(ctx context.Context, system, user string) (string, error) {
		return canned, nil
	})
	d, err := e.Extract(context.Background(), "aile grubunu özetle", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if d.WhatsAppSourceJID != "" || d.WhatsAppSourceName != "" || d.WhatsAppTargetName != "" || len(d.NotConnected) != 0 {
		t.Errorf("draft = %+v, want no chat ids or names from the model", d)
	}
	if d.WhatsAppChatHint != "Aile" {
		t.Errorf("hint = %q, want Aile", d.WhatsAppChatHint)
	}
}

// TestExtractor_RespectsExplicitTelegramOnly confirms an explicit
// delivery_telegram:true, delivery_whatsapp:false comes back as it was said.
func TestExtractor_RespectsExplicitTelegramOnly(t *testing.T) {
	canned := `{"time_of_day":"09:00","weekdays":[],"prompt":"x","needs_agent_mode":false,"context_source_type":"none","delivery_whatsapp":false,"delivery_telegram":true}`
	e := NewExtractor(func(ctx context.Context, system, user string) (string, error) {
		return canned, nil
	})

	d, err := e.Extract(context.Background(), "telegram'dan söyle", time.Now())
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if d.DeliveryWhatsApp {
		t.Error("expected WhatsApp delivery to stay false when Telegram was explicitly requested")
	}
	if !d.DeliveryTelegram {
		t.Error("expected Telegram delivery to stay true")
	}
}

func TestExtractor_NoJSONInResponse_ReturnsError(t *testing.T) {
	e := NewExtractor(func(ctx context.Context, system, user string) (string, error) {
		return "üzgünüm, bunu anlayamadım", nil
	})
	if _, err := e.Extract(context.Background(), "garip bir istek", time.Now()); err == nil {
		t.Error("expected an error when the LLM response has no JSON object")
	}
}

func TestExtractor_DeciderError_Propagates(t *testing.T) {
	e := NewExtractor(func(ctx context.Context, system, user string) (string, error) {
		return "", errTestDecider
	})
	if _, err := e.Extract(context.Background(), "x", time.Now()); err == nil {
		t.Error("expected the decider's error to propagate")
	}
}

var errTestDecider = &testDeciderErr{}

type testDeciderErr struct{}

func (e *testDeciderErr) Error() string { return "decider boom" }

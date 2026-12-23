// SPDX-License-Identifier: AGPL-3.0-or-later

package routine

import (
	"context"
	"encoding/json"
	"fmt"
	"memo/internal/jsonutil"
	"memo/internal/truncate"
	"time"
)

// Decider abstracts a single LLM call, mirroring internal/intent's Decider
// type so callers (internal/app) can wire it the same way (via a.callLLM).
type Decider func(ctx context.Context, systemPrompt, userPrompt string) (string, error)

// Draft is what free-text routine descriptions get parsed into, before the
// caller (internal/app, which alone knows about WhatsApp chats) resolves
// WhatsAppChatHint into an actual JID and turns this into a Routine.
type Draft struct {
	TimeOfDay         string `json:"time_of_day"`
	Weekdays          []int  `json:"weekdays"` // 0=Sunday..6=Saturday; empty = every day
	Prompt            string `json:"prompt"`
	NeedsAgentMode    bool   `json:"needs_agent_mode"`
	ContextSourceType string `json:"context_source_type"` // "none" | "calendar" | "whatsapp" | "insight" | "websearch"
	WhatsAppChatHint  string `json:"whatsapp_chat_hint,omitempty"`
	WebSearchQuery    string `json:"web_search_query,omitempty"`
	DeliveryWhatsApp  bool   `json:"delivery_whatsapp"`
	DeliveryTelegram  bool   `json:"delivery_telegram"`

	// The rest is never the model's to say: it is found in the real chat list
	// or picked by the person. The chat that is read is not the chat that is
	// written to; when they were one field, a summary of the family group was
	// sent to the family group.
	WhatsAppSourceJID  string `json:"whatsapp_source_jid,omitempty"`
	WhatsAppSourceName string `json:"whatsapp_source_name,omitempty"`
	WhatsAppTargetName string `json:"whatsapp_target_name,omitempty"`
	// NotConnected names the channels that were asked for but cannot be used
	// ("whatsapp", "telegram").
	NotConnected []string `json:"not_connected,omitempty"`

	// Limits comes from the permissions of who creates it, see Limits.
	Limits Limits `json:"-"`
}

// Extractor turns a free-text routine description into a Draft, mirroring
// internal/intent/extractor.go's Extractor/Decider pattern.
type Extractor struct {
	decide Decider
}

// NewExtractor creates an Extractor. decide must not be nil.
func NewExtractor(decide Decider) *Extractor {
	return &Extractor{decide: decide}
}

const extractorSystemPrompt = `Kullanıcının serbest metinle tanımladığı bir "rutin" (zamanlanmış otomatik görev) isteğini analiz et. Kullanıcı ne zaman, ne yapılmasını, nereye gönderilmesini istiyor onu çıkar.

SADECE aşağıdaki şemaya uyan bir JSON nesnesi döndür, başka hiçbir metin, açıklama veya markdown ekleme:
{
  "time_of_day": "HH:MM (24 saat, yerel saat)",
  "weekdays": [0-6 arası tam sayılardan oluşan dizi; 0=Pazar...6=Cumartesi; her gün ise boş dizi []],
  "prompt": "modele verilecek, ne yapılması istendiğini anlatan kısa bir cümle, kullanıcının dilinde",
  "needs_agent_mode": true veya false — kullanıcı bir komut çalıştırma, dosya işlemi veya proje güncelleme gibi bilgisayarda gerçek bir işlem yapılmasını istiyorsa true; sadece bir metin/özet/hatırlatma istiyorsa false,
  "context_source_type": "none", "calendar", "whatsapp", "insight" veya "websearch" — rutin takvim ajandasına mı, belirli bir whatsapp sohbetine mi, kullanıcının kendi geçmiş sohbet hafızası + duygu durumu trendine mi (örn. "kendimle ilgili ne fark ettim" tarzı bir öz-içgörü özeti), yoksa güncel bir web araması sonucuna mı (örn. "yapay zeka haberlerini getir" gibi güncel bilgi istekleri) ihtiyaç duyuyor, yoksa hiçbirine mi,
  "whatsapp_chat_hint": context_source_type "whatsapp" ise mesajları OKUNACAK whatsapp sohbetinin/grubunun adı, kullanıcının yazdığı gibi; değilse boş string,
  "web_search_query": context_source_type "websearch" ise aranacak kısa arama sorgusu (örn. "yapay zeka haberleri"), değilse boş string,
  "delivery_whatsapp": true veya false — kullanıcı sonucun whatsapp'tan gönderilmesini istedi mi,
  "delivery_telegram": true veya false — kullanıcı sonucun telegram'dan gönderilmesini istedi mi
}

Kullanıcı sonucun nereye gönderileceğini söylemediyse ikisi de false olsun: sonuç uygulamanın içinde gösterilir. Bir whatsapp sohbetini okumak, oraya göndermek demek değildir.`

func buildUserPrompt(text string, now time.Time) string {
	return fmt.Sprintf("Şu an: %s, %s\nKullanıcının isteği: %q", now.Format("2006-01-02 15:04"), now.Weekday(), text)
}

// Extract calls the LLM to parse text into a Draft.
func (e *Extractor) Extract(ctx context.Context, text string, now time.Time) (Draft, error) {
	raw, err := e.decide(ctx, extractorSystemPrompt, buildUserPrompt(text, now))
	if err != nil {
		return Draft{}, fmt.Errorf("routine: llm decide: %w", err)
	}

	jsonStr, ok := jsonutil.ExtractBalancedObject(raw)
	if !ok {
		return Draft{}, fmt.Errorf("routine: no JSON object in response: %s", truncate.Text(raw, 200))
	}

	var d Draft
	if err := json.Unmarshal([]byte(jsonStr), &d); err != nil {
		return Draft{}, fmt.Errorf("routine: parse draft: %w", err)
	}
	d.WhatsAppSourceJID, d.WhatsAppSourceName, d.WhatsAppTargetName, d.NotConnected = "", "", "", nil
	return d, nil
}

package app

import (
	"context"
	"errors"
	"strings"

	"memo/internal/config"
	"memo/internal/intent"
	"memo/internal/logx"
	"memo/internal/mail"
	"memo/internal/webserver"
	"memo/internal/whatsapp"
)

// Everything in this file is about one rule: what other people write to the
// person reaches an AI model only when the person switched that on for that
// channel. It is off on a new install and was switched off once for older ones.

var _ webserver.MessageReadingBridge = (*App)(nil)

var errMailNotRead = errors.New("reading incoming mail is switched off")

// mailReadingAllowed reports whether a model may read incoming mail. Reply
// automation cannot work without it, so switching that on includes it.
func (a *App) mailReadingAllowed(ctx context.Context) bool {
	return a.GetMailConfig().ReadIncoming || a.autonomyChannelOn(ctx, "mail")
}

// DeleteMailHistory forgets what the digital twin kept from a mail account.
func (a *App) DeleteMailHistory(ctx context.Context, accountID string) error {
	return a.deleteTwinHistory(ctx, "mail", accountID)
}

// DeleteWhatsAppHistory forgets every stored WhatsApp message: the searchable
// copy on this computer and what the digital twin kept.
func (a *App) DeleteWhatsAppHistory(ctx context.Context) error {
	if err := a.deleteTwinHistory(ctx, "whatsapp", ""); err != nil {
		return err
	}
	a.waMu.Lock()
	store := a.waMsgStore
	a.waMu.Unlock()
	if store == nil {
		return nil
	}
	return store.Clear()
}

// autonomyChannelOn reports whether reply automation is on for a channel.
func (a *App) autonomyChannelOn(ctx context.Context, channel string) bool {
	a.twinMu.RLock()
	defer a.twinMu.RUnlock()
	if a.twinStore == nil {
		return false
	}
	p, err := a.twinStore.Preferences(ctx)
	if err != nil || !p.Autonomy.Enabled {
		return false
	}
	return (channel == "mail" && p.Autonomy.Mail) || (channel == "whatsapp" && p.Autonomy.WhatsApp)
}

// indexIncomingMail is what the mail watcher calls for a mail worth remembering.
// A remembered mail comes up in later chats, so it needs the same consent.
func (a *App) indexIncomingMail(ctx context.Context, account mail.Account, detail *mail.MessageDetail, decision mail.TriageDecision) error {
	if !a.mailReadingAllowed(ctx) {
		return errMailNotRead
	}
	return a.indexMailInMemory(ctx, account, detail, decision)
}

// isPersonalWhatsAppChat reports whether jid is a one-to-one chat: no group, no
// channel, no status update.
func isPersonalWhatsAppChat(jid string) bool {
	return strings.HasSuffix(jid, "@s.whatsapp.net") || strings.HasSuffix(jid, "@lid")
}

// learnFromWhatsApp does what a WhatsApp message is good for besides being an
// answer to Memo: the person's own activity feeds their habits (only when they
// wrote, and it happened), and plans go to the calendar when that is switched on.
func (a *App) learnFromWhatsApp(ctx context.Context, msg whatsapp.Message, ownJIDs []string) {
	if strings.TrimSpace(msg.Text) == "" || !isPersonalWhatsAppChat(msg.ChatJID) {
		return
	}
	if msg.FromMe && a.observerRecorder != nil && a.GetProactiveSettings().Enabled {
		a.observerRecorder.RecordWhatsAppMessage(msg.Text, true, msg.Timestamp)
	}
	a.cfgMu.RLock()
	read := a.cfg != nil && a.cfg.WhatsApp.ExtractPlans
	assistant := a.cfg != nil && a.cfg.WhatsApp.SelfChatAssistant
	a.cfgMu.RUnlock()
	if !read {
		return
	}
	if isSelfChatMessage(msg, ownJIDs) && assistant {
		return // a chat with Memo, which looks for plans itself
	}
	if !msg.FromMe && a.autonomyChannelOn(ctx, "whatsapp") {
		return // reply automation reads it and asks about its plans
	}
	m := intentMessage{Text: msg.Text, Source: intent.SourceWhatsApp, Contact: msg.SenderName, At: msg.Timestamp, Own: msg.FromMe}
	if msg.FromMe {
		m.Contact = ""
	}
	goRecover("whatsAppPlans", func() { a.processIntent(m) })
}

// messageReader names the model that looks for plans (buildLearningDecider),
// "" for the local one.
func (a *App) messageReader() string {
	cfg := a.decisionSettings()
	if cfg.DecisionEnabled && cfg.DecisionModel != "" {
		return strings.Trim(cfg.DecisionProvider+" · "+cfg.DecisionModel, " ·")
	}
	if cfg.SingleModelEnabled && cfg.ModelID != "" {
		return cfg.ModelID
	}
	a.providerMu.RLock()
	name, mgr := a.activeProviderName, a.providerCfgMgr
	a.providerMu.RUnlock()
	if name == "" || mgr == nil {
		return ""
	}
	for _, p := range mgr.GetEnabled() {
		if p.Name == name {
			return strings.Trim(p.Name+" · "+p.Model, " ·")
		}
	}
	return name
}

// MessageReading returns the switches and which model they are about.
func (a *App) MessageReading() webserver.MessageReading {
	out := webserver.MessageReading{}
	a.cfgMu.RLock()
	if a.cfg != nil {
		out.WhatsAppPlans = a.cfg.WhatsApp.ExtractPlans
		out.MailAI = a.cfg.Mail.ReadIncoming
		out.MailMemory = a.cfg.Mail.AutoIndexMemory
		out.Notice = !a.cfg.MessageReadingTold
	}
	a.cfgMu.RUnlock()
	out.WhatsAppReplies = a.autonomyChannelOn(context.Background(), "whatsapp")
	out.MailReplies = a.autonomyChannelOn(context.Background(), "mail")
	out.WhatsAppReader = a.messageReader()
	out.MailReader = out.WhatsAppReader
	a.twinMu.RLock()
	defer a.twinMu.RUnlock()
	if a.twinStore != nil {
		// Sorting out advertising is done by the reply model, when one is chosen.
		if m, err := a.twinStore.ReplyModel(context.Background()); err == nil && m.Model != "" {
			if reply := m.Provider + " · " + m.Model; reply != out.MailReader {
				out.MailReader = strings.TrimPrefix(out.MailReader+", "+reply, ", ")
			}
		}
	}
	return out
}

// UpdateMessageReading changes the switches. Touching one means the person knows
// about them, so the notice goes away as well.
func (a *App) UpdateMessageReading(p webserver.MessageReadingPatch) error {
	if err := a.updateConfig(func(cfg *config.AppConfig) {
		cfg.MessageReadingTold = true
		if p.WhatsAppPlans != nil {
			cfg.WhatsApp.ExtractPlans = *p.WhatsAppPlans
		}
	}); err != nil {
		return err
	}
	if p.MailAI == nil && p.MailMemory == nil {
		return nil
	}
	m := a.GetMailConfig()
	if p.MailAI != nil {
		m.ReadIncoming = *p.MailAI
	}
	if p.MailMemory != nil {
		m.AutoIndexMemory = *p.MailMemory
	}
	return a.UpdateMailConfig(m)
}

// skipMessageReadingNotice runs once at startup. Somebody who has neither
// WhatsApp nor mail connected never had their messages read: they learn about
// the switches where they connect a channel, not from a notice.
func (a *App) skipMessageReadingNotice() {
	a.cfgMu.RLock()
	told := a.cfg == nil || a.cfg.MessageReadingTold
	a.cfgMu.RUnlock()
	if told || len(a.MailListAccounts()) > 0 || a.whatsAppHasStoredSession() {
		return
	}
	if err := a.updateConfig(func(cfg *config.AppConfig) { cfg.MessageReadingTold = true }); err != nil {
		logx.Printf("message reading: %v", err)
	}
}

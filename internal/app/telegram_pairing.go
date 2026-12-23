package app

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"memo/internal/logx"
	"memo/internal/telegram"
)

// A Telegram bot can be written to by anybody who finds it, so the first
// message says nothing about who sent it. Whoever becomes the owner has to send
// a code that is only shown in Memo itself.
const (
	telegramPairingTTL = 10 * time.Minute
	// telegramPairingTries is how many wrong codes are taken before the code is
	// thrown away. A new one is only made when the person asks for it in Memo, so
	// the code cannot be guessed by trying.
	telegramPairingTries = 5
)

var errTelegramAlreadyLinked = errors.New("the Telegram bot already has an owner")

// telegramPairing is the code waiting to be sent to the bot. It lives in memory
// only and is guarded by tgMu.
type telegramPairing struct {
	code    string
	expires time.Time
	wrong   int
}

func (p telegramPairing) valid(now time.Time) bool {
	return p.code != "" && now.Before(p.expires)
}

// TelegramPairingCode returns the code that makes its sender the owner of the
// bot and when it stops working. The current code is returned while it is still
// good; otherwise a new one is made.
func (a *App) TelegramPairingCode() (code string, expires time.Time, err error) {
	a.tgMu.Lock()
	defer a.tgMu.Unlock()
	if a.tgStore == nil || a.tgStore.Get().BotToken == "" {
		return "", time.Time{}, fmt.Errorf("%s", a.t("önce botu bağla", "connect the bot first"))
	}
	if a.tgStore.Get().Linked() {
		return "", time.Time{}, errTelegramAlreadyLinked
	}
	now := time.Now()
	if !a.tgPairing.valid(now) {
		n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
		if err != nil {
			return "", time.Time{}, err
		}
		a.tgPairing = telegramPairing{code: fmt.Sprintf("%06d", n.Int64()), expires: now.Add(telegramPairingTTL)}
	}
	return a.tgPairing.code, a.tgPairing.expires, nil
}

// UnlinkTelegramOwner forgets the owner but keeps the bot, so another account
// can be linked without fetching the token again.
func (a *App) UnlinkTelegramOwner() error {
	a.tgMu.Lock()
	defer a.tgMu.Unlock()
	if a.tgStore == nil {
		return nil
	}
	a.tgStore.SetOwner(0, "")
	a.tgPairing = telegramPairing{}
	a.tgSelfChatSessionID = ""
	return nil
}

// isPrivateTelegramChat reports whether msg was written by one person to the bot
// itself. In a group the chat has its own (negative) id, and everybody in it
// would speak as the owner.
func isPrivateTelegramChat(msg telegram.Message) bool {
	return msg.ChatID > 0 && msg.FromID == msg.ChatID
}

// telegramPairingText returns the code in "123456" or "/start 123456" (what
// Telegram sends when the bot is opened with Memo's link), or "".
func telegramPairingText(text string) string {
	fields := strings.Fields(text)
	if len(fields) == 2 {
		cmd, _, _ := strings.Cut(strings.ToLower(fields[0]), "@")
		if cmd != "/start" {
			return ""
		}
		fields = fields[1:]
	}
	if len(fields) != 1 || len(fields[0]) != 6 || strings.Trim(fields[0], "0123456789") != "" {
		return ""
	}
	return fields[0]
}

// pairTelegramOwner links the sender of msg as the owner when it carries the
// current code. Everybody else gets no answer at all: a reply would tell a
// stranger that the bot is waiting for somebody.
func (a *App) pairTelegramOwner(msg telegram.Message) bool {
	code := telegramPairingText(msg.Text)
	if code == "" || !isPrivateTelegramChat(msg) {
		return false
	}
	a.tgMu.Lock()
	defer a.tgMu.Unlock()
	if a.tgStore == nil || a.tgStore.Get().Linked() || !a.tgPairing.valid(time.Now()) {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(a.tgPairing.code)) != 1 {
		if a.tgPairing.wrong++; a.tgPairing.wrong >= telegramPairingTries {
			a.tgPairing = telegramPairing{}
			logx.Printf("Telegram: too many wrong pairing codes; a new one is needed")
		}
		return false
	}
	a.tgPairing = telegramPairing{}
	a.tgStore.SetOwner(msg.ChatID, msg.FromName)
	logx.Printf("Telegram: owner linked (chat_id=%d)", msg.ChatID)
	return true
}

// welcomeTelegramOwner tells the new owner that the bot is theirs now.
func (a *App) welcomeTelegramOwner(ctx context.Context, chatID int64) {
	sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := a.TelegramSend(sctx, chatID, tgT(tgLang(a.GetUILanguage()), "tg_paired")); err != nil {
		logx.Printf("Telegram: could not confirm the pairing: %v", err)
	}
}

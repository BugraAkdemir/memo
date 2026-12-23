package app

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"memo/internal/api"
	"memo/internal/config"
	"memo/internal/doctext"
	"memo/internal/logx"
	"memo/internal/sessions"
	"memo/internal/truncate"
)

// turnAttachment is the picture or the document a message came with.
type turnAttachment struct {
	name string // as the person called it

	// A picture, held in memory: the only copy written to the disk is the sealed
	// one persistChatImage keeps.
	picture []byte
	mime    string

	// A document: its text, and how much of it the model gets to see.
	text    string
	readPct int
}

func (t *turnAttachment) isPicture() bool { return t.picture != nil }

func (t *turnAttachment) dataURL() string {
	return "data:" + t.mime + ";base64," + base64.StdEncoding.EncodeToString(t.picture)
}

// fitDocument returns the document as the model sees it, cut to maxTokens.
func (t *turnAttachment) fitDocument(maxTokens int) string {
	text, pct := doctext.Cut(t.text, maxTokens*truncate.CharsPerTokenEstimate)
	t.readPct = 0
	if pct < 100 {
		t.readPct = pct
	}
	return sessions.FileBlock(t.name, text, pct)
}

// save writes the person's message with its attachment to the chat and returns
// what routeStream knows the attachment by.
func (t *turnAttachment) save(sm *sessions.Manager, chatID, userMsg string) (imagePath, filePath string) {
	if t.isPicture() {
		stored := persistChatImage(t.name, t.picture)
		if sm != nil {
			sm.AddMessageToSession(chatID, "user", userMsg, stored, "")
		}
		return stored, ""
	}
	if sm != nil {
		sm.AddFileMessageToSession(chatID, userMsg, sessions.AttachedFile{Name: t.name, Text: t.text, ReadPct: t.readPct})
	}
	return "", t.name
}

type documentCtxKey struct{}

// withDocument carries the document of this turn to the places that build the
// prompt. It is not part of the message text: what is looked up in the memory or
// the calendar, and what is remembered, are the person's own words.
func withDocument(ctx context.Context, block string) context.Context {
	return context.WithValue(ctx, documentCtxKey{}, block)
}

func documentFromCtx(ctx context.Context) string {
	block, _ := ctx.Value(documentCtxKey{}).(string)
	return block
}

// withDocumentText returns userMsg followed by the document of this turn, if any.
func withDocumentText(ctx context.Context, userMsg string) string {
	block := documentFromCtx(ctx)
	if block == "" {
		return userMsg
	}
	return sessions.WithFile(userMsg, block)
}

// cautiousWindow is assumed for a model whose window nobody has published: a
// document that is cut early is better than a request the model refuses.
const cautiousWindow = 32 * 1024

// documentTokens is how much of the model's window one document may take: half,
// so that the instructions, the conversation and the answer fit as well.
func (a *App) documentTokens(ctx context.Context) int {
	window := 0
	switch a.GetActiveProvider() {
	case "":
		window = a.localContextWindow()
	case AutoRouteProvider:
		for _, c := range a.autoRouteCandidates(ctx) {
			window = max(window, c.window)
		}
	default:
		window = a.knownContextWindow()
	}
	if window <= 0 {
		window = cautiousWindow
	}
	return min(window, a.contextBudgetTokens()) / 2
}

// SendAttachmentStream sends a message with a picture or a document to chatID, or
// to the open chat when chatID is empty. In Incognito the chat does not matter.
// A chat that a CLI provider answers gets the file handed to that CLI.
func (a *App) SendAttachmentStream(ctx context.Context, chatID, userMsg, name string, data []byte, picture bool) <-chan api.StreamChunk {
	logx.Printf(">> SendAttachmentStream(%s): %d chars with %d bytes (picture=%v)", chatID, len(userMsg), len(data), picture)
	name = attachmentName(name)
	ctx = a.withPrivacyDecided(ctx)
	sm := a.getSessionManager()
	forceAgent := false
	if !isPrivateTurn(ctx) && sm != nil {
		if chatID == "" {
			// Captured once, up front: the turn stays in this chat whatever is
			// opened meanwhile.
			chatID = sm.GetActiveID()
		} else if !sm.SessionExists(chatID) {
			return errStreamChunk(fmt.Sprintf(a.t("sohbet bulunamadı: %s", "chat not found: %s"), chatID))
		}
		if sm.GetCLIProvider(chatID) != "" {
			return a.sendCLITurn(ctx, chatID, userMsg, &cliUpload{name: name, data: append([]byte(nil), data...), picture: picture})
		}
		forceAgent = sm.IsAgentChat(chatID)
	}

	att := &turnAttachment{name: name}
	if picture {
		// The caller may reuse its upload buffer once this returns.
		att.picture = append([]byte{}, data...)
		att.mime = detectMime(name, data)
	} else {
		text, err := doctext.Extract(data)
		if err != nil {
			logx.Printf("attachment (%d bytes): %v", len(data), err)
			return errStreamChunk(a.documentError(name, err))
		}
		att.text = text
	}
	return a.attachmentTurn(ctx, chatID, userMsg, att, forceAgent)
}

// SendMessageWithImageStreamTo is SendMessageStreamTo for a message that comes
// with a picture held in memory — a photo sent over Telegram or WhatsApp. Like
// its text-only sibling it targets chatID explicitly (never the chat open in the
// UI) and forceAgent gives the turn tool access regardless of the global toggle.
//
// The picture reaches the model as an inline data: URL, the same form a picture
// attached in the app takes, which is also what an image-to-image request is
// built from (image_route.go).
func (a *App) SendMessageWithImageStreamTo(ctx context.Context, chatID, userMsg string, imgData []byte, mime string, forceAgent bool) <-chan api.StreamChunk {
	logx.Printf(">> SendMessageWithImageStreamTo(%s): %d chars with a %s picture (%d bytes)", chatID, len(userMsg), mime, len(imgData))

	sm := a.getSessionManager()
	if sm == nil || !sm.SessionExists(chatID) {
		return busyStreamChan(fmt.Sprintf(a.t("sohbet bulunamadı: %s", "chat not found: %s"), chatID))
	}
	if len(imgData) == 0 {
		return busyStreamChan(a.t("⚠️ Görsel boş geldi.", "⚠️ The picture arrived empty."))
	}
	if !strings.HasPrefix(strings.ToLower(mime), "image/") {
		mime = http.DetectContentType(imgData)
	}
	att := &turnAttachment{name: "inbound" + imageExtension(mime), picture: append([]byte{}, imgData...), mime: mime}
	return a.attachmentTurn(ctx, chatID, userMsg, att, forceAgent)
}

// attachmentTurn runs the turn of a message with an attachment: in the private
// conversation, or in chatID behind whatever that chat is still working on.
func (a *App) attachmentTurn(ctx context.Context, chatID, userMsg string, att *turnAttachment, forceAgent bool) <-chan api.StreamChunk {
	if isPrivateTurn(ctx) {
		if !a.streamMu.TryLock() {
			return busyStreamChan(a.busyNotice())
		}
		picture := ""
		if att.isPicture() {
			picture = att.dataURL()
		} else {
			ctx = withDocument(ctx, att.fitDocument(a.documentTokens(ctx)))
		}
		innerCh := a.handleIncognitoStream(ctx, userMsg, picture)
		out := make(chan api.StreamChunk, 128)
		go func() {
			defer close(out)
			defer a.streamMu.Unlock()
			defer recoverPanic("forwardStream")
			forwardStream(ctx, innerCh, out)
		}()
		return out
	}

	start := func(ctx context.Context) <-chan api.StreamChunk {
		release, ok := a.lockAttachmentChatStream(ctx, chatID)
		if !ok {
			return busyStreamChan(a.busyNotice())
		}
		innerCh, ok := a.runLockedAutoRouteSetup(ctx, "attachmentTurn/setup", release, func() <-chan api.StreamChunk {
			return a.sendTurn(ctx, chatID, userMsg, forceAgent, att)
		})
		if !ok {
			return busyStreamChan(a.busyNotice())
		}

		out := make(chan api.StreamChunk, 128)
		go func() {
			defer close(out)
			defer release()
			defer recoverPanic("forwardStream")
			forwardStreamReleasing(ctx, innerCh, out, release)
		}()
		return out
	}
	if a.chatSubAgents != nil {
		return a.queueChatStream(ctx, chatID, start, func() {
			a.recordUnstartedTurn(ctx, chatID, userMsg, func() {
				att.save(a.getSessionManager(), chatID, userMsg)
			})
		})
	}
	return start(ctx)
}

// attachmentName is the name a file is shown and stored under: no folders, no
// line breaks, not endless.
func attachmentName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"|?*`, r) {
			return -1
		}
		return r
	}, name))
	if name == "" || name == "." || name == ".." || name == "/" {
		return "file"
	}
	if r := []rune(name); len(r) > 100 {
		ext := []rune(filepath.Ext(name))
		if len(ext) > 10 {
			ext = nil
		}
		name = string(r[:100-len(ext)]) + string(ext)
	}
	return name
}

// documentErrorMark begins every documentError. Such a text names the person's
// file, and "billing.pdf" or "quota.xls" is no word of a provider: FriendlyError
// and QuotaSignalForError leave it alone.
const documentErrorMark = "📎 "

// documentError says why a document could not be read and what to do instead.
func (a *App) documentError(name string, err error) string {
	switch {
	case errors.Is(err, doctext.ErrNoText):
		return fmt.Sprintf(a.t(
			documentErrorMark+"%s içinde metin yok. Taranmış bir belgeyse sayfaları resim olarak ekle; görsel okuyabilen bir model onları okur.",
			documentErrorMark+"There is no text in %s. If it is a scan, attach its pages as pictures; a model that can see pictures will read them."), name)
	case errors.Is(err, doctext.ErrProtected):
		return fmt.Sprintf(a.t(
			documentErrorMark+"%s parolayla korunuyor. Parolasız bir kopyasını ekle.",
			documentErrorMark+"%s is protected with a password. Attach a copy without one."), name)
	case errors.Is(err, doctext.ErrDamaged):
		return fmt.Sprintf(a.t(
			documentErrorMark+"%s açılamadı, dosya bozuk görünüyor. Yeniden kaydedip tekrar dene.",
			documentErrorMark+"%s could not be opened, the file seems to be damaged. Save it again and retry."), name)
	default:
		return fmt.Sprintf(a.t(
			documentErrorMark+"Memo %s dosyasını okuyamıyor. Okuyabildikleri: PDF, Word (.docx), metin, kod, CSV, JSON, Markdown. Excel dosyasını CSV, sunumu PDF olarak kaydedip ekle.",
			documentErrorMark+"Memo cannot read %s. It reads PDF, Word (.docx), text, code, CSV, JSON and Markdown. Save a spreadsheet as CSV or a presentation as PDF and attach that."), name)
	}
}

// cliUpload is a file for a chat that a CLI provider (Claude Code, Codex)
// answers. The CLI reads files itself, so it is given one on the disk.
type cliUpload struct {
	name    string
	data    []byte
	picture bool
}

// place writes the file into the chat's folder and saves the person's message.
// It returns what the CLI is told, and done, which is called when the job ends.
func (u *cliUpload) place(sm *sessions.Manager, chatID, userMsg string) (prompt string, done func(), err error) {
	dir, err := filepath.Abs(config.DataPath("attachments", chatID))
	if err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	path := filepath.Join(dir, fmt.Sprintf("%d-%s", time.Now().UnixNano(), u.name))
	if err := os.WriteFile(path, u.data, 0o600); err != nil {
		os.Remove(path)
		return "", nil, err
	}
	done = func() {}
	if u.picture {
		// Pictures are kept sealed. This open copy is only for the CLI.
		sm.AddMessageToSession(chatID, "user", userMsg, persistChatImage(u.name, u.data), "")
		done = func() {
			os.Remove(path)
			os.Remove(dir) // only when it is empty
		}
	} else {
		sm.AddFileMessageToSession(chatID, userMsg, sessions.AttachedFile{Name: u.name, Path: path})
	}
	return sessions.WithFile(userMsg, "Attached file: "+path), done, nil
}

// removeAttachments deletes the pictures and files of messages that were just
// deleted. A deleted chat used to leave every photo in it on the disk for good.
// Only files Memo stored itself are touched, and none that another message still
// shows.
func (a *App) removeAttachments(gone []sessions.ChatMessage) {
	sm := a.getSessionManager()
	if sm == nil {
		return
	}
	var used map[string]bool
	dirs := append(imageStoreDirs(), config.DataPath("attachments"))
	for _, msg := range gone {
		for _, path := range []string{msg.ImagePath, msg.FilePath} {
			if path == "" {
				continue
			}
			if used == nil {
				used = sm.FilesInUse()
			}
			if used[path] {
				continue
			}
			real, inside := resolveInside(path, dirs)
			if !inside {
				continue
			}
			if err := os.Remove(real); err != nil && !os.IsNotExist(err) {
				logx.Printf("remove the file of a deleted message: %v", err)
			}
			// The chat's own folder under attachments, once it is empty.
			if msg.FilePath == path {
				os.Remove(filepath.Dir(real))
			}
		}
	}
}

// ─── The older entry points, all on SendAttachmentStream ─────────

// SendMessageWithImageDataStream sends a picture that is already in memory to the
// open chat.
func (a *App) SendMessageWithImageDataStream(ctx context.Context, userMsg string, name string, imgData []byte) <-chan api.StreamChunk {
	return a.SendAttachmentStream(ctx, "", userMsg, name, imgData, true)
}

// SendMessageWithImageStream sends a user message together with an image file.
func (a *App) SendMessageWithImageStream(ctx context.Context, userMsg string, imagePath string) <-chan api.StreamChunk {
	imgData, err := readImageFile(imagePath)
	if err != nil {
		return errStreamChunk("⚠️ Cannot read image: " + err.Error())
	}
	return a.SendAttachmentStream(ctx, "", userMsg, imagePath, imgData, true)
}

// SendMessageWithFileStream attaches a file's content to the message.
func (a *App) SendMessageWithFileStream(ctx context.Context, userMsg string, filePath string) <-chan api.StreamChunk {
	content, err := os.ReadFile(filePath)
	if err != nil {
		return errStreamChunk("⚠️ Cannot read file: " + err.Error())
	}
	return a.SendAttachmentStream(ctx, "", userMsg, filePath, content, false)
}

// SendMessageWithImage sends a vision message (non-streaming).
func (a *App) SendMessageWithImage(userMsg string, imagePath string) string {
	return a.pictureReply(a.SendMessageWithImageStream(context.Background(), userMsg, imagePath))
}

// SendMessageWithImageData is SendMessageWithImage for a picture already in memory.
func (a *App) SendMessageWithImageData(userMsg string, name string, imgData []byte) string {
	return a.pictureReply(a.SendMessageWithImageDataStream(context.Background(), userMsg, name, imgData))
}

func (a *App) pictureReply(ch <-chan api.StreamChunk) string {
	reply := drainToReplyWith(ch, a.FriendlyError)
	// Cosmetic only: finishStream already recorded the raw reply.
	if strings.Contains(reply, "image input is not supported") || strings.Contains(reply, "mmproj") {
		reply = a.t("⚠️ Bu model görsel/resim desteklemiyor. Resim gönderebilmek için vision destekli bir model kullanmalısınız (örn: LLaVA, BakLLaVA, Llama Vision gibi).", "⚠️ This model does not support image input. Use a vision-capable model to send images (e.g. LLaVA, BakLLaVA, Llama Vision).")
	}
	return reply
}

// SendMessageWithFile sends a file-attached message (non-streaming).
func (a *App) SendMessageWithFile(userMsg string, filePath string) string {
	return drainToReplyWith(a.SendMessageWithFileStream(context.Background(), userMsg, filePath), a.FriendlyError)
}

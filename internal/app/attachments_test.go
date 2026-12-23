package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"memo/internal/agent/tools"
	"memo/internal/api"
	"memo/internal/config"
	"memo/internal/doctext"
	"memo/internal/provider"
	"memo/internal/sessions"
)

func lastError(t *testing.T, ch <-chan api.StreamChunk) string {
	t.Helper()
	msg := ""
	for c := range ch {
		if c.Error != "" {
			msg = c.Error
		}
	}
	return msg
}

// A document used to be sent once and forgotten: the second question about it was
// answered without it.
func TestAttachedDocument_IsStillThereForTheNextQuestion(t *testing.T) {
	srv := newPausedProvider(t)
	srv.finish()
	a, sm, chatID := chatAppOn(t, srv.URL)
	sm.NewChat() // the open chat is another one

	readAll(t, a.SendAttachmentStream(context.Background(), chatID, "what does it say?", "folder/kira.txt", []byte("Rent is 12000."), false))
	msgs := sm.GetActiveMessagesForSession(chatID)
	if len(msgs) != 2 || msgs[0].Content != "what does it say?" || msgs[0].FileName != "kira.txt" || msgs[0].FileReadPct != 0 {
		t.Fatalf("saved %+v, want the message with its file name", msgs)
	}
	readAll(t, a.SendMessageStreamTo(context.Background(), chatID, "and the deposit?"))

	srv.requests.mu.Lock()
	defer srv.requests.mu.Unlock()
	withDocument := 0
	for _, body := range srv.requests.bodies {
		if strings.Contains(body, "Rent is 12000.") && strings.Contains(body, "kira.txt") {
			withDocument++
		}
	}
	if withDocument < 2 {
		t.Errorf("%d requests carried the document, want both questions:\n%s", withDocument, strings.Join(srv.requests.bodies, "\n---\n"))
	}
}

func TestAttachedDocument_TooLongIsCutAndSaysSo(t *testing.T) {
	srv := newPausedProvider(t)
	srv.finish()
	a, sm, chatID := chatAppOn(t, srv.URL)
	a.cfg.Llama.MaxContextTokens = 20000

	text := strings.Repeat("satır ş\n", 20000)
	readAll(t, a.SendAttachmentStream(context.Background(), chatID, "", "uzun.txt", []byte(text), false))
	msgs := sm.GetActiveMessagesForSession(chatID)
	if len(msgs) != 2 || msgs[0].FileReadPct < 1 || msgs[0].FileReadPct > 50 {
		t.Fatalf("saved %+v, want how much was read", msgs)
	}
	if !srv.requests.containsAny("The file goes on") {
		t.Error("the model was not told that the document goes on")
	}
	if title := sm.GetTitle(chatID); title == "New Chat" {
		t.Error("a chat that starts with a file alone has no name")
	}
}

func TestAttachedDocument_UnreadableIsRefusedAndSendsNothing(t *testing.T) {
	srv := newPausedProvider(t)
	srv.finish()
	a, sm, chatID := chatAppOn(t, srv.URL)

	got := lastError(t, a.SendAttachmentStream(context.Background(), chatID, "read this", "setup.exe", []byte("MZ\x00\x01\x02\x00"), false))
	if !strings.Contains(got, "setup.exe") || !strings.Contains(got, "PDF") {
		t.Errorf("error = %q, want the file's name and what can be read", got)
	}
	if a.FriendlyError(got) != got {
		t.Errorf("the message is mistaken for a provider error: %q", a.FriendlyError(got))
	}
	if msgs := sm.GetActiveMessagesForSession(chatID); len(msgs) != 0 {
		t.Errorf("a message that was not sent was saved: %+v", msgs)
	}
	if srv.requests.String() != "" {
		t.Error("the bytes of the file went to the model")
	}
}

// The name of a file is not something a provider said.
func TestDocumentError_IsNotMistakenForAProvidersError(t *testing.T) {
	a := &App{cfg: &config.AppConfig{}}
	for _, err := range []error{doctext.ErrNoText, doctext.ErrProtected, doctext.ErrDamaged, doctext.ErrUnsupported} {
		msg := a.documentError("billing quota 429.pdf", err)
		if !strings.Contains(msg, "billing quota 429.pdf") || a.FriendlyError(msg) != msg {
			t.Errorf("%v: %q became %q", err, msg, a.FriendlyError(msg))
		}
		if sig := a.QuotaSignalForError(msg); sig != nil {
			t.Errorf("%v: taken for an empty allowance: %+v", err, sig)
		}
	}
}

func TestAttachedDocument_InIncognitoLeavesNothingBehind(t *testing.T) {
	srv := newPausedProvider(t)
	srv.finish()
	a, sm, chatID := chatAppOn(t, srv.URL)
	a.ToggleIncognito(true)

	readAll(t, a.SendAttachmentStream(context.Background(), chatID, "read this", "secret.txt", []byte("the secret text"), false))
	readAll(t, a.SendMessageStream(context.Background(), "again?"))
	if msgs := sm.GetActiveMessagesForSession(chatID); len(msgs) != 0 {
		t.Errorf("a private document was saved: %+v", msgs)
	}
	srv.requests.mu.Lock()
	defer srv.requests.mu.Unlock()
	var asked []string // without the lookups of what the model can do, which name only the model
	for _, body := range srv.requests.bodies {
		if strings.Contains(body, `"messages"`) || strings.Contains(body, "secret") {
			asked = append(asked, body)
		}
	}
	if len(asked) != 2 || !strings.Contains(asked[1], "the secret text") {
		t.Errorf("want two private questions, the second one with the document, got %d:\n%s", len(asked), strings.Join(asked, "\n---\n"))
	}
}

// In a Claude Code or Codex chat a file used to be answered by the app's own
// provider: another company, and the CLI never saw the file.
func TestAttachment_InACLIChatGoesToTheCLI(t *testing.T) {
	t.Setenv("MEMO_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	a, sm := newTestAppForCLI(t)
	a.lifecycleCtx, a.lifecycleCancel = context.WithCancel(context.Background())
	t.Cleanup(a.lifecycleCancel)
	chatID := sm.NewChat()
	if err := sm.SetCLIProvider(chatID, "claude-code-cli"); err != nil {
		t.Fatal(err)
	}

	// Writes down the message it is called with: its last argument.
	seen := filepath.Join(t.TempDir(), "prompt.txt")
	script := filepath.Join(t.TempDir(), "fake-claude.sh")
	body := "#!/bin/sh\nfor last; do :; done\nprintf '%s' \"$last\" > '" + seen + "'\n" +
		"echo '{\"type\":\"result\",\"session_id\":\"s\",\"is_error\":false,\"result\":\"ok\"}'\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	a.providerCfgMgr.Set(provider.ProviderConfig{
		Type: provider.ProviderClaudeCodeCLI, Name: "claude-code-cli", Model: "x", BaseURL: script, Enabled: true,
	})

	readAll(t, a.SendAttachmentStream(context.Background(), chatID, "explain", "notes.bin", []byte("\x00raw\x00"), false))
	prompt, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	msgs := sm.GetActiveMessagesForSession(chatID)
	if len(msgs) != 2 || msgs[0].FileName != "notes.bin" || !filepath.IsAbs(msgs[0].FilePath) || msgs[1].Role != "assistant" {
		t.Fatalf("saved %+v", msgs)
	}
	if !strings.HasPrefix(string(prompt), "explain") || !strings.Contains(string(prompt), msgs[0].FilePath) {
		t.Errorf("the CLI was asked %q, want the message and the path of the file", prompt)
	}
	if data, err := os.ReadFile(msgs[0].FilePath); err != nil || string(data) != "\x00raw\x00" {
		t.Errorf("the file given to the CLI is not the one that was sent: %q, %v", data, err)
	}

	if err := a.DeleteChat(chatID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(msgs[0].FilePath)); !os.IsNotExist(err) {
		t.Errorf("the file outlived its chat: %v", err)
	}
}

// Deleting a chat with a photo of an ID card has to delete the photo.
// An account that may only chat must not reach Claude Code by attaching a file:
// the route for messages with a file is open to everybody.
func TestAttachment_InACLIChatNeedsTheAgentPermission(t *testing.T) {
	sm, err := sessions.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	chatID := sm.NewChat()
	if err := sm.SetCLIProvider(chatID, "claude-code-cli"); err != nil {
		t.Fatal(err)
	}
	a := &App{cfg: &config.AppConfig{}, sessions: sm, lifecycleCtx: context.Background()}
	ctx := tools.WithAgentAccess(context.Background(), false)
	if msg := lastError(t, a.SendAttachmentStream(ctx, chatID, "delete everything", "a.txt", []byte("x"), false)); msg == "" {
		t.Fatal("the message was accepted")
	}
	if a.IsCLIJobRunning(chatID) || len(sm.GetActiveMessagesForSession(chatID)) != 0 {
		t.Error("the refused message left a job or a message behind")
	}
}

func TestDeletedMessagesTakeTheirPicturesWithThem(t *testing.T) {
	t.Setenv("MEMO_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	sm, err := sessions.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &App{sessions: sm}
	outside := filepath.Join(t.TempDir(), "holiday.png")
	if err := os.WriteFile(outside, fakePNG("MINE"), 0o600); err != nil {
		t.Fatal(err)
	}
	first := persistChatImage("a.png", fakePNG("ONE"))
	shared := persistChatImage("b.png", fakePNG("TWO"))
	doomed, other := sm.NewChat(), sm.NewChat()
	sm.AddMessageToSession(doomed, "user", "", first, "")
	sm.AddMessageToSession(doomed, "user", "", shared, "")
	sm.AddMessageToSession(doomed, "user", "", outside, "")
	sm.AddMessageToSession(other, "user", "", shared, "")

	if err := a.DeleteChat(doomed); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Errorf("the picture of the deleted chat is still on the disk: %v", err)
	}
	if _, err := os.Stat(shared); err != nil {
		t.Errorf("a picture another chat shows was deleted: %v", err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("a file that is not Memo's was deleted: %v", err)
	}
	if err := a.DeleteMessageInChat(other, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(shared); !os.IsNotExist(err) {
		t.Errorf("the last message with the picture is gone, the picture is not: %v", err)
	}
}

func TestAttachmentName(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"report.pdf", "report.pdf"},
		{"../../etc/passwd", "passwd"},
		{`C:\Users\ada\kira.docx`, "kira.docx"},
		{"a\nb.txt", "ab.txt"},
		{"", "file"},
		{"..", "file"},
		{strings.Repeat("ş", 200) + ".txt", strings.Repeat("ş", 96) + ".txt"},
	} {
		if got := attachmentName(c.in); got != c.want {
			t.Errorf("attachmentName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

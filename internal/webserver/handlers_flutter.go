package webserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"memo/internal/agent"
	"memo/internal/agentcli"
	"memo/internal/api"
	"memo/internal/apierr"
	"memo/internal/browserengine"
	"memo/internal/config"
	"memo/internal/livemode"
	"memo/internal/logx"
	"memo/internal/memory"
	"memo/internal/models"
	"memo/internal/orchestra"
	"memo/internal/provider"
	"memo/internal/sessions"
	"memo/internal/shutdown"
	"memo/internal/stt"
	"memo/internal/taskloop"
	"memo/internal/tts"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ─── Chat Streaming (SSE) ───────────────────────────────────────

func (s *Server) handleSendStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "not available", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		Message string `json:"message"`
		// ChatID is optional (PLAN_chatid_refactor.md Faz 4) — a caller that
		// knows which chat it's actually talking to (Flutter's currently
		// open chat, internal/replcli's own session) should send it so the
		// message lands there regardless of which chat the backend considers
		// globally "active" at the moment the request is handled. Omitted
		// for backward compatibility with older clients, which fall back to
		// the previous implicit-active-chat behavior.
		ChatID string `json:"chat_id"`
		// Options are this client's own settings for this one request (the
		// terminal REPL sends them; the desktop app does not). They never
		// change a backend-wide flag, so two clients on one backend cannot
		// disturb each other — see agent.ClientOptions.
		Options *struct {
			AutoPermission *bool `json:"auto_permission"`
			WebTools       *bool `json:"web_tools"`
		} `json:"options"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	// An empty or whitespace-only message used to go through: it was saved
	// as an empty user bubble and spent a full LLM turn answering nothing
	// (found live). Attachments go through /api/send_file*, not here.
	if strings.TrimSpace(req.Message) == "" {
		http.Error(w, "message is empty", http.StatusBadRequest)
		return
	}
	if !s.memoryCommandAllowed(r, req.Message) {
		http.Error(w, "forbidden: missing permission", http.StatusForbidden)
		return
	}

	// Set headers for SSE
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Transfer-Encoding", "chunked")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	ctx, private, finish := s.beginChatTurn(r, req.ChatID)
	ctx = agent.WithPermissionWait(ctx, chatPermissionWait)
	if req.Options != nil {
		if !s.mayDecideForItself(r) {
			req.Options.AutoPermission = nil
		}
		ctx = agent.WithClientOptions(ctx, agent.ClientOptions{
			AutoPermission: req.Options.AutoPermission,
			NoWebTools:     req.Options.WebTools != nil && !*req.Options.WebTools,
		})
	}
	var ch <-chan api.StreamChunk
	// Incognito is a client-facing mode, so it is honoured here rather than
	// inside SendMessageStreamTo (which task-list workers and the
	// WhatsApp/Telegram bridges also use, and which a global UI toggle must
	// not reroute). Only SendMessageStream checks it: the chat_id path
	// used to go straight to the chat, so with incognito on every message
	// the app sent — the Flutter client always sends chat_id — was written
	// to the chat's history on disk and the model saw that chat's full
	// context (found live).
	if req.ChatID != "" && !private {
		ch = s.fullBridge.SendMessageStreamTo(ctx, req.ChatID, req.Message)
	} else {
		ch = s.fullBridge.SendMessageStream(ctx, req.Message)
	}
	s.streamChatTurn(w, r, flusher, s.withQuotaSignals(ctx, ch), finish)
}

// withQuotaSignals passes a chat stream through unchanged except for two
// inserted marker chunks:
//
//   - just before an error chunk, a "quota_exhausted" marker when that error is
//     the allowance running out — so the app can show a card with the refill time
//     and offer to continue by itself afterwards;
//   - just before a clean terminal chunk, a "quota_low" marker when little is
//     left (once per allowance window).
//
// It sits here, at the one place every chat turn's chunks pass, rather than in
// the nine branches that turn a provider error into a chunk. A marker carries
// JSON and is never reply text; a client that does not know the marker ignores it.
func (s *Server) withQuotaSignals(ctx context.Context, ch <-chan api.StreamChunk) <-chan api.StreamChunk {
	if s.fullBridge == nil || ch == nil {
		return ch
	}
	s.fullBridge.WarmQuota()
	out := make(chan api.StreamChunk, 128)
	go func() {
		defer close(out)
		// Read to the end whatever happens: a stopped turn still saves itself
		// before it closes ch, and closing the app waits for that.
		send := func(c api.StreamChunk) {
			select {
			case out <- c:
				return
			default:
			}
			select {
			case out <- c:
			case <-ctx.Done():
			}
		}
		for c := range ch {
			var sig *models.QuotaSignal
			marker := ""
			switch {
			case c.Error != "":
				if sig = s.fullBridge.QuotaSignalForError(c.Error); sig != nil {
					marker = models.QuotaExhaustedMarker
				}
			case c.Done:
				if sig = s.fullBridge.QuotaLowSignal(); sig != nil {
					marker = models.QuotaLowMarker
				}
			}
			if sig != nil {
				if b, err := json.Marshal(sig); err == nil {
					send(api.StreamChunk{FinishReason: marker, Content: string(b)})
				}
			}
			// Classified above on the raw text (the quota card needs the vendor's own
			// wording and reset time); what the person reads is the friendly one.
			if c.Error != "" {
				c.Error = s.fullBridge.FriendlyError(c.Error)
			}
			send(c)
		}
	}()
	return out
}

// withFriendlyErrors is withQuotaSignals' error half for the streams that carry
// no quota markers (the WhatsApp chat stream, the CLI-provider stream): a failure
// reaches the client as a sentence a person can act on, not a vendor status line.
func (s *Server) withFriendlyErrors(ctx context.Context, ch <-chan api.StreamChunk) <-chan api.StreamChunk {
	if s.fullBridge == nil || ch == nil {
		return ch
	}
	out := make(chan api.StreamChunk, 128)
	go func() {
		defer close(out)
		for c := range ch {
			if c.Error != "" {
				c.Error = s.fullBridge.FriendlyError(c.Error)
			}
			select {
			case out <- c:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out
}

// streamSSE drains ch, writing each chunk to w as an SSE `data: {...}` line
// until ch closes or a Done:true chunk is written, preferring delivery of an
// already-ready chunk over honoring ctx cancellation. A plain
// `select { case <-ctx.Done(): return; case chunk, ok := <-ch: ... }` lets
// Go's random tie-breaking between simultaneously-ready select cases silently
// drop a chunk — including the final Done:true one — if ctx becomes Done at
// the exact moment ch also has a value ready. The Flutter client then never
// sees a `"done":true` line, so its "sending" UI state (the stop-button icon)
// stays stuck forever even though the backend finished the turn cleanly (see
// the matching fix on trySend/recvChunk in internal/app/llm.go and
// forwardStream in internal/app/chat.go — this is the outermost, last-hop
// layer of the same bug).
// sseHeartbeatInterval is how long streamSSE lets a stream stay silent before
// it writes a heartbeat chunk. A var only so tests don't have to wait.
var sseHeartbeatInterval = 10 * time.Second

// heartbeatFinishReason marks a chunk that carries nothing but "the backend
// is alive and this turn is still running". Its Content is always empty, so
// a client that doesn't know the marker (an older app, the REPL) folds an
// empty string into its reply and is unaffected.
const heartbeatFinishReason = "heartbeat"

// streamSSE forwards ch to the client as SSE, and writes a heartbeat chunk
// whenever the stream has been silent for sseHeartbeatInterval.
//
// Without it a turn could legitimately send nothing for minutes: every model
// call in agent mode is a single non-streaming request (a reasoning model on
// a long context takes 30s–3min), a tool can run for up to two minutes, and
// a slow local model can prefill a long session for minutes before its first
// token. Measured live against a fake provider: the client received nothing
// at all for the full length of each model call. The app had no way to tell
// "still working" from "dead", and its 300s idle guard fired on turns the
// backend was still happily running.
func streamSSE(ctx context.Context, w http.ResponseWriter, flusher http.Flusher, ch <-chan api.StreamChunk) {
	ticker := time.NewTicker(sseHeartbeatInterval)
	defer ticker.Stop()
	lastWrite := time.Now()
	write := func(chunk api.StreamChunk) bool {
		lastWrite = time.Now()
		return writeSSEChunk(w, flusher, chunk)
	}
	for {
		select {
		case chunk, ok := <-ch:
			if !ok {
				return
			}
			if write(chunk) {
				return
			}
			continue
		default:
		}
		select {
		case <-ctx.Done():
			return
		case chunk, ok := <-ch:
			if !ok {
				return
			}
			if write(chunk) {
				return
			}
		case <-ticker.C:
			if time.Since(lastWrite) >= sseHeartbeatInterval {
				write(api.StreamChunk{FinishReason: heartbeatFinishReason})
			}
		}
	}
}

func writeSSEChunk(w http.ResponseWriter, flusher http.Flusher, chunk api.StreamChunk) bool {
	data, err := json.Marshal(chunk)
	if err != nil {
		return false
	}
	fmt.Fprintf(w, "data: %s\n\n", string(data))
	flusher.Flush()
	return chunk.Done
}

// maxUploadBytes bounds a file upload read into memory (the multipart parser's own
// limit is the same 50 MB).
const maxUploadBytes = 50 << 20

// imageDataStreamSender is implemented by bridges that can take a picture from
// memory (App does); a bridge that cannot is given a temp file as before.
type imageDataStreamSender interface {
	SendMessageWithImageDataStream(ctx context.Context, userMsg, name string, data []byte) <-chan api.StreamChunk
}

// attachmentSender is implemented by bridges that take any upload from memory, for
// a chat named by the client (App does). Without a chat id a picture sent in one
// chat ended up in whichever chat another device had opened last.
type attachmentSender interface {
	SendAttachmentStream(ctx context.Context, chatID, userMsg, name string, data []byte, picture bool) <-chan api.StreamChunk
}

func (s *Server) handleSendFileStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "not available", http.StatusMethodNotAllowed)
		return
	}

	err := r.ParseMultipartForm(50 << 20)
	if err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}

	msg := r.FormValue("message")
	chatID := r.FormValue("chat_id") // optional, as in /api/send/stream

	file, header, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "missing file", http.StatusBadRequest)
		return
	}
	defer file.Close()

	// The upload is read into memory first. A picture is handed to the bridge from
	// there (below) and never written to the OS temp directory in the clear; only
	// other files, which the bridge reads from a path, get a temp file.
	content, err := io.ReadAll(io.LimitReader(file, maxUploadBytes+1))
	if err != nil {
		http.Error(w, "copy error", http.StatusInternalServerError)
		return
	}
	if len(content) > maxUploadBytes {
		http.Error(w, "the file is larger than 50 MB", http.StatusRequestEntityTooLarge)
		return
	}

	// detectIsImageBytes sniffs actual file content rather than trusting the
	// client-supplied Content-Type header (the non-streaming handleSendFile
	// in server.go already does this) — a header alone lets a client label
	// any file "image/png" and have it routed into the vision pipeline
	// regardless of its actual content.
	isImage := detectIsImageBytes(content, header.Filename)

	sender, takesUploads := s.fullBridge.(attachmentSender)
	imageSender, canSendInMemory := s.fullBridge.(imageDataStreamSender)
	inMemory := takesUploads || isImage && canSendInMemory

	tmpFilePath := ""
	if !inMemory {
		tmpFile, err := os.CreateTemp("", "memo_web_*_"+filepath.Base(header.Filename))
		if err != nil {
			http.Error(w, "tmp error", http.StatusInternalServerError)
			return
		}
		tmpFilePath = tmpFile.Name()
		defer os.Remove(tmpFilePath)
		_, werr := tmpFile.Write(content)
		cerr := tmpFile.Close()
		if werr != nil || cerr != nil {
			http.Error(w, "copy error", http.StatusInternalServerError)
			return
		}
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Transfer-Encoding", "chunked")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	// A long document takes a while to read: the client knows by now that its
	// upload has arrived.
	flusher.Flush()

	ctx, _, finish := s.beginChatTurn(r, chatID)
	ctx = agent.WithPermissionWait(ctx, chatPermissionWait)
	var ch <-chan api.StreamChunk
	if takesUploads {
		ch = sender.SendAttachmentStream(ctx, chatID, msg, header.Filename, content, isImage)
	} else if inMemory {
		ch = imageSender.SendMessageWithImageDataStream(ctx, msg, header.Filename, content)
	} else if isImage {
		ch = s.fullBridge.SendMessageWithImageStream(ctx, msg, tmpFilePath)
	} else {
		ch = s.fullBridge.SendMessageWithFileStream(ctx, msg, tmpFilePath)
	}

	s.streamChatTurn(w, r, flusher, s.withQuotaSignals(ctx, ch), finish)
}

// ─── Backup / Restore (.memo) ─────────────────────────────────────────────────

type encryptedBackupBridge interface {
	ExportEncryptedData(bool, string) ([]byte, error)
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil || (r.Method != http.MethodGet && r.Method != http.MethodPost) {
		http.Error(w, "GET or POST only", 405)
		return
	}
	var data []byte
	var err error
	if r.Method == http.MethodPost {
		var req struct {
			IncludeModels bool   `json:"include_models"`
			Password      string `json:"password"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req) != nil {
			http.Error(w, "invalid backup request", 400)
			return
		}
		bridge, ok := s.fullBridge.(encryptedBackupBridge)
		if !ok {
			http.Error(w, "encrypted backup unavailable", 501)
			return
		}
		data, err = bridge.ExportEncryptedData(req.IncludeModels, req.Password)
	} else {
		data, err = s.fullBridge.ExportData(r.URL.Query().Get("include_models") == "true")
	}
	if err != nil {
		writeAPIError(w, apiErrorStatus(err, http.StatusInternalServerError), err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", "attachment; filename=memo_backup.memo")
	w.Write(data)
}

// handleImport replaces the person's data with a .memo file. ?without_copy=1
// goes on although no copy of the current data can be made (the first try
// answered safety_copy_failed and the person decided to go on).
func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", 405)
		return
	}
	defer r.Body.Close()
	var req struct {
		Data     []byte `json:"data"`
		Password string `json:"password"`
	}
	var err error
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		err = json.NewDecoder(r.Body).Decode(&req)
	} else {
		req.Data, err = io.ReadAll(r.Body)
	}
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeAPIError(w, http.StatusRequestEntityTooLarge, apierr.New(apierr.BackupTooLarge, err))
			return
		}
		http.Error(w, "invalid backup request", 400)
		return
	}
	if err := s.fullBridge.RestoreBackup(req.Data, req.Password, r.URL.Query().Get("without_copy") == "1"); err != nil {
		writeAPIError(w, apiErrorStatus(err, http.StatusInternalServerError), err)
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

// handleBackups lists the copies Memo keeps in its data folder and tells how
// the daily one is doing; PUT {"auto": false} switches that one off.
func (s *Server) handleBackups(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPut:
		var req struct {
			Auto *bool `json:"auto"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Auto == nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.SetAutoBackup(*req.Auto); err != nil {
			writeAPIError(w, http.StatusInternalServerError, err)
			return
		}
	default:
		http.Error(w, "GET or PUT", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, map[string]any{
		"backups": s.fullBridge.ListBackupCopies(),
		"auto":    s.fullBridge.GetAutoBackup(),
	})
}

// handleBackupRestore puts one of those copies back.
func (s *Server) handleBackupRestore(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Name        string `json:"name"`
		WithoutCopy bool   `json:"without_copy"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if err := s.fullBridge.RestoreBackupCopy(req.Name, req.WithoutCopy); err != nil {
		writeAPIError(w, apiErrorStatus(err, http.StatusInternalServerError), err)
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

func (s *Server) handleWipe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if err := s.fullBridge.WipeAllData(); err != nil {
		writeAPIError(w, apiErrorStatus(err, http.StatusInternalServerError), err)
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

// ─── CLI / Uninstall ─────────────────────────────────────────────

func (s *Server) handleCLIRemove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if err := s.fullBridge.RemoveCLI(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

func (s *Server) handleCLIReinstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if err := s.fullBridge.ReinstallCLI(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

func (s *Server) handleUninstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		KeepMemory bool `json:"keep_memory"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	backup, err := s.fullBridge.UninstallMemo(req.KeepMemory)
	if err != nil {
		writeWordedError(w, err)
		return
	}
	writeJSON(w, map[string]string{"status": "ok", "memory_backup": backup})
}

// ─── System Prompt ──────────────────────────────────────────────

func (s *Server) handleSystemPrompt(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]string{"prompt": s.fullBridge.GetSystemPrompt()})
	case http.MethodPut:
		var req struct {
			Prompt string `json:"prompt"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.SetSystemPrompt(req.Prompt); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET or PUT", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleResetSystemPrompt(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if err := s.fullBridge.ResetSystemPrompt(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

// ─── Code Mode sub-mode prompts ─────────────────────────────────

var validCodeSubModePromptModes = map[string]bool{"plan": true, "auto": true, "build": true}

func (s *Server) handleCodeSubModePrompt(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		subMode := r.URL.Query().Get("sub_mode")
		if !validCodeSubModePromptModes[subMode] {
			http.Error(w, "sub_mode must be plan, auto, or build", http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]string{"prompt": s.fullBridge.GetCodeSubModePrompt(subMode)})
	case http.MethodPost:
		var req struct {
			SubMode string `json:"sub_mode"`
			Prompt  string `json:"prompt"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if !validCodeSubModePromptModes[req.SubMode] {
			http.Error(w, "sub_mode must be plan, auto, or build", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.SetCodeSubModePrompt(req.SubMode, req.Prompt); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleResetCodeSubModePrompt(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		SubMode string `json:"sub_mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if !validCodeSubModePromptModes[req.SubMode] {
		http.Error(w, "sub_mode must be plan, auto, or build", http.StatusBadRequest)
		return
	}
	if err := s.fullBridge.ResetCodeSubModePrompt(req.SubMode); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

// ─── Minimal Mode ───────────────────────────────────────────────
//
// When on, identity/persona/mood/web-search prompt injection is disabled
// entirely — only memory context (if separately enabled) still reaches
// the model. For a tight local-model context budget.

func (s *Server) handleMinimalMode(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]bool{"enabled": s.fullBridge.GetMinimalMode()})
	case http.MethodPut:
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.SetMinimalMode(req.Enabled); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET or PUT", http.StatusMethodNotAllowed)
	}
}

// ─── UI Language ────────────────────────────────────────────────
//
// The backend has no display language of its own — this exists purely so a
// second client with no SharedPreferences of its own (the terminal REPL,
// internal/replcli) can follow whatever language the Flutter GUI's own
// locale toggle (frontend/lib/core/l10n.dart) is set to, instead of always
// defaulting to Turkish. The GUI writes this whenever its own toggle
// changes; it never needs to read it back (SharedPreferences is already its
// source of truth).

func (s *Server) handleUILanguage(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]string{"language": s.fullBridge.GetUILanguage()})
	case http.MethodPut:
		var req struct {
			Language string `json:"language"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if req.Language != "tr" && req.Language != "en" {
			http.Error(w, `language must be "tr" or "en"`, http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.SetUILanguage(req.Language); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET or PUT", http.StatusMethodNotAllowed)
	}
}

// handleMinimalModeOverrides gets/sets the four granular Minimal Mode
// overrides (Settings' "keep X on even in Minimal Mode" dropdown) — each
// only has any effect while Minimal Mode itself is on, see
// app.MinimalModeOverrides's doc comment.
func (s *Server) handleMinimalModeOverrides(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		persona, capabilities, passive, proactive := s.fullBridge.GetMinimalModeOverrides()
		writeJSON(w, map[string]bool{
			"keep_persona":      persona,
			"keep_capabilities": capabilities,
			"keep_passive":      passive,
			"keep_proactive":    proactive,
		})
	case http.MethodPut:
		var req struct {
			KeepPersona      bool `json:"keep_persona"`
			KeepCapabilities bool `json:"keep_capabilities"`
			KeepPassive      bool `json:"keep_passive"`
			KeepProactive    bool `json:"keep_proactive"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.SetMinimalModeOverrides(req.KeepPersona, req.KeepCapabilities, req.KeepPassive, req.KeepProactive); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET or PUT", http.StatusMethodNotAllowed)
	}
}

// ─── Incognito Prompt ───────────────────────────────────────────

func (s *Server) handleIncognitoPrompt(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]string{"prompt": s.fullBridge.GetIncognitoPrompt()})
	case http.MethodPut:
		var req struct {
			Prompt string `json:"prompt"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.SetIncognitoPrompt(req.Prompt); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET or PUT", http.StatusMethodNotAllowed)
	}
}

// ─── Memory ─────────────────────────────────────────────────────

func (s *Server) handleMemoryFiles(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		files := s.fullBridge.ListMemoryFiles()
		if files == nil {
			writeJSON(w, []struct{}{})
			return
		}
		writeJSON(w, files)
	case http.MethodDelete:
		var req struct {
			Path string `json:"path"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.DeleteMemoryFile(req.Path); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET or DELETE", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAgentUndo(w http.ResponseWriter, r *http.Request) {
	if (r.Method != http.MethodPost && r.Method != http.MethodGet) || s.fullBridge == nil {
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
		return
	}
	var (
		info agent.UndoInfo
		err  error
	)
	if r.Method == http.MethodGet {
		info, err = s.fullBridge.PeekAgentUndo(r.URL.Query().Get("chat_id"))
	} else {
		var req struct {
			ChatID   string `json:"chat_id"`
			ID       string `json:"id"`
			KeepBoth bool   `json:"keep_both"`
		}
		// A body is optional: older clients send none.
		if decErr := json.NewDecoder(r.Body).Decode(&req); decErr != nil && !errors.Is(decErr, io.EOF) {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		info, err = s.fullBridge.UndoAgentEdit(req.ChatID, req.ID, req.KeepBoth)
	}
	switch {
	case errors.Is(err, agent.ErrNothingToUndo):
		jsonError(w, s.t("Bu sohbette geri alınacak bir dosya değişikliği yok.", "There is no file change to undo in this chat."), http.StatusNotFound)
	case errors.Is(err, agent.ErrUndoChanged):
		jsonError(w, s.t("Dosya ajandan sonra değişti; üzerine yazılmadı.", "The file was changed after the agent; it was not overwritten."), http.StatusConflict)
	case errors.Is(err, agent.ErrUndoStale):
		jsonError(w, s.t("Ajan bu arada başka bir değişiklik yaptı; hiçbir şey geri alınmadı. Yeniden dene.", "The agent made another change meanwhile; nothing was undone. Try again."), http.StatusConflict)
	case err != nil:
		jsonError(w, err.Error(), http.StatusInternalServerError)
	default:
		writeJSON(w, info)
	}
}

func (s *Server) handleMemoryClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	// An empty body clears everything, as it always did.
	var body struct {
		// Only "history" deletes the kept conversations and leaves the facts;
		// that can be restored, clearing everything cannot.
		Only string `json:"only"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	var err error
	switch body.Only {
	case "":
		err = s.fullBridge.ClearAllMemory()
	case "history":
		_, err = s.fullBridge.ClearChatHistoryMemory()
	default:
		http.Error(w, "only: history", http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

func (s *Server) handleOnboarding(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		completed, tourSeen, launchpadSeen := s.fullBridge.GetOnboardingState()
		writeJSON(w, map[string]bool{
			"completed":      completed,
			"tour_seen":      tourSeen,
			"launchpad_seen": launchpadSeen,
		})
	case http.MethodPut:
		var req struct {
			Completed     *bool `json:"completed"`
			TourSeen      *bool `json:"tour_seen"`
			LaunchpadSeen *bool `json:"launchpad_seen"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.SetOnboardingState(req.Completed, req.TourSeen, req.LaunchpadSeen); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET or PUT", http.StatusMethodNotAllowed)
	}
}

// speechProviderBridge says whether an external speech-to-text provider is
// enabled: voice input then works with the local engine switched off. Optional,
// like agentChatNoActivate.
type speechProviderBridge interface {
	HasSTTProvider() bool
}

func (s *Server) handleWhisperEnabled(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		res := map[string]bool{"enabled": s.fullBridge.GetWhisperEnabled()}
		if p, ok := s.fullBridge.(speechProviderBridge); ok {
			res["provider"] = p.HasSTTProvider()
		}
		writeJSON(w, res)
	case http.MethodPut:
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.SetWhisperEnabled(req.Enabled); err != nil {
			writeWordedError(w, err)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET or PUT", http.StatusMethodNotAllowed)
	}
}

// handleWhisperStatus says what voice input is doing: the first time it is
// switched on, its speech model is downloaded before it is on.
func (s *Server) handleWhisperStatus(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, s.fullBridge.VoiceInputStatus())
}

func (s *Server) handleMemoryEnabled(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]bool{"enabled": s.fullBridge.GetMemoryEnabled()})
	case http.MethodPut:
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.SetMemoryEnabled(req.Enabled); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET or PUT", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleMemorySettings(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, s.fullBridge.GetMemorySettings())
	case http.MethodPut:
		var req struct {
			TopK          int     `json:"top_k"`
			MinSimilarity float32 `json:"min_similarity"`
			// Learn facts from conversations. A request that only has this
			// leaves the search settings alone.
			AutoFactExtraction *bool `json:"auto_fact_extraction"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if req.AutoFactExtraction != nil {
			if err := s.fullBridge.SetFactLearning(*req.AutoFactExtraction); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		if req.AutoFactExtraction == nil || req.TopK != 0 || req.MinSimilarity != 0 {
			if err := s.fullBridge.UpdateMemorySettings(req.TopK, req.MinSimilarity); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET or PUT", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleMemoryDreamSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut || s.fullBridge == nil {
		http.Error(w, "PUT only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Enabled             bool `json:"enabled"`
		InitialDelayMinutes int  `json:"initial_delay_minutes"`
		IntervalHours       int  `json:"interval_hours"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if err := s.fullBridge.SetMemoryDreamSettings(req.Enabled, req.InitialDelayMinutes, req.IntervalHours); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

func (s *Server) handleMemoryDreamRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	before, after, ran, err := s.fullBridge.RunDreamNow(r.Context())
	// The model answered, but not in a way Memo may act on: nothing changed,
	// and that is what the person should read, not a server error.
	unusable := errors.Is(err, memory.ErrUnusableAnswer)
	if err != nil && !unusable {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{
		"ran":      ran,
		"before":   before,
		"after":    after,
		"unusable": unusable,
	})
}

func (s *Server) handleMemoryDebugSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	query := r.URL.Query().Get("q")
	if query == "" {
		http.Error(w, "q parameter required", http.StatusBadRequest)
		return
	}
	results := s.fullBridge.DebugMemorySearch(query)
	if results == nil {
		writeJSON(w, []struct{}{})
		return
	}
	writeJSON(w, results)
}

// handleMemoryKnownFacts serves the Settings > Memory tab's read-only
// "what Memo knows about you" summary — the same shape as
// handleMemoryDebugSearch's results (so the Flutter side reuses
// MemorySearchResult/debugMemorySearch's JSON decoding verbatim) but
// unconditional: every currently pinned fact, no query needed.
func (s *Server) handleMemoryKnownFacts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	results := s.fullBridge.GetKnownFacts()
	if results == nil {
		writeJSON(w, []struct{}{})
		return
	}
	writeJSON(w, results)
}

// handleMemoryDeleteByIDs is the Settings > Memory tab's checkbox-based
// bulk delete — exact uuids only (see Store.DeleteByUUIDs), never a
// pattern, so a selection can never collaterally delete a row the user
// didn't check.
func (s *Server) handleMemoryDeleteByIDs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.IDs) == 0 {
		http.Error(w, "ids required", http.StatusBadRequest)
		return
	}
	deleted, err := s.fullBridge.DeleteMemoriesByIDs(body.IDs)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]int{"deleted": deleted})
}

// handleMemoryConversation serves a paginated page of conversation-history
// memories (non-pinned) for the Settings > Memory tab's browsable list —
// GetPinnedFacts'/handleMemoryKnownFacts' counterpart for the other half
// of the store.
func (s *Server) handleMemoryConversation(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	results, total, err := s.fullBridge.ListConversationMemories(limit, offset)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var payload any = results
	if results == nil {
		payload = []struct{}{}
	}
	writeJSON(w, map[string]any{"results": payload, "total": total})
}

// handleMemoryPinnedUpdate is the Settings > Memory tab's inline edit for a
// pinned fact — rewrites its content (see App.UpdatePinnedFact's doc
// comment for the safe insert-then-delete ordering this relies on).
func (s *Server) handleMemoryPinnedUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID      string `json:"id"`
		Content string `json:"content"`
		Tags    string `json:"tags"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ID == "" || body.Content == "" {
		http.Error(w, "id and content required", http.StatusBadRequest)
		return
	}
	if err := s.fullBridge.UpdatePinnedFact(body.ID, body.Content, body.Tags); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// ─── Version & Image ────────────────────────────────────────────

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		writeJSON(w, map[string]string{"version": "unknown"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]string{"version": s.fullBridge.GetVersion()})
	default:
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleVersionCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "not available", http.StatusMethodNotAllowed)
		return
	}
	latest, err := s.fullBridge.CheckLatestVersion()
	if err != nil {
		// Return current version and the error for diagnostics
		writeJSON(w, map[string]interface{}{
			"current": s.fullBridge.GetVersion(),
			"latest":  "",
			"error":   err.Error(),
		})
		return
	}
	writeJSON(w, map[string]interface{}{
		"current": s.fullBridge.GetVersion(),
		"latest":  latest,
		"error":   nil,
	})
}

func (s *Server) handleImage(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	path := r.URL.Query().Get("path")
	if path == "" {
		http.Error(w, "missing path", http.StatusBadRequest)
		return
	}

	// Layer 1: Basic path sanitization (URL-encoded bypass'a karşı decode et)
	decoded, err := url.QueryUnescape(path)
	if err != nil {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	if strings.Contains(decoded, "..") {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	// Which directories may be served is decided by GetImageBase64 against
	// the real, resolved path. This handler used to reject absolute paths and
	// allow only the literal prefixes "data/images|avatars|attachments" —
	// but every image path a chat message actually stores is absolute and
	// under the configured data dir (and generated images live in
	// generated-images/), so no stored image could ever be fetched here.
	cleaned := filepath.Clean(decoded)
	if cleaned == "." || cleaned == string(filepath.Separator) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	b64 := s.fullBridge.GetImageBase64(cleaned)
	if b64 == "" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	// A browser would keep the picture on its disk, one drawn in Incognito too.
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]string{"data": b64})
}

// ─── Chat Export & Title ────────────────────────────────────────

func (s *Server) handleExportChat(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	md := s.fullBridge.ExportChat()
	writeJSON(w, map[string]string{"markdown": md})
}

func (s *Server) handleGenerateTitle(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	title := s.fullBridge.GenerateChatTitle()
	writeJSON(w, map[string]string{"title": title})
}

// ─── Remote Access ──────────────────────────────────────────────

func (s *Server) handleChatCLIProvider(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		id := r.URL.Query().Get("id")
		writeJSON(w, map[string]string{"cli_provider": s.fullBridge.GetChatCLIProvider(id)})
	case http.MethodPost:
		var req struct {
			ID          string `json:"id"`
			CLIProvider string `json:"cli_provider"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.SetChatCLIProvider(req.ID, req.CLIProvider); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleChatCodeMode(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		enabled, pinned := s.fullBridge.GetChatCodeMode(r.URL.Query().Get("id"))
		writeJSON(w, map[string]bool{"enabled": enabled, "pinned": pinned})
	case http.MethodPost:
		// enabled: true|false pins the choice; enabled: null (or omitted)
		// clears the pin so the chat follows the project-chat default again.
		var req struct {
			ID      string `json:"id"`
			Enabled *bool  `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.SetChatCodeMode(req.ID, req.Enabled); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleChatCodeSubMode(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		subMode, pinned := s.fullBridge.GetChatCodeSubMode(r.URL.Query().Get("id"))
		writeJSON(w, map[string]interface{}{"sub_mode": subMode, "pinned": pinned})
	case http.MethodPost:
		// sub_mode: "plan"|"auto"|"build" pins the choice; "" (or omitted)
		// clears the pin so the chat follows the default ("auto") again.
		var req struct {
			ID      string  `json:"id"`
			SubMode *string `json:"sub_mode"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.SetChatCodeSubMode(req.ID, req.SubMode); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleChatCLIWorkdir(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		id := r.URL.Query().Get("id")
		writeJSON(w, map[string]string{"workdir": s.fullBridge.GetChatCLIWorkdir(id)})
	case http.MethodPost:
		var req struct {
			ID      string `json:"id"`
			Workdir string `json:"workdir"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.SetChatCLIWorkdir(req.ID, req.Workdir); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleChatCLIModel(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		id := r.URL.Query().Get("id")
		writeJSON(w, map[string]string{"model": s.fullBridge.GetChatCLIModel(id)})
	case http.MethodPost:
		var req struct {
			ID    string `json:"id"`
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.SetChatCLIModel(req.ID, req.Model); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
	}
}

// handleCLIModelOptions serves the model ids a CLI-backed chat can switch to
// — the top bar's model picker when a chat is in CLI mode.
func (s *Server) handleCLIModelOptions(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	cliType := r.URL.Query().Get("type")
	if cliType == "" {
		http.Error(w, "missing type", http.StatusBadRequest)
		return
	}
	models := s.fullBridge.ListCLIModels(cliType)
	if models == nil {
		models = []string{}
	}
	writeJSON(w, map[string][]string{"models": models})
}

func (s *Server) handleSendCLIStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "not available", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ChatID  string `json:"chat_id"`
		Message string `json:"message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Transfer-Encoding", "chunked")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	ctx := r.Context()
	ch := s.fullBridge.SendCLIMessageStream(ctx, req.ChatID, req.Message)
	streamSSE(ctx, w, flusher, s.withFriendlyErrors(ctx, ch))
}

func (s *Server) handleCLIRunning(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, map[string][]string{"chat_ids": s.fullBridge.GetRunningCLIChats()})
}

// handleContext serves GET /api/context?chat_id=… — the context gauge behind the
// ring at the bottom of the chat (see App.ContextReport). Read-only and cheap: it
// answers from what the last turn recorded and the quota cache, so the app can
// call it after every turn and whenever the popover opens.
func (s *Server) handleContext(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, s.fullBridge.ContextReport(r.URL.Query().Get("chat_id")))
}

// handleStreamingChats serves GetStreamingChatIDs (chat_locks.go) — the
// chat sidebar's "still working" indicator for ordinary (non-CLI) streams,
// same shape as handleCLIRunning above.
func (s *Server) handleStreamingChats(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, map[string][]string{"chat_ids": s.fullBridge.GetStreamingChatIDs()})
}

func (s *Server) handleFileMentions(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	root := r.URL.Query().Get("root")
	query := r.URL.Query().Get("query")
	writeJSON(w, map[string][]string{"files": s.fullBridge.ListProjectFiles(root, query)})
}

// handleFileBrowse implements GET /api/files/browse?path=... — the backend
// half of the in-app server-side file browser (Faz 5.1 follow-up, see
// App.BrowseServerPath's doc comment). Lists path's immediate children;
// path="" starts at the server's home directory.
func (s *Server) handleFileBrowse(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	result, err := s.fullBridge.BrowseServerPath(r.URL.Query().Get("path"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, result)
}

// handleFileMkdir implements POST /api/files/mkdir {"parent","name"} — the
// folder picker's "new folder" button (see App.MakeServerDirectory). Creates
// one directory directly inside parent and answers with it, like
// handleFileBrowse would.
func (s *Server) handleFileMkdir(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Parent string `json:"parent"`
		Name   string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	result, err := s.fullBridge.MakeServerDirectory(req.Parent, req.Name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, result)
}

// handleOutboxDownload implements GET /api/files/outbox/{token} — serves a
// file staged by the share_file agent tool's frontend delivery path (see
// App.DeliverFile's doc comment). The token is the only credential: it's a
// random 16-byte value, not guessable, and expires after outboxTTL, so no
// separate permission check is layered on top here beyond what every route
// already goes through (remoteAuthMiddleware).
func (s *Server) handleOutboxDownload(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	path, filename, ok := s.fullBridge.GetOutboxFile(r.PathValue("token"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	http.ServeFile(w, r, path)
}

// handleCLICommands serves the slash commands a CLI-backed chat can use, for
// the composer's "/" dropdown. chat_id is optional — without it only
// user-level and built-in commands are found, since project-level ones live
// under the chat's own working directory.
func (s *Server) handleCLICommands(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	cliType := r.URL.Query().Get("type")
	if cliType == "" {
		http.Error(w, "missing type", http.StatusBadRequest)
		return
	}
	cmds := s.fullBridge.ListCLICommands(cliType, r.URL.Query().Get("chat_id"))
	if cmds == nil {
		cmds = []agentcli.Command{}
	}
	writeJSON(w, map[string][]agentcli.Command{"commands": cmds})
}

func (s *Server) handleCLIStatus(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	cliType := r.URL.Query().Get("type")
	if cliType == "" {
		http.Error(w, "missing type", http.StatusBadRequest)
		return
	}
	writeJSON(w, s.fullBridge.GetCLIStatus(cliType))
}

func (s *Server) handleRemoteAccess(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		// A non-admin gets the status without its secrets — the ngrok
		// authtoken, a pending Tailscale login link, and above all a freshly
		// minted device token, which is full access (callerIsAdmin treats
		// device tokens as admin). Reading the full status also *consumes*
		// that one-time token, so a restricted account polling this used to
		// be able to both take it and make it vanish before the admin who
		// created it could read it; the peek form leaves it pending.
		if !s.callerIsAdmin(r) {
			if p, ok := s.fullBridge.(interface{ PeekRemoteAccessStatus() interface{} }); ok {
				writeJSON(w, redactSecrets(p.PeekRemoteAccessStatus()))
				return
			}
			writeJSON(w, redactSecrets(s.fullBridge.GetRemoteAccessStatus()))
			return
		}
		writeJSON(w, s.fullBridge.GetRemoteAccessStatus())
	case http.MethodPut:
		if !s.callerIsAdmin(r) {
			http.Error(w, "forbidden: admin only", http.StatusForbidden)
			return
		}
		var req struct {
			Enabled        *bool  `json:"enabled"`
			Port           int    `json:"port"`
			NgrokMode      bool   `json:"ngrok_mode"`
			NgrokToken     string `json:"ngrok_token"`
			NgrokAutoStart *bool  `json:"ngrok_auto_start"`
			// Tailscale tunnel
			TunnelMode        string `json:"tunnel_mode"`
			TailscaleKey      string `json:"tailscale_key"`
			TailscaleHostname string `json:"tailscale_hostname"`
			TailscaleFunnel   bool   `json:"tailscale_funnel"`
			// Beta features toggle
			Beta *bool `json:"beta"`
			// Auth mode (Faz 2, yapacam.md) — omit AuthMode entirely to
			// leave the current mode/credentials untouched (e.g. a PUT that
			// only toggles Enabled/Port shouldn't accidentally reset auth).
			AuthMode string `json:"auth_mode"`
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		answerFirst(w, r)
		if req.AuthMode != "" {
			if err := s.fullBridge.SetRemoteAuthConfig(req.AuthMode, req.Username, req.Password); err != nil {
				writeAPIError(w, http.StatusBadRequest, err)
				return
			}
		}
		if req.Beta != nil {
			if err := s.fullBridge.SetBeta(*req.Beta); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		if req.NgrokAutoStart != nil {
			s.fullBridge.SetNgrokAutoStart(*req.NgrokAutoStart)
		}
		if req.TunnelMode == "tailscale" {
			enabled := req.Enabled == nil || *req.Enabled
			if err := s.fullBridge.SetTailscaleMode(enabled, req.TailscaleKey, req.TailscaleHostname, req.TailscaleFunnel, req.Port); err != nil {
				writeAPIError(w, apiErrorStatus(err, http.StatusInternalServerError), err)
				return
			}
		} else if req.Enabled != nil {
			if req.NgrokMode {
				if err := s.fullBridge.SetNgrokMode(*req.Enabled, req.Port, req.NgrokToken); err != nil {
					writeAPIError(w, apiErrorStatus(err, http.StatusInternalServerError), err)
					return
				}
			} else {
				if err := s.fullBridge.SetRemoteAccess(*req.Enabled, req.Port); err != nil {
					writeAPIError(w, apiErrorStatus(err, http.StatusInternalServerError), err)
					return
				}
			}
		}
		// Return the full status (including the token) rather than a bare
		// {"ok": true} — this PUT is exactly the request that may just have
		// switched the listener from 127.0.0.1 (unauthenticated) to 0.0.0.0
		// (token-gated, see remoteAuthMiddleware). It's the caller's one
		// chance to learn the token from an already-authorized request; a
		// follow-up GET would otherwise 401 with no way to ever obtain it.
		writeJSON(w, s.fullBridge.GetRemoteAccessStatus())
	default:
		http.Error(w, "GET or PUT", http.StatusMethodNotAllowed)
	}
}

// ─── Sync ───────────────────────────────────────────────────────

func (s *Server) handleSyncAuth(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]bool{"authenticated": s.fullBridge.CheckAuth()})
	case http.MethodPost:
		url, err := s.fullBridge.StartSyncAuth()
		if err != nil {
			writeAPIError(w, apiErrorStatus(err, http.StatusInternalServerError), err)
			return
		}
		writeJSON(w, map[string]string{"url": url})
	default:
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleSyncAccount(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		writeJSON(w, map[string]interface{}{"authenticated": false})
		return
	}
	writeJSON(w, s.fullBridge.GetSyncAccount())
}

func (s *Server) handleSyncSettings(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		if !s.callerIsAdmin(r) {
			writeJSON(w, redactSecrets(s.fullBridge.GetSyncSettings())) // OAuth client secret, backup passphrase
			return
		}
		writeJSON(w, s.fullBridge.GetSyncSettings())
	case http.MethodPut:
		var req struct {
			Enabled          bool   `json:"enabled"`
			ClientID         string `json:"client_id"`
			ClientSecret     string `json:"client_secret"`
			Passphrase       string `json:"passphrase"`
			TokenPath        string `json:"token_path"`
			IntervalMessages int    `json:"interval_messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.UpdateSyncSettings(req.Enabled, req.ClientID, req.ClientSecret, req.Passphrase, req.TokenPath, req.IntervalMessages); err != nil {
			writeAPIError(w, apiErrorStatus(err, http.StatusInternalServerError), err)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET or PUT", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleSyncTrigger(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if err := s.fullBridge.TriggerSync(); err != nil {
		writeAPIError(w, apiErrorStatus(err, http.StatusInternalServerError), err)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

func (s *Server) handleSyncPull(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if err := s.fullBridge.PullSync(r.URL.Query().Get("without_copy") == "1"); err != nil {
		writeAPIError(w, apiErrorStatus(err, http.StatusInternalServerError), err)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

// handleSyncStatus reports the cloud backup's progress and how it went last
// time. The backup itself runs in the background, so this is the only place a
// failure is ever told.
func (s *Server) handleSyncStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, s.fullBridge.SyncStatus())
}

func (s *Server) handleSyncNow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	s.fullBridge.SyncNow()
	writeJSON(w, map[string]string{"ok": "true"})
}

func (s *Server) handleSyncDisconnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if err := s.fullBridge.DisconnectSync(); err != nil {
		writeAPIError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotFound)
		return
	}
	evs := s.fullBridge.GetEvents()
	writeJSON(w, evs)
}

// ─── Models ─────────────────────────────────────────────────────

func (s *Server) handleLocalModels(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		models := s.fullBridge.ListLocalModels()
		if models == nil {
			writeJSON(w, []struct{}{})
			return
		}
		writeJSON(w, models)
	case http.MethodDelete:
		var req struct {
			Path string `json:"path"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.DeleteLocalModel(req.Path); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET or DELETE", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleModelImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if err := s.fullBridge.ImportLocalModel(req.Path); err != nil {
		writeWordedError(w, err)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

func (s *Server) handleModelStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Path      string `json:"path"`
		CtxSize   int    `json:"ctx_size"`
		Port      int    `json:"port"`
		GPULayers int    `json:"gpu_layers"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if err := s.fullBridge.StartLocalModel(req.Path, req.CtxSize, req.Port, req.GPULayers); err != nil {
		writeWordedError(w, err)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

// wordedErrorHeader carries the stable code of an error whose text is already
// a sentence for the person, in the UI language: a client that sees it can show
// the text as it is instead of guessing from its words.
const wordedErrorHeader = "X-Memo-Error-Code"

func writeWordedError(w http.ResponseWriter, err error) {
	writeWordedErrorStatus(w, err, http.StatusInternalServerError)
}

func writeWordedErrorStatus(w http.ResponseWriter, err error, status int) {
	var worded interface{ ErrorCode() string }
	if errors.As(err, &worded) {
		w.Header().Set("Access-Control-Expose-Headers", wordedErrorHeader)
		w.Header().Set(wordedErrorHeader, worded.ErrorCode())
	}
	http.Error(w, err.Error(), status)
}

func (s *Server) handleModelStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if err := s.fullBridge.StopLocalModel(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

func (s *Server) handleModelStatus(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		writeJSON(w, map[string]interface{}{"running": false})
		return
	}
	writeJSON(w, s.fullBridge.GetLocalModelStatus())
}

func (s *Server) handleEmbeddingStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Path      string `json:"path"`
		GPULayers int    `json:"gpu_layers"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if err := s.fullBridge.StartEmbeddingModel(req.Path, req.GPULayers); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

func (s *Server) handleEmbeddingStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if err := s.fullBridge.StopEmbeddingModel(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

func (s *Server) handleEmbeddingStatus(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		writeJSON(w, map[string]interface{}{"running": false})
		return
	}
	writeJSON(w, s.fullBridge.GetEmbeddingModelStatus())
}

func (s *Server) handleGPU(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		writeJSON(w, map[string]interface{}{"type": "cpu", "name": "N/A", "vram_mb": 0})
		return
	}
	writeJSON(w, s.fullBridge.DetectGPU())
}

func (s *Server) handleModelSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Query string `json:"query"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	results, err := s.fullBridge.SearchModels(req.Query)
	if err != nil {
		writeWordedErrorStatus(w, err, http.StatusBadGateway)
		return
	}
	writeJSON(w, results)
}

func (s *Server) handleModelFiles(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	repoID := r.URL.Query().Get("repo")
	if repoID == "" {
		http.Error(w, "missing repo param", http.StatusBadRequest)
		return
	}
	files, err := s.fullBridge.GetModelFiles(repoID)
	if err != nil {
		writeWordedErrorStatus(w, err, http.StatusBadGateway)
		return
	}
	if files == nil {
		writeJSON(w, []struct{}{})
		return
	}
	writeJSON(w, files)
}

func (s *Server) handleModelDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		RepoID       string `json:"repo_id"`
		Filename     string `json:"filename"`
		ExpectedSize int64  `json:"expected_size"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if err := s.fullBridge.DownloadModel(req.RepoID, req.Filename, req.ExpectedSize); err != nil {
		writeWordedError(w, err)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

func (s *Server) handleDownloadProgress(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		writeJSON(w, []struct{}{})
		return
	}
	p := s.fullBridge.GetDownloadProgress()
	if p == nil {
		writeJSON(w, []struct{}{})
		return
	}
	writeJSON(w, p)
}

func (s *Server) handleDownloadCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		RepoID   string `json:"repo_id"`
		Filename string `json:"filename"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	s.fullBridge.CancelDownload(req.RepoID, req.Filename)
	writeJSON(w, map[string]string{"ok": "true"})
}

func (s *Server) handleLlamaCheck(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		writeJSON(w, map[string]bool{"installed": false})
		return
	}
	writeJSON(w, map[string]bool{"installed": s.fullBridge.CheckLlamaInstallation()})
}

func (s *Server) handleLlamaInstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if err := s.fullBridge.InstallLlamaServer(); err != nil {
		writeWordedError(w, err)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

// handleLlamaInstallStatus tells how far the installation is that
// handleLlamaInstall started.
func (s *Server) handleLlamaInstallStatus(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	writeJSON(w, s.fullBridge.LlamaInstallStatus())
}

func (s *Server) handleLlamaSkip(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if err := s.fullBridge.SkipLlamaGPUInstall(); err != nil {
		http.Error(w, fmt.Sprintf("skip failed: %v", err), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

func (s *Server) handleLlamaConfigGet(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	writeJSON(w, s.fullBridge.GetLlamaConfig())
}

func (s *Server) handleLlamaConfigUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut || s.fullBridge == nil {
		http.Error(w, "PUT only", http.StatusMethodNotAllowed)
		return
	}
	var req config.LlamaConfigUpdate
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	logx.Printf("📥 Backend: Engine mode update received: %s", req.EngineMode)
	if err := s.fullBridge.UpdateLlamaConfig(req); err != nil {
		logx.Printf("❌ Backend: Config update error: %v", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	logx.Printf("✅ Backend: Configuration saved successfully.")
	writeJSON(w, map[string]string{"ok": "true"})
}

// ─── Provider Management ─────────────────────────────────────────

func (s *Server) handleProviders(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		providers := s.fullBridge.GetProviders()
		// The list is watched ambiently (the chat header's model picker),
		// so every account may read it — but only an account allowed to
		// manage providers may see their API keys. It used to hand every
		// key out in plaintext to any signed-in account.
		if !s.callerHasPermission(r, hasModelsPerm) {
			writeJSON(w, redactSecrets(providers))
			return
		}
		writeJSON(w, providers)
	case http.MethodPut:
		var req struct {
			Type        provider.ProviderType `json:"type"`
			Name        string                `json:"name"`
			APIKey      string                `json:"api_key"`
			BaseURL     string                `json:"base_url"`
			Model       string                `json:"model"`
			Enabled     bool                  `json:"enabled"`
			Priority    int                   `json:"priority"`
			Temperature float64               `json:"temperature"`
			TopP        float64               `json:"top_p"`
			MaxTokens   int                   `json:"max_tokens"`
			EffortLevel string                `json:"effort_level"`
			// Both are missing in what older clients and the terminal send; the
			// saved value stays then (UpdateProvider does it for the models).
			Models        []provider.ConfiguredModel `json:"models"`
			ContextTokens *int                       `json:"context_tokens"`
			// The name it had when a provider that exists is edited.
			OriginalName string `json:"original_name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		cfg := provider.ProviderConfig{
			Type:        req.Type,
			Name:        req.Name,
			APIKey:      req.APIKey,
			BaseURL:     req.BaseURL,
			Model:       req.Model,
			Models:      req.Models,
			Enabled:     req.Enabled,
			Priority:    req.Priority,
			Temperature: req.Temperature,
			TopP:        req.TopP,
			MaxTokens:   req.MaxTokens,
			EffortLevel: req.EffortLevel,
		}
		if req.ContextTokens != nil {
			cfg.ContextTokens = max(0, *req.ContextTokens)
		} else {
			for _, old := range s.fullBridge.GetProviders() {
				if old.Name == cfg.Name || (req.OriginalName != "" && old.Name == req.OriginalName) {
					cfg.ContextTokens = old.ContextTokens
					break
				}
			}
		}
		if req.OriginalName != "" && req.OriginalName != cfg.Name {
			b, ok := s.fullBridge.(providerRenameBridge)
			if !ok {
				http.Error(w, "renaming is not available", http.StatusNotImplemented)
				return
			}
			if err := b.RenameProvider(req.OriginalName, cfg); err != nil {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				writeJSON(w, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, map[string]string{"ok": "true"})
			return
		}
		if err := s.fullBridge.UpdateProvider(cfg); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	case http.MethodDelete:
		var req struct {
			Type provider.ProviderType `json:"type"`
			Name string                `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if req.Name != "" {
			if err := s.fullBridge.DeleteProvider(req.Type, req.Name); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		} else {
			if err := s.fullBridge.DeleteProvider(req.Type); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET, PUT, DELETE", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleProviderTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Type        provider.ProviderType `json:"type"`
		Name        string                `json:"name"`
		APIKey      string                `json:"api_key"`
		BaseURL     string                `json:"base_url"`
		Model       string                `json:"model"`
		Temperature float64               `json:"temperature"`
		TopP        float64               `json:"top_p"`
		MaxTokens   int                   `json:"max_tokens"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	cfg := provider.ProviderConfig{
		Type:        req.Type,
		Name:        req.Name,
		APIKey:      req.APIKey,
		BaseURL:     req.BaseURL,
		Model:       req.Model,
		Temperature: req.Temperature,
		TopP:        req.TopP,
		MaxTokens:   req.MaxTokens,
	}
	if err := s.fullBridge.TestProviderConnection(cfg); err != nil {
		code, msg := s.providerProblem(err)
		writeJSON(w, map[string]interface{}{
			"connected": false,
			"error":     msg,
			"code":      code,
			"detail":    err.Error(),
		})
		return
	}
	writeJSON(w, map[string]interface{}{
		"connected": true,
		"error":     "",
	})
}

// providerRenameBridge gives a provider another name. Optional, like
// providerProblemBridge.
type providerRenameBridge interface {
	RenameProvider(oldName string, cfg provider.ProviderConfig) error
}

// providerProblemBridge words a provider failure for the person who is setting
// that provider up. Optional, like agentChatNoActivate.
type providerProblemBridge interface {
	ProviderProblem(raw string) (code, msg string)
}

// providerProblem returns a stable code and a sentence for a failed provider call.
func (s *Server) providerProblem(err error) (code, msg string) {
	if b, ok := s.fullBridge.(providerProblemBridge); ok {
		return b.ProviderProblem(err.Error())
	}
	return "other", err.Error()
}

// ─── TTS Provider Management (Faz 2) ─────────────────────────────

func (s *Server) handleTTSProviders(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		providers := s.fullBridge.GetTTSProviders()
		if !s.callerHasPermission(r, hasModelsPerm) {
			writeJSON(w, redactSecrets(providers)) // see handleProviders
			return
		}
		writeJSON(w, providers)
	case http.MethodPut:
		var req struct {
			Type     tts.ProviderType `json:"type"`
			Name     string           `json:"name"`
			APIKey   string           `json:"api_key"`
			Voice    string           `json:"voice"`
			Model    string           `json:"model"`
			BaseURL  string           `json:"base_url"`
			Enabled  bool             `json:"enabled"`
			Priority int              `json:"priority"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		cfg := tts.ProviderConfig{
			Type:     req.Type,
			Name:     req.Name,
			APIKey:   req.APIKey,
			Voice:    req.Voice,
			Model:    req.Model,
			BaseURL:  req.BaseURL,
			Enabled:  req.Enabled,
			Priority: req.Priority,
		}
		if err := s.fullBridge.UpdateTTSProvider(cfg); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	case http.MethodDelete:
		var req struct {
			Type tts.ProviderType `json:"type"`
			Name string           `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if req.Name != "" {
			if err := s.fullBridge.DeleteTTSProvider(req.Type, req.Name); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		} else {
			if err := s.fullBridge.DeleteTTSProvider(req.Type); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET, PUT, DELETE", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleTTSProviderTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Type    tts.ProviderType `json:"type"`
		Name    string           `json:"name"`
		APIKey  string           `json:"api_key"`
		Voice   string           `json:"voice"`
		BaseURL string           `json:"base_url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	cfg := tts.ProviderConfig{
		Type:    req.Type,
		Name:    req.Name,
		APIKey:  req.APIKey,
		Voice:   req.Voice,
		BaseURL: req.BaseURL,
	}
	if err := s.fullBridge.TestTTSProviderConnection(cfg); err != nil {
		writeJSON(w, map[string]interface{}{
			"connected": false,
			"error":     s.fullBridge.FriendlyError(err.Error()),
		})
		return
	}
	writeJSON(w, map[string]interface{}{
		"connected": true,
		"error":     "",
	})
}

// handleTTSProviderModels: POST {type, api_key} -> {"models": [...]} —
// live-fetched, TTS-capable models for the given provider (see
// docs/plans/PLAN_live_mode_v2.md's "never hardcode a model list"
// requirement). api_key is accepted in the POST body rather than a query
// param specifically so it never lands in server access logs.
func (s *Server) handleTTSProviderModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Type   tts.ProviderType `json:"type"`
		APIKey string           `json:"api_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	models, err := s.fullBridge.ListTTSProviderModels(r.Context(), req.Type, req.APIKey)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string][]tts.ElevenLabsModel{"models": models})
}

// handleTTSProviderVoices: POST {type, api_key} -> {"voices": [...]} —
// live-fetched voice list, same reasoning as handleTTSProviderModels.
func (s *Server) handleTTSProviderVoices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Type   tts.ProviderType `json:"type"`
		APIKey string           `json:"api_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	voices, err := s.fullBridge.ListTTSProviderVoices(r.Context(), req.Type, req.APIKey)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string][]tts.ElevenLabsVoice{"voices": voices})
}

// handleSTTProviders mirrors handleTTSProviders exactly, for
// internal/stt's provider system (see docs/plans/PLAN_live_mode_v2.md §2).
func (s *Server) handleSTTProviders(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		providers := s.fullBridge.GetSTTProviders()
		if !s.callerHasPermission(r, hasModelsPerm) {
			writeJSON(w, redactSecrets(providers)) // see handleProviders
			return
		}
		writeJSON(w, providers)
	case http.MethodPut:
		var req struct {
			Type     stt.ProviderType `json:"type"`
			Name     string           `json:"name"`
			APIKey   string           `json:"api_key"`
			BaseURL  string           `json:"base_url"`
			Enabled  bool             `json:"enabled"`
			Priority int              `json:"priority"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		cfg := stt.ProviderConfig{
			Type:     req.Type,
			Name:     req.Name,
			APIKey:   req.APIKey,
			BaseURL:  req.BaseURL,
			Enabled:  req.Enabled,
			Priority: req.Priority,
		}
		if err := s.fullBridge.UpdateSTTProvider(cfg); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	case http.MethodDelete:
		var req struct {
			Type stt.ProviderType `json:"type"`
			Name string           `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if req.Name != "" {
			if err := s.fullBridge.DeleteSTTProvider(req.Type, req.Name); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		} else {
			if err := s.fullBridge.DeleteSTTProvider(req.Type); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET, PUT, DELETE", http.StatusMethodNotAllowed)
	}
}

// ─── TTS Voice Store (Faz 2.6 — local, offline Piper voices) ─────

func (s *Server) handleTTSVoices(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]interface{}{
			"catalog":       s.fullBridge.GetTTSVoiceCatalog(),
			"local":         s.fullBridge.GetLocalTTSVoices(),
			"downloads":     s.fullBridge.GetTTSVoiceDownloadProgress(),
			"selected_path": s.fullBridge.GetSelectedTTSVoicePath(),
		})
	case http.MethodDelete:
		var req struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.DeleteTTSVoice(req.ID); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET, DELETE", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleTTSVoiceDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Locale  string `json:"locale"`
		Name    string `json:"name"`
		Quality string `json:"quality"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if err := s.fullBridge.DownloadTTSVoice(req.Locale, req.Name, req.Quality); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

func (s *Server) handleTTSVoiceSelect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if err := s.fullBridge.SelectTTSVoice(req.ID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

// handleProviderModels lists the models available for a provider type by
// calling its ListModels directly — a generic counterpart to the
// OpenRouter-specific /api/openrouter/models, for providers (OpenCode Zen,
// OpenCode Go, and any future OpenAI-compatible one) that expose a plain
// GET /models endpoint but no bespoke pricing/metadata endpoint to browse.
func (s *Server) handleProviderModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Type    provider.ProviderType `json:"type"`
		APIKey  string                `json:"api_key"`
		BaseURL string                `json:"base_url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}

	models, keyChecked, err := TryProviderKey(r.Context(), provider.ProviderConfig{
		Type:    req.Type,
		APIKey:  req.APIKey,
		BaseURL: req.BaseURL,
	})
	if err != nil {
		code, msg := s.providerProblem(err)
		writeJSON(w, map[string]interface{}{"status": "error", "error": msg, "code": code, "detail": err.Error()})
		return
	}
	writeJSON(w, map[string]interface{}{
		"status":      "ok",
		"models":      provider.ChatModels(req.Type, models),
		"default":     provider.ModelToStartWith(req.Type, models),
		"key_checked": keyChecked,
	})
}

// TryProviderKey asks the vendor in cfg for its models. keyChecked says whether
// the answer proves the key: where the list is public it does not.
func TryProviderKey(ctx context.Context, cfg provider.ProviderConfig) (models []string, keyChecked bool, err error) {
	p, err := provider.NewProvider(cfg)
	if err != nil {
		return nil, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if models, err = p.ListModels(ctx); err != nil {
		return nil, false, err
	}
	if cfg.Type == provider.ProviderOpenRouter && cfg.APIKey != "" {
		valid, err := validateOpenRouterKey(cfg.APIKey)
		if err == nil && !valid {
			err = errors.New("invalid api key")
		}
		return models, err == nil, err
	}
	return models, keyGuardsModelList[cfg.Type], nil
}

// keyGuardsModelList are the vendors that hand out their model list only for a
// valid key, so that getting it means the key works. The gateways (OpenRouter,
// Kilo, Cline, OpenCode) show theirs to everybody, and nothing is known about an
// endpoint the person entered.
var keyGuardsModelList = map[provider.ProviderType]bool{
	provider.ProviderOpenAI: true,
	provider.ProviderClaude: true,
	provider.ProviderGemini: true,
	provider.ProviderGroq:   true,
	provider.ProviderGrok:   true,
}

func (s *Server) handleActiveProvider(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "bridge not available", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]string{"provider": s.fullBridge.GetActiveProvider()})
	case http.MethodPut:
		var req struct {
			Provider string `json:"provider"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		s.fullBridge.SetActiveProvider(req.Provider)
		res := map[string]string{"ok": "true"}
		if req.Provider == "" {
			// The person switched to the local model: have it ready.
			if l, ok := s.fullBridge.(localModelStarter); ok {
				if name := l.StartRememberedLocalModel(); name != "" {
					res["starting_model"] = name
				}
			}
		}
		writeJSON(w, res)
	default:
		http.Error(w, "GET or PUT", http.StatusMethodNotAllowed)
	}
}

// localModelStarter is implemented by a bridge that can start the local model it
// remembers. Optional, like agentChatNoActivate.
type localModelStarter interface {
	StartRememberedLocalModel() string
}

// ─── Orchestra Handlers ──────────────────────────────────────────────

func (s *Server) handleOrchestraConfig(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "bridge not available", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		cfg := s.fullBridge.GetOrchestraConfig()
		writeJSON(w, cfg)
	case http.MethodPut:
		var cfg orchestra.OrchestraConfig
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.UpdateOrchestraConfig(cfg); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET or PUT", http.StatusMethodNotAllowed)
	}
}

// chatProjectSetter is the optional bridge method behind POST /api/chats/project.
type chatProjectSetter interface {
	SetChatProject(chatID, projectPath string) error
}

// handleChatProject turns an EMPTY chat into a project (agent) chat, or back into a
// plain one with project_path "". A chat that already has messages is refused
// (409): which kind a chat is gets decided before its first message.
func (s *Server) handleChatProject(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ChatID      string `json:"chat_id"`
		ProjectPath string `json:"project_path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ChatID == "" {
		http.Error(w, "chat_id required", http.StatusBadRequest)
		return
	}
	setter, ok := s.fullBridge.(chatProjectSetter)
	if !ok {
		http.Error(w, "not supported", http.StatusNotImplemented)
		return
	}
	if err := setter.SetChatProject(req.ChatID, req.ProjectPath); err != nil {
		code := http.StatusInternalServerError
		switch {
		case errors.Is(err, sessions.ErrChatNotEmpty):
			code = http.StatusConflict
		case strings.Contains(err.Error(), "not found"):
			code = http.StatusNotFound
		}
		http.Error(w, err.Error(), code)
		return
	}
	writeJSON(w, map[string]string{"ok": "true"})
}

// agentChatNoActivate is the optional bridge method behind {"activate": false}.
// An optional interface, like chatScopedMessages, so every existing bridge and
// test stub keeps compiling.
type agentChatNoActivate interface {
	NewAgentChatNoActivate(projectPath string) string
}

func (s *Server) handleAgentChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ProjectPath string `json:"project_path"`
		// Activate=false creates the chat without making it the backend's
		// active chat — for a second client (the terminal REPL) sharing the
		// backend with the desktop app, whose open chat must not move. Absent
		// or true keeps the old behaviour.
		Activate *bool `json:"activate"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if req.ProjectPath == "" {
		http.Error(w, "project_path required", http.StatusBadRequest)
		return
	}
	id := ""
	if c, ok := s.fullBridge.(agentChatNoActivate); ok && req.Activate != nil && !*req.Activate {
		id = c.NewAgentChatNoActivate(req.ProjectPath)
	} else {
		id = s.fullBridge.NewAgentChat(req.ProjectPath)
	}
	writeJSON(w, map[string]string{"id": id})
}

// ─── Agent Handlers ──────────────────────────────────────────────────

func (s *Server) handleAgentEnabled(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "bridge not available", http.StatusServiceUnavailable)
		return
	}

	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]bool{"enabled": s.fullBridge.GetAgentEnabled()})
	case http.MethodPut:
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.SetAgentEnabled(req.Enabled); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	default:
		http.Error(w, "GET or PUT", http.StatusMethodNotAllowed)
	}
}

type onDemandToolsBridge interface {
	GetOnDemandTools() bool
	SetOnDemandTools(bool) error
}

func (s *Server) handleAgentOnDemandTools(w http.ResponseWriter, r *http.Request) {
	b, ok := s.fullBridge.(onDemandToolsBridge)
	if !ok {
		http.Error(w, "bridge not available", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]bool{"enabled": b.GetOnDemandTools()})
	case http.MethodPut:
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := b.SetOnDemandTools(req.Enabled); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	default:
		http.Error(w, "GET or PUT", http.StatusMethodNotAllowed)
	}
}

type agentTurnLimitBridge interface {
	GetAgentTurnLimit() int
	SetAgentTurnLimit(minutes int) error
}

// handleAgentTurnLimit reads or sets how long one agent answer may take, in
// minutes (0 = no limit).
func (s *Server) handleAgentTurnLimit(w http.ResponseWriter, r *http.Request) {
	b, ok := s.fullBridge.(agentTurnLimitBridge)
	if !ok {
		http.Error(w, "bridge not available", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]int{"minutes": b.GetAgentTurnLimit()})
	case http.MethodPut:
		var req struct {
			Minutes *int `json:"minutes"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Minutes == nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := b.SetAgentTurnLimit(*req.Minutes); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	default:
		http.Error(w, "GET or PUT", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAgentPermission(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		RequestID string `json:"request_id"`
		Policy    string `json:"policy"`
		// Reason is what the person wrote next to a refusal; the agent reads it.
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if err := s.fullBridge.AnswerAgentPermission(req.RequestID, req.Policy, req.Reason); err != nil {
		if errors.Is(err, agent.ErrPermissionClosed) {
			jsonError(w, s.t("Bu soru artık açık değil: süresi doldu ya da başka yerden cevaplandı.", "This question is no longer open: its time ran out or it was answered elsewhere."), http.StatusConflict)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// handleAgentPermissionSeen: a client shows the question to a person, so it
// waits longer. Answers how many seconds are left, for the client's countdown.
func (s *Server) handleAgentPermissionSeen(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		RequestID string `json:"request_id"`
		Visible   bool   `json:"visible"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	left, err := s.fullBridge.AgentPermissionSeen(req.RequestID, req.Visible)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	writeJSON(w, map[string]int{"wait_secs": left})
}

func (s *Server) handleAgentPermissions(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "bridge not available", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		perms := s.fullBridge.GetAgentPermissions()
		writeJSON(w, perms)
	case http.MethodDelete:
		id := r.URL.Query().Get("id")
		if id != "" {
			if err := s.fullBridge.RevokeAgentPermission(id); err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
		} else {
			s.fullBridge.ClearAgentPermissions()
		}
		writeJSON(w, map[string]bool{"ok": true})
	default:
		http.Error(w, "GET or DELETE", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAgentAutoPermission(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "bridge not available", http.StatusServiceUnavailable)
		return
	}

	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]bool{"enabled": s.fullBridge.GetAgentAutoPermission()})
	case http.MethodPut:
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.SetAgentAutoPermission(req.Enabled); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	default:
		http.Error(w, "GET or PUT", http.StatusMethodNotAllowed)
	}
}

// ─── WhatsApp Handlers ────────────────────────────────────────────

func (s *Server) handleWhatsAppStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, s.fullBridge.WhatsAppStatus())
}

func (s *Server) handleWhatsAppStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if err := s.fullBridge.StartWhatsApp(r.Context()); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, s.fullBridge.WhatsAppStatus())
}

func (s *Server) handleWhatsAppStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	s.fullBridge.StopWhatsApp()
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleWhatsAppLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	// Older clients send no body.
	var req struct {
		DeleteMessages bool `json:"delete_messages"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if err := s.fullBridge.LogoutWhatsApp(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if req.DeleteMessages {
		b, ok := s.fullBridge.(interface {
			DeleteWhatsAppHistory(ctx context.Context) error
		})
		if !ok {
			http.Error(w, "not available", http.StatusNotImplemented)
			return
		}
		if err := b.DeleteWhatsAppHistory(r.Context()); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleWhatsAppSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		JID  string `json:"jid"`
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	msgID, err := s.fullBridge.WhatsAppSend(r.Context(), req.JID, req.Text)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"id": msgID})
}

func (s *Server) handleWhatsAppSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	query := r.URL.Query().Get("q")
	msgs, err := s.fullBridge.WhatsAppSearch(query, 50)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, msgs)
}

func (s *Server) handleWhatsAppChats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	chats, err := s.fullBridge.WhatsAppGetChats()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, chats)
}

func (s *Server) handleWhatsAppMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	chatJID := r.URL.Query().Get("jid")
	if chatJID == "" {
		http.Error(w, "jid param required", http.StatusBadRequest)
		return
	}
	msgs, err := s.fullBridge.WhatsAppGetMessages(chatJID, 50)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, msgs)
}

func (s *Server) handleWhatsAppAvatar(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	jid := r.URL.Query().Get("jid")
	if jid == "" {
		http.Error(w, "jid param required", http.StatusBadRequest)
		return
	}
	full := r.URL.Query().Get("full") == "1"
	data, err := s.fullBridge.WhatsAppAvatar(jid, full)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if len(data) == 0 {
		http.Error(w, "no avatar", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(data)
}

// ─── Telegram Handlers ────────────────────────────────────────────

func (s *Server) handleTelegramStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, s.fullBridge.GetTelegramStatus())
}

func (s *Server) handleTelegramConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		BotToken string `json:"bot_token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if err := s.fullBridge.StartTelegram(r.Context(), req.BotToken); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, s.fullBridge.GetTelegramStatus())
}

// handleTelegramReconnect re-establishes the bot connection with the token
// already on disk — no body needed. Used by the Settings "reconnect" action
// when a previously-working bot has gone dead.
func (s *Server) handleTelegramReconnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if err := s.fullBridge.ReconnectTelegram(r.Context()); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, s.fullBridge.GetTelegramStatus())
}

func (s *Server) handleTelegramStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	s.fullBridge.StopTelegram()
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleTelegramDisconnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if err := s.fullBridge.DisconnectTelegram(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// handleTelegramPair returns the code that makes its sender the bot's owner. It
// is a POST with the Telegram permission, unlike the status: whoever reads the
// code can become the owner.
func (s *Server) handleTelegramPair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	code, expires, err := s.fullBridge.TelegramPairingCode()
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{
		"code":               code,
		"expires_in_seconds": max(int(time.Until(expires).Seconds()), 0),
	})
}

func (s *Server) handleTelegramUnlink(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if err := s.fullBridge.UnlinkTelegramOwner(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, s.fullBridge.GetTelegramStatus())
}

func (s *Server) handleWebSearchSettings(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]bool{"enabled": s.fullBridge.GetWebSearchEnabled()})
	case http.MethodPost:
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.UpdateWebSearchConfig(req.Enabled); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]bool{"enabled": req.Enabled})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleImageConfig: GET reports whether pictures asked for in chat are routed
// to an image model automatically and which default image model API providers
// use; PUT/POST changes any of those (omitted fields keep their value).
func (s *Server) handleImageConfig(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, s.fullBridge.GetImageConfig())
	case http.MethodPut, http.MethodPost:
		var req struct {
			AutoRoute       *bool   `json:"auto_route"`
			DefaultProvider *string `json:"default_provider"`
			DefaultModel    *string `json:"default_model"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		cur := s.fullBridge.GetImageConfig()
		if req.AutoRoute != nil {
			cur.AutoRoute = *req.AutoRoute
		}
		if req.DefaultProvider != nil {
			cur.DefaultProvider = *req.DefaultProvider
		}
		if req.DefaultModel != nil {
			cur.DefaultModel = *req.DefaultModel
		}
		if err := s.fullBridge.SetImageConfig(cur); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, s.fullBridge.GetImageConfig())
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleBrowserSettings: GET reports install status + current keep-alive
// mode; PUT changes the keep-alive mode. Mirrors handleWebSearchSettings.
func (s *Server) handleBrowserSettings(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]bool{
			"installed":  s.fullBridge.GetBrowserInstalled(r.Context()),
			"keep_alive": s.fullBridge.GetBrowserKeepAlive(),
		})
	case http.MethodPut:
		var req struct {
			KeepAlive bool `json:"keep_alive"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.SetBrowserKeepAlive(req.KeepAlive); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]bool{"keep_alive": req.KeepAlive})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleLiveModeEngines: GET lists every saved non-local engine config, PUT
// upserts one (keyed by type), DELETE removes one. Mirrors
// handleTTSProviders' shape. Phase 3 — see docs/plans/PLAN_live_mode_v2.md §3.
func (s *Server) handleLiveModeEngines(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		if !s.callerHasPermission(r, hasModelsPerm) {
			writeJSON(w, redactSecrets(s.fullBridge.GetLiveModeEngines())) // see handleProviders
			return
		}
		writeJSON(w, s.fullBridge.GetLiveModeEngines())
	case http.MethodPut:
		var req livemode.EngineConfig
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.UpdateLiveModeEngine(req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	case http.MethodDelete:
		var req struct {
			Type livemode.EngineType `json:"type"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.DeleteLiveModeEngine(req.Type); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"ok": "true"})
	default:
		http.Error(w, "GET, PUT, DELETE", http.StatusMethodNotAllowed)
	}
}

// handleLiveModeEngineModels: POST {type, api_key} -> {"models": [...]} —
// live-fetched models for one engine, called from that provider's own API
// server-side. api_key in the body, not a query param, so it never lands
// in server access logs. Phase 4 — see docs/plans/PLAN_live_mode_v2.md §5.1.
func (s *Server) handleLiveModeEngineModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Type   livemode.EngineType `json:"type"`
		APIKey string              `json:"api_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	models, err := s.fullBridge.ListLiveModeEngineModels(r.Context(), req.Type, req.APIKey)
	if err != nil {
		// A plain http.Error here writes a text/plain body, which Dio
		// hands back as a raw String — FriendlyError.describeGeneric's
		// _messageFromResponseBody only extracts a message from a JSON
		// object, so the real reason (bad key, rate limit, network
		// failure) silently became the generic "Something went wrong"
		// fallback. Mirrors handleProviderModels's status/error JSON
		// shape (already correctly consumed client-side by
		// _browseGenericModels) so the actual error reaches the user.
		writeJSON(w, map[string]interface{}{"status": "error", "error": err.Error()})
		return
	}
	writeJSON(w, map[string]interface{}{"status": "ok", "models": models})
}

// handleLiveModeActive: GET reports the current Live Mode selector
// (Enabled/ActiveEngine/WorkMode/AgentPermissionPolicy), PUT replaces it.
// Mirrors handleBrowserSettings/handleWebSearchSettings's shape. Phase 1
// only — per-engine config (API keys, model/voice) is a later phase's own
// endpoint(s), see docs/plans/PLAN_live_mode_v2.md.
func (s *Server) handleLiveModeActive(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, s.fullBridge.GetLiveModeConfig())
	case http.MethodPut:
		var req config.LiveModeConfig
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.UpdateLiveModeConfig(req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, req)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleBrowserInstall starts the browser-engine download in the background
// and returns right away — poll handleBrowserInstallProgress for status.
func (s *Server) handleBrowserInstall(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if err := s.fullBridge.InstallBrowser(r.Context()); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, s.fullBridge.GetBrowserInstallProgress())
}

// handleBrowserInstallProgress reports the current (or most recently
// finished) install attempt — polled by the frontend while a download is
// active, matching handleDownloadProgress's model-download pattern.
func (s *Server) handleBrowserInstallProgress(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		writeJSON(w, browserengine.InstallProgress{})
		return
	}
	writeJSON(w, s.fullBridge.GetBrowserInstallProgress())
}

func (s *Server) handleWhatsAppStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	total, last24h, err := s.fullBridge.WhatsAppStats()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]interface{}{
		"total":    total,
		"last_24h": last24h,
	})
}

func (s *Server) handleWhatsAppChatMode(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusMethodNotAllowed)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]bool{"enabled": s.fullBridge.GetWhatsAppChatMode()})
	case http.MethodPost:
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		s.fullBridge.SetWhatsAppChatMode(req.Enabled)
		writeJSON(w, map[string]bool{"enabled": req.Enabled})
	default:
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleWhatsAppSelfChatAssistant(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]bool{"enabled": s.fullBridge.GetWhatsAppSelfChatAssistant()})
	case http.MethodPut:
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.SetWhatsAppSelfChatAssistant(req.Enabled); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]bool{"enabled": req.Enabled})
	default:
		http.Error(w, "GET or PUT", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleWhatsAppChatStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Message string `json:"message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	ctx := r.Context()
	streamCh := s.fullBridge.WhatsAppChatStream(ctx, req.Message)
	streamSSE(ctx, w, flusher, s.withFriendlyErrors(ctx, streamCh))
}

// ─── Skill Handlers ──────────────────────────────────────────────

func (s *Server) handleListSkills(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	if s.fullBridge == nil {
		http.Error(w, "bridge not available", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, s.fullBridge.ListSkills())
}

func (s *Server) handleInstallSkill(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if s.fullBridge == nil {
		http.Error(w, "bridge not available", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	def, err := s.fullBridge.InstallSkill(req.Path)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, def)
}

func (s *Server) handleRemoveSkill(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		http.Error(w, "DELETE only", http.StatusMethodNotAllowed)
		return
	}
	if s.fullBridge == nil {
		http.Error(w, "bridge not available", http.StatusServiceUnavailable)
		return
	}
	name := r.PathValue("name")
	if err := s.fullBridge.RemoveSkill(name); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleGetSkill(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	if s.fullBridge == nil {
		http.Error(w, "bridge not available", http.StatusServiceUnavailable)
		return
	}
	name := r.PathValue("name")
	def, err := s.fullBridge.GetSkill(name)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, def)
}

func (s *Server) handleSetActiveSkills(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "PUT only", http.StatusMethodNotAllowed)
		return
	}
	if s.fullBridge == nil {
		http.Error(w, "bridge not available", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		ChatID string   `json:"chat_id"`
		Names  []string `json:"names"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if err := s.fullBridge.SetChatActiveSkills(req.ChatID, req.Names); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleGetActiveSkills(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	if s.fullBridge == nil {
		http.Error(w, "bridge not available", http.StatusServiceUnavailable)
		return
	}
	chatID := r.URL.Query().Get("chat_id")
	writeJSON(w, map[string][]string{"names": s.fullBridge.GetChatActiveSkills(chatID)})
}

func (s *Server) handleMemoryExplicitSave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Content string `json:"content"`
		Tags    string `json:"tags"`
		// ChatID is set for a /remember typed in a chat: the fact goes into
		// the memory that chat reads. Without it, into the general memory.
		ChatID string `json:"chat_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Content == "" {
		http.Error(w, "content required", http.StatusBadRequest)
		return
	}
	if body.ChatID != "" {
		s.saveMemoryInChat(w, body.ChatID, body.Content, body.Tags)
		return
	}
	if err := s.fullBridge.SaveExplicitMemory(body.Content, body.Tags); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleMemoryExplicitDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Pattern string `json:"pattern"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Pattern == "" {
		http.Error(w, "pattern required", http.StatusBadRequest)
		return
	}
	deleted, err := s.fullBridge.DeleteExplicitMemory(body.Pattern)
	if errors.Is(err, memory.ErrNoWords) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "deleted": deleted})
}

func (s *Server) handleMemoryImportText(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Content) == "" {
		http.Error(w, "content required", http.StatusBadRequest)
		return
	}
	factsSaved, styleUpdated, err := s.fullBridge.ImportMemoryFromText(r.Context(), body.Content)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "facts_saved": factsSaved, "style_updated": styleUpdated})
}

// handleTTSSynthesize is handleTranscribe's reverse direction (text in,
// audio out instead of audio in, text out) — see internal/tts's package
// doc and docs/plans/PLAN_voice_live_mode_faz1.md's 1.3. Responds with raw
// WAV bytes rather than base64-in-JSON, mirroring how handleTranscribe
// already reads its audio input as a raw body rather than JSON+base64.
func (s *Server) handleTTSSynthesize(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Text) == "" {
		http.Error(w, "text required", http.StatusBadRequest)
		return
	}
	audio, err := s.fullBridge.SynthesizeSpeech(body.Text)
	if err != nil {
		logx.Error("Synthesize error", "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Write(audio)
}

// handleTTSFiller returns one cached, local-only "thinking" filler sound
// (Faz 3) — GET, not POST, since it takes no input.
func (s *Server) handleTTSFiller(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	audio, err := s.fullBridge.GetTTSFillerSound()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Write(audio)
}

func (s *Server) handleMemoryInsight(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		WindowDays int    `json:"window_days"`
		Lang       string `json:"lang"`
	}
	// Body is optional — a plain POST with no body just uses the default
	// window (see GenerateSelfInsight's windowDays<=0 handling) and Turkish.
	_ = json.NewDecoder(r.Body).Decode(&body)

	insight, err := s.fullBridge.GenerateSelfInsight(r.Context(), body.WindowDays, body.Lang)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "insight": insight})
}

func (s *Server) handleMemoryExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	data, err := s.fullBridge.ExportMemories()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", "attachment; filename=memories.json")
	_, _ = w.Write(data)
}

func (s *Server) handleMemoryImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.fullBridge == nil {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 50*1024*1024))
	if err != nil {
		http.Error(w, "read error", http.StatusBadRequest)
		return
	}
	res, err := s.fullBridge.ImportMemories(data)
	if errors.Is(err, memory.ErrNotAnExport) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "imported": res.Added, "skipped": res.Skipped, "failed": res.Failed})
}

func (s *Server) handleMemoryStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, s.fullBridge.GetMemoryStats())
}

// handleUsageStats serves the Settings usage-stats tab. ?days=N sets the
// lookback window (default 30).
func (s *Server) handleUsageStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	days := 30
	if raw := r.URL.Query().Get("days"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			days = parsed
		}
	}
	writeJSON(w, s.fullBridge.GetUsageStats(days))
}

func (s *Server) handleMemoryFilteredSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fullBridge == nil {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query().Get("q")
	if q == "" {
		http.Error(w, "q parameter required", http.StatusBadRequest)
		return
	}
	topK := 10
	since := r.URL.Query().Get("since")
	if since != "" {
		if _, err := time.Parse(time.RFC3339, since); err != nil {
			http.Error(w, "invalid since format: use RFC3339 (e.g. 2026-06-01T00:00:00Z)", http.StatusBadRequest)
			return
		}
	}
	tag := r.URL.Query().Get("tag")
	results := s.fullBridge.FilteredMemorySearch(q, topK, since, tag)
	if results == nil {
		writeJSON(w, []struct{}{})
		return
	}
	writeJSON(w, results)
}

// handleShutdown accepts POST and initiates graceful shutdown. The response
// is flushed before signaling so the HTTP server can complete this request
// before it stops.
//
// This only ever requests a shutdown via internal/shutdown — it used to
// *also* call s.fullBridge.Shutdown() directly first, but that ran the
// entire teardown (App.Shutdown, guarded by sync.Once) synchronously from
// inside this very HTTP handler, while the request itself was still in
// flight from the server's perspective. webserver.Stop() closes its
// listener via an async srv.Shutdown() that waits for in-flight requests to
// finish — including this one — so the two shutdown paths (the direct call
// here, and the one main()'s deferred a.Shutdown(ctx) runs) were racing
// each other with the store/WhatsApp/etc. teardown potentially running
// while the server could still be accepting other requests. sync.Once made
// a second *call* to Shutdown harmless, but didn't fix that overlap. A
// single, main()-driven shutdown path removes it entirely.
//
// Used to self-signal SIGINT via os.Process.Signal(os.Interrupt) directly —
// a silent no-op on Windows (Go's os package only implements Process.Signal
// for os.Kill there), so a Windows-hosted backend never actually stopped on
// POST /api/shutdown. shutdown.Request() has no such gap: main() selects on
// it alongside its OS signal channel on every platform.
func (s *Server) handleShutdown(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, map[string]string{"status": "shutting_down"})

	// Ask main() to run the deferred Shutdown chain (WAL checkpoint, DB
	// flush, in-flight HTTP drain). os.Exit() would skip deferred functions
	// and corrupt SQLite WAL files.
	shutdown.Request()
}

// ─── Task Lists ──────────────────────────────────────────────────

func (s *Server) handleTaskLists(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusMethodNotAllowed)
		return
	}

	switch r.Method {
	case http.MethodGet:
		writeJSON(w, s.fullBridge.ListTaskLists())
	case http.MethodPost:
		var req struct {
			ChatID     string   `json:"chat_id"`
			Title      string   `json:"title"`
			Items      []string `json:"items"`
			TaskMdPath string   `json:"task_md_path"`
			Mode       string   `json:"mode"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if req.TaskMdPath == "" && len(req.Items) == 0 {
			http.Error(w, "items or task_md_path required", http.StatusBadRequest)
			return
		}
		var tl *taskloop.TaskList
		var err error
		if req.TaskMdPath != "" {
			tl, err = s.fullBridge.CreateTaskListFromTaskMd(req.ChatID, req.Title, req.TaskMdPath)
		} else {
			tl, err = s.fullBridge.CreateTaskList(req.ChatID, req.Title, req.Items)
		}
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// An explicit mode from the create dialog overrides any "# mod:" header.
		if req.Mode != "" && tl != nil {
			if merr := s.fullBridge.SetTaskListMode(tl.ID, req.Mode); merr != nil {
				jsonError(w, merr.Error(), http.StatusInternalServerError)
				return
			}
			if fresh, ferr := s.fullBridge.GetTaskList(tl.ID); ferr == nil {
				tl = fresh
			}
		}
		writeJSON(w, tl)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleTaskLoopSettings(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusMethodNotAllowed)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, s.fullBridge.GetTaskLoopSettings())
	case http.MethodPut:
		var c config.TaskLoopConfig
		if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.UpdateTaskLoopSettings(c); err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, s.fullBridge.GetTaskLoopSettings())
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleTaskListByID(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusMethodNotAllowed)
		return
	}

	id := strings.TrimPrefix(r.URL.Path, "/api/tasklists/")
	if id == "" {
		http.Error(w, "missing id", http.StatusBadRequest)
		return
	}

	parts := strings.SplitN(id, "/", 2)
	listID := parts[0]
	subAction := ""
	if len(parts) > 1 {
		subAction = parts[1]
	}

	switch {
	case subAction == "start" && r.Method == http.MethodPost:
		// Engine.Start spawns a goroutine that outlives this handler (it
		// returns immediately after `go e.run(...)`), so r.Context() is the
		// wrong parent - net/http cancels it the instant this handler
		// returns, which raced the run loop's very first ctx.Done() check
		// and made every list pause after zero items, every time (reported
		// live: Start always immediately re-paused with 0 items processed).
		// The engine's own Stop()/active-map bookkeeping already owns the
		// list's lifecycle, so a background context here is correct, not
		// just a workaround.
		if err := s.fullBridge.StartTaskList(context.Background(), listID); err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"status": "started"})
	case subAction == "stop" && r.Method == http.MethodPost:
		s.fullBridge.StopTaskList(listID)
		writeJSON(w, map[string]string{"status": "stopped"})
	case subAction == "plan" && r.Method == http.MethodGet:
		md, err := s.fullBridge.GetTaskPlanMd(listID)
		if err != nil {
			jsonError(w, err.Error(), http.StatusNotFound)
			return
		}
		writeJSON(w, map[string]string{"plan_md": md})
	case subAction == "plan" && r.Method == http.MethodPut:
		var body struct {
			PlanMd string `json:"plan_md"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.SaveTaskPlanMd(listID, body.PlanMd); err != nil {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]string{"status": "saved"})
	case subAction == "approve-plan" && r.Method == http.MethodPost:
		if err := s.fullBridge.ApproveTaskPlan(listID); err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"status": "approved"})
	case subAction == "" && r.Method == http.MethodGet:
		tl, err := s.fullBridge.GetTaskList(listID)
		if err != nil {
			jsonError(w, err.Error(), http.StatusNotFound)
			return
		}
		writeJSON(w, tl)
	case subAction == "" && r.Method == http.MethodDelete:
		if err := s.fullBridge.DeleteTaskList(listID); err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"status": "deleted"})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

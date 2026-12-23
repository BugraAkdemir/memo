package webserver

import (
	"encoding/json"
	"net/http"
)

// MessageReading says which messages of other people an AI model may read.
type MessageReading struct {
	WhatsAppPlans bool `json:"whatsapp_plans"`
	MailAI        bool `json:"mail_ai"`
	// MailMemory: mail that may be read is also remembered.
	MailMemory bool `json:"mail_memory"`
	// The model that would read them, for the sentence next to the switch.
	// Empty means the model on this computer.
	WhatsAppReader string `json:"whatsapp_reader"`
	MailReader     string `json:"mail_reader"`
	// Automatic replies or drafts are on for this channel: a model reads its
	// messages for them, whatever the switches above say.
	WhatsAppReplies bool `json:"whatsapp_replies"`
	MailReplies     bool `json:"mail_replies"`
	// Notice: the person has not been told yet that this is off now.
	Notice bool `json:"notice"`
}

// MessageReadingPatch changes what is not nil.
type MessageReadingPatch struct {
	WhatsAppPlans *bool `json:"whatsapp_plans"`
	MailAI        *bool `json:"mail_ai"`
	MailMemory    *bool `json:"mail_memory"`
	// Told closes the notice.
	Told bool `json:"told"`
}

// MessageReadingBridge is implemented by *app.App (asserted there).
type MessageReadingBridge interface {
	MessageReading() MessageReading
	UpdateMessageReading(MessageReadingPatch) error
}

// handleMessageReading implements GET and PUT /api/message-reading.
func (s *Server) handleMessageReading(w http.ResponseWriter, r *http.Request) {
	bridge, ok := s.bridge.(MessageReadingBridge)
	if !ok {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPut:
		var patch MessageReadingPatch
		if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
			jsonError(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if err := bridge.UpdateMessageReading(patch); err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, bridge.MessageReading())
}

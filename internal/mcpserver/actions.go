// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	netmail "net/mail"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// GroupActions holds the tools that act on the user's behalf
// (PLAN_mcp_server.md step 6). Opt-in, and every single call needs the
// user's approval — whatever Memo's own auto/full-auto permission
// settings say, and whatever "always allow" was chosen in a Memo chat.
//
// create_routine and cancel_routine are deliberately not here, although
// the plan listed them: a routine created from a chat runs later as a Memo
// agent turn with its tools auto-approved (CreateRoutineFromChat), so
// letting an outside agent write one would hand it unapproved tool use —
// shell included — at a time of its choosing.
const GroupActions = "actions"

func init() {
	groupTools[GroupActions] = []string{"mail_send", "mail_save_draft", "whatsapp_send", "telegram_send", "add_calendar_event"}
	nativeTools["add_calendar_event"] = addCalendarEventTool()
}

func needsApproval(tool string) bool { return slices.Contains(groupTools[GroupActions], tool) }

// approvalTimeout is how long a call waits for the user. It ends just before
// the minute after which many agents (Codex among them) give a tool call up:
// an approval that comes when nobody is waiting any more would look like a
// sent mail and be none. A var only for the tests.
var approvalTimeout = 55 * time.Second

// ApprovalAnswer is how a question to the user ended.
type ApprovalAnswer int

const (
	ApprovalRefused ApprovalAnswer = iota
	ApprovalGranted
	ApprovalExpired // nobody answered in time
)

// Why an approval can no longer be answered (App.ResolveMCPApproval).
var (
	ErrApprovalExpired  = errors.New("this call has expired; nothing was sent")
	ErrApprovalAnswered = errors.New("this call was answered already")
)

// ApprovalRequest is one call as the user is asked about it.
type ApprovalRequest struct {
	Tool string
	// Fields are the call's arguments, who it goes to first.
	Fields []ApprovalField
	// Message is the same as plain text in the user's language, for places
	// that can only show a text (an agent's own window, the terminal).
	Message string
}

// ApprovalField is one argument in readable form.
type ApprovalField struct {
	Name  string `json:"name"` // the tool's argument name: to, subject, body…
	Value string `json:"value"`
	// Cut is how many characters of a long text are left out of Value.
	Cut int `json:"cut,omitempty"`
}

// ApprovalBackend asks the user in Memo itself (the desktop app and the
// approvals API), for clients that cannot show an MCP elicitation, and knows
// what the ids in a call stand for.
type ApprovalBackend interface {
	RequestApproval(ctx context.Context, c Client, r ApprovalRequest) (ApprovalAnswer, error)
	// MailAccount returns the address behind an account id, "" if unknown.
	MailAccount(id string) string
	// ResolveChat finds the WhatsApp chat an agent named (a name, a number
	// or an id): the id the message really goes to and the chat's name.
	ResolveChat(chat string) (id, name string, err error)
	// Localize picks the text in the language of Memo's interface.
	Localize(tr, en string) string
}

type approvedKey struct{}

// withApproved marks ctx as carrying the user's approval for this one call.
func withApproved(ctx context.Context) context.Context {
	return context.WithValue(ctx, approvedKey{}, true)
}

// Approved reports whether the user approved the call ctx belongs to. The
// backend refuses any non-read-only tool without it.
func Approved(ctx context.Context) bool {
	v, _ := ctx.Value(approvedKey{}).(bool)
	return v
}

// ── what the user is shown ───────────────────────────────────────────────

type argKind int

const (
	argLine      argKind = iota // one line
	argText                     // a message
	argAddresses                // a list of mail addresses
	argTime                     // a date with a time
)

type actionArg struct {
	key      string
	kind     argKind
	required bool
}

var mailArgs = []actionArg{
	{"to", argAddresses, true},
	{"cc", argAddresses, false},
	{"account_id", argLine, true},
	{"subject", argLine, false},
	{"in_reply_to", argLine, false},
	{"body", argText, true},
}

// actionArgs lists every argument an action may carry, in the order the user
// sees them: recipients first. An argument that is not here is refused, not
// ignored — otherwise it could reach the tool without being shown (Go's JSON
// decoder also takes "TO" for "to").
var actionArgs = map[string][]actionArg{
	"mail_send":       mailArgs,
	"mail_save_draft": mailArgs,
	"whatsapp_send":   {{"jid", argLine, true}, {"text", argText, true}},
	"telegram_send":   {{"text", argText, true}},

	"add_calendar_event": {{"title", argLine, true}, {"start", argTime, true}, {"end", argTime, false}, {"description", argText, false}},
}

const (
	maxActionRecipients = 50   // the mail tools' own limit
	maxShownRecipients  = 4000 // characters; more cannot be checked by a person
	maxShownText        = 20000
	maxTextInMessage    = 3000
)

// newApproval checks a call and prepares the question about it. It returns
// the arguments to run the tool with: exactly what the user is shown, no
// more.
func newApproval(b Backend, c Client, tool string, raw json.RawMessage) (ApprovalRequest, json.RawMessage, error) {
	none := ApprovalRequest{}
	var given map[string]json.RawMessage
	if json.Unmarshal(raw, &given) != nil {
		return none, nil, errors.New("the arguments are not a JSON object")
	}
	args := actionArgs[tool]
	names := make([]string, len(args))
	for i, a := range args {
		names[i] = a.key
	}
	for key := range given {
		if !slices.Contains(names, key) {
			return none, nil, fmt.Errorf("there is no argument %q; use %s", key, strings.Join(names, ", "))
		}
	}

	r := ApprovalRequest{Tool: tool}
	clean := map[string]any{}
	recipients, recipientChars := 0, 0
	for _, a := range args {
		value, shown, err := actionValue(b, a, given[a.key])
		if err != nil {
			return none, nil, err
		}
		if value == nil {
			if a.required {
				return none, nil, fmt.Errorf("%s is required", a.key)
			}
			continue
		}
		clean[a.key] = value
		field := ApprovalField{Name: a.key}
		field.Value, field.Cut = shorten(readable(shown), maxShownText)
		if list, ok := value.([]string); ok {
			recipients += len(list)
			recipientChars += utf8.RuneCountInString(shown)
		}
		r.Fields = append(r.Fields, field)
	}
	if recipients > maxActionRecipients || recipientChars > maxShownRecipients {
		return none, nil, fmt.Errorf("these %d recipients cannot all be shown to the user for approval; send to fewer at a time (at most %d)", recipients, maxActionRecipients)
	}
	r.Message = approvalMessage(b, c.Name, r)
	out, err := json.Marshal(clean)
	return r, out, err
}

// actionValue reads one argument: the value for the tool (nil if absent or
// empty) and the text for the user.
func actionValue(b Backend, a actionArg, raw json.RawMessage) (any, string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, "", nil
	}
	if a.kind == argAddresses {
		var list []string
		if json.Unmarshal(raw, &list) != nil {
			return nil, "", fmt.Errorf("%s must be a list of mail addresses", a.key)
		}
		if len(list) == 0 {
			return nil, "", nil
		}
		shown := make([]string, len(list))
		for i, s := range list {
			addr, err := netmail.ParseAddress(s)
			if err != nil || strings.ContainsAny(s, "\r\n") {
				return nil, "", fmt.Errorf("%s: %q is not a mail address", a.key, s)
			}
			// The address first: a display name can say anything.
			shown[i] = addr.Address
			if addr.Name != "" {
				shown[i] += " (" + strings.Join(strings.Fields(addr.Name), " ") + ")"
			}
		}
		return list, strings.Join(shown, "\n"), nil
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return nil, "", fmt.Errorf("%s must be a text", a.key)
	}
	if strings.TrimSpace(s) == "" {
		return nil, "", nil
	}
	if a.kind == argLine && strings.ContainsAny(s, "\r\n") {
		return nil, "", fmt.Errorf("%s must be a single line", a.key)
	}
	if a.kind == argTime {
		t, err := parseEventTime(s)
		if err != nil {
			return nil, "", fmt.Errorf("%s: %w", a.key, err)
		}
		return t.Format(time.RFC3339), b.Localize(weekdaysTR[t.Weekday()], t.Weekday().String()) + ", " + t.Format("2006-01-02 15:04"), nil
	}
	switch a.key {
	case "account_id":
		if address := b.MailAccount(s); address != "" {
			return s, address, nil
		}
	case "jid":
		id, name, err := b.ResolveChat(s)
		if err != nil {
			return nil, "", err
		}
		if name != "" {
			return id, id + " (" + strings.Join(strings.Fields(name), " ") + ")", nil
		}
		return id, id, nil
	}
	return s, s, nil
}

// readable replaces characters that are invisible or reorder the text around
// them: with those, what the user reads is not what is sent.
func readable(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)) {
			return unicode.ReplacementChar
		}
		return r
	}, strings.ReplaceAll(s, "\r\n", "\n"))
}

// shorten cuts s to limit characters and says how many are missing.
func shorten(s string, limit int) (string, int) {
	r := []rune(s)
	if len(r) <= limit {
		return s, 0
	}
	return string(r[:limit]), len(r) - limit
}

// actionTitles and argLabels are Turkish and English.
var actionTitles = map[string][2]string{
	"mail_send":       {"%q mail göndermek istiyor", "%q wants to send an email"},
	"mail_save_draft": {"%q mail taslağı kaydetmek istiyor", "%q wants to save an email draft"},
	"whatsapp_send":   {"%q WhatsApp mesajı göndermek istiyor", "%q wants to send a WhatsApp message"},
	"telegram_send":   {"%q Telegram botundan sana mesaj göndermek istiyor", "%q wants to send you a message through your Telegram bot"},

	"add_calendar_event": {"%q takvimine bir etkinlik eklemek istiyor", "%q wants to add an event to your calendar"},
}

var argLabels = map[string][2]string{
	"to":          {"Kime", "To"},
	"cc":          {"Bilgi (Cc)", "Cc"},
	"jid":         {"Kime", "To"},
	"account_id":  {"Gönderen hesap", "From account"},
	"subject":     {"Konu", "Subject"},
	"in_reply_to": {"Yanıtlanan mail", "In reply to"},
	"title":       {"Başlık", "Title"},
	"start":       {"Başlangıç", "Start"},
	"end":         {"Bitiş", "End"},
}

func approvalMessage(b Backend, clientName string, r ApprovalRequest) string {
	var sb strings.Builder
	title := actionTitles[r.Tool]
	fmt.Fprintf(&sb, b.Localize(title[0], title[1])+"\n", clientName)
	for _, f := range r.Fields {
		label, ok := argLabels[f.Name]
		if ok {
			fmt.Fprintf(&sb, "\n%s: %s", b.Localize(label[0], label[1]), strings.ReplaceAll(f.Value, "\n", ", "))
			continue
		}
		text, cut := shorten(f.Value, maxTextInMessage)
		fmt.Fprintf(&sb, "\n\n%s", text)
		if cut += f.Cut; cut > 0 {
			fmt.Fprintf(&sb, b.Localize("… (%d karakter daha var, burada gösterilmiyor)", "… (%d more characters, not shown here)"), cut)
		}
	}
	sb.WriteString("\n\n" + b.Localize("Yalnız bunu sen istediysen onayla.", "Approve only if you asked for this."))
	return sb.String()
}

// ── asking ───────────────────────────────────────────────────────────────

// approveSchema asks for nothing: accepting the question is the approval. A
// checkbox on top of it was easy to miss, and an accepted call counted as
// refused.
var approveSchema = json.RawMessage(`{"type":"object","properties":{}}`)

// approve asks the user about one call and waits at most approvalTimeout.
func approve(ctx context.Context, b Backend, c Client, req *mcp.CallToolRequest, r ApprovalRequest) (ApprovalAnswer, error) {
	wait, cancel := context.WithTimeout(ctx, approvalTimeout)
	defer cancel()
	go reportWaiting(wait, req)
	answer, err := ask(wait, b, c, req.Session, r)
	if ctx.Err() != nil {
		// The agent gave the call up; nobody would see that it ran.
		return ApprovalRefused, nil
	}
	return answer, err
}

// askFirst asks the user about one call of an action. It returns the
// arguments to run it with, exactly what the user was shown, or the answer for
// the agent when it must not run.
func askFirst(ctx context.Context, b Backend, c Client, req *mcp.CallToolRequest, name string, args json.RawMessage) (json.RawMessage, *mcp.CallToolResult) {
	question, clean, err := newApproval(b, c, name, args)
	if err != nil {
		return nil, textResult(true, "%s was not run: %v", name, err)
	}
	answer, err := approve(ctx, b, c, req, question)
	switch {
	case err != nil:
		return nil, textResult(true, "could not ask the user for approval: %v", err)
	case answer == ApprovalExpired:
		return nil, textResult(true, "Nobody answered the approval question within %d seconds, so nothing was sent or saved. "+
			"This is not a refusal: ask the user to approve it (in your window or in Memo), then call %s again.",
			int(approvalTimeout.Seconds()), name)
	case answer != ApprovalGranted:
		return nil, textResult(true, "The user did not approve %s. Do not retry it unless the user asks again.", name)
	}
	if _, ok := mayUse(b, c, name); !ok {
		return nil, textResult(true, "%s", noLongerAllowed)
	}
	return clean, nil
}

// ask puts the question to the person: in the client's own window when it
// supports elicitation, otherwise in Memo.
func ask(ctx context.Context, b Backend, c Client, ss *mcp.ServerSession, r ApprovalRequest) (ApprovalAnswer, error) {
	if ss != nil {
		if ip := ss.InitializeParams(); ip != nil && ip.Capabilities != nil && ip.Capabilities.Elicitation != nil {
			res, err := ss.Elicit(ctx, &mcp.ElicitParams{Message: r.Message, RequestedSchema: approveSchema})
			if err == nil {
				if yes, ok := res.Content["approve"].(bool); res.Action != "accept" || (ok && !yes) {
					return ApprovalRefused, nil
				}
				return ApprovalGranted, nil
			}
			if ctx.Err() != nil {
				return ApprovalExpired, nil
			}
			// The client advertised elicitation but could not show it:
			// fall back to asking in Memo.
		}
	}
	return b.RequestApproval(ctx, c, r)
}

// reportWaiting tells a client that asked for progress that the call is
// alive; clients that allow it extend their own time limit then.
func reportWaiting(ctx context.Context, req *mcp.CallToolRequest) {
	token := req.Params.GetProgressToken()
	if token == nil || req.Session == nil {
		return
	}
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for n := 1; ; n++ {
		_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
			ProgressToken: token,
			Progress:      float64(n),
			Message:       "Waiting for the user's approval",
		})
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"encoding/json"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// toolText is what other agents read about a tool of Memo's registry. The
// registry's own texts are written for Memo's chat model: partly Turkish, and
// naming tools and limits an MCP client does not have. An agent picks its
// tools by these words, so every exposed registry tool has an entry here
// (tooltext_test.go checks that, and that the text is plain English).
type toolText struct {
	description string
	schema      string // "" keeps the registry's schema
}

const (
	accountArg = `"account_id":{"type":"string","description":"Account id from mail_accounts"}`
	mailSchema = `{"type":"object","properties":{` + accountArg + `,"to":{"type":"array","items":{"type":"string"},"description":"Mail addresses"},"cc":{"type":"array","items":{"type":"string"}},"subject":{"type":"string"},"body":{"type":"string","description":"Plain text"},"in_reply_to":{"type":"string","description":"message_id of the mail this answers, from mail_read"}},"required":["account_id","to","subject","body"]}`
	limitArg   = `"limit":{"type":"integer","description":"How many, at most"}`
)

var toolTexts = map[string]toolText{
	"web_search": {
		"Search the web (free, no API key) and get titles, links and short excerpts. Use it for anything that may have changed since your training: news, versions, prices, documentation. Read the promising results with fetch_page.",
		`{"type":"object","properties":{"query":{"type":"string","description":"A few keywords, like in a search engine"},"max_results":{"type":"integer","description":"1 to 10, default 5"}},"required":["query"]}`,
	},
	"fetch_page": {
		"Read a web page as Markdown. Pages that need JavaScript are opened in a real browser when one is installed. A long page comes in parts: the end of the result says how much is left and which offset to ask for next.",
		`{"type":"object","properties":{"url":{"type":"string","description":"Full address, with https://"},"offset":{"type":"integer","description":"Character to start at, from the end of the previous part (default 0)"},"max_chars":{"type":"integer","description":"Length of one part (default 8000, at most 20000)"}},"required":["url"]}`,
	},

	"get_calendar_events": {
		"List events and reminders in the user's Memo calendar. Use it when the user asks what is planned or when a date matters. Without arguments: from yesterday to seven days ahead. Times are the user's local time.",
		`{"type":"object","properties":{"from":{"type":"string","description":"First day, YYYY-MM-DD, or a time as YYYY-MM-DDTHH:MM (local)"},"to":{"type":"string","description":"Last day, YYYY-MM-DD, or a time as YYYY-MM-DDTHH:MM (local)"}}}`,
	},
	"check_availability": {
		"Tell when the user is busy and which working hours they set, without titles, for a range of at most 31 days. Use it before proposing a time.",
		`{"type":"object","properties":{"from":{"type":"string","description":"Start, RFC 3339 with time zone, e.g. 2026-05-04T09:00:00+03:00"},"to":{"type":"string","description":"End, RFC 3339 with time zone"}},"required":["from","to"]}`,
	},
	"list_routines": {
		"List the scheduled routines Memo runs for the user: what each one does, when it runs and whether it is on.",
		"",
	},

	"dev_status": {
		"Summarize uncommitted work across all projects set up in Memo, not only the current folder. Use it when the user asks where they left off.",
		"",
	},
	"git_project_status": {
		"Show the branch, status and recent commits of another project set up in Memo.",
		`{"type":"object","properties":{"project_id":{"type":"string","description":"The id in the project folder's .memo/project.json"}},"required":["project_id"]}`,
	},

	"mail_accounts": {
		"List the user's connected mail accounts (id, address). Call it first; the other mail tools need an account id.",
		"",
	},
	"mail_inbox": {
		"List the newest mails of an account: sender, subject, date and seq_num. Open one with mail_read.",
		`{"type":"object","properties":{` + accountArg + `,` + limitArg + `},"required":["account_id"]}`,
	},
	"mail_search": {
		"Search an account's mails for plain words (no search operators). Returns seq_num for mail_read.",
		`{"type":"object","properties":{` + accountArg + `,"query":{"type":"string"},` + limitArg + `},"required":["account_id","query"]}`,
	},
	"mail_read": {
		"Read one mail as text, with its message_id and the list of attachments. A long mail comes in parts; text_note then says which offset to ask for next.",
		`{"type":"object","properties":{` + accountArg + `,"seq_num":{"type":"integer","minimum":1,"description":"From mail_inbox or mail_search"},"offset":{"type":"integer","description":"Character to start at (default 0)"}},"required":["account_id","seq_num"]}`,
	},
	"mail_download_attachment": {
		"Save an attachment of a mail on this computer and get its path; small text files are returned as text too.",
		`{"type":"object","properties":{` + accountArg + `,"seq_num":{"type":"integer","minimum":1},"part":{"type":"string","description":"part_id or filename from mail_read"}},"required":["account_id","seq_num","part"]}`,
	},
	"mail_send": {
		"Send a mail from the user's account. The user is asked to approve every call and sees recipients and text first. Only when the user asked for it.",
		mailSchema,
	},
	"mail_save_draft": {
		"Save a mail as a draft in the user's account without sending it. The user is asked to approve every call. The safer choice when the user has not said to send.",
		mailSchema,
	},

	"whatsapp_latest": {
		"List the user's most recent WhatsApp chats with their ids and last messages.",
		`{"type":"object","properties":{` + limitArg + `}}`,
	},
	"whatsapp_messages": {
		"Read the latest messages of one WhatsApp chat.",
		`{"type":"object","properties":{"jid":{"type":"string","description":"Chat id from whatsapp_latest, a phone number, or the chat's name"},` + limitArg + `},"required":["jid"]}`,
	},
	"whatsapp_search": {
		"Search the user's WhatsApp messages for a word or phrase.",
		`{"type":"object","properties":{"query":{"type":"string"},` + limitArg + `},"required":["query"]}`,
	},
	"whatsapp_send": {
		"Send a WhatsApp message as the user. The user is asked to approve every call and sees the recipient and the text first. Only when the user asked for it.",
		`{"type":"object","properties":{"jid":{"type":"string","description":"Chat id from whatsapp_latest, a phone number, or the chat's name"},"text":{"type":"string"}},"required":["jid","text"]}`,
	},
	"telegram_send": {
		"Send the user a message through their own Telegram bot, for example when a long task is done. It cannot reach anybody else. The user is asked to approve every call.",
		`{"type":"object","properties":{"text":{"type":"string","description":"At most 4096 characters"}},"required":["text"]}`,
	},

	"twin_contacts": {
		"List the people the user linked in Memo, with their ids and working hours.",
		"",
	},
	"contact_timeline": {
		"Read the dated history with one person across mail and messages.",
		`{"type":"object","properties":{"contact_id":{"type":"string","description":"From twin_contacts"}},"required":["contact_id"]}`,
	},
	"twin_commitments": {
		"List open promises: answers the user waits for and things the user promised.",
		`{"type":"object","properties":{"contact_id":{"type":"string","description":"Only this person, from twin_contacts"}}}`,
	},
	"twin_pending_actions": {
		"List reply drafts Memo prepared that wait for the user's decision.",
		"",
	},
}

// reachesOutside reports whether a tool talks to something outside this
// computer (openWorldHint).
func reachesOutside(name string) bool {
	for _, g := range []string{GroupWeb, GroupMail, GroupMessages, GroupActions} {
		if slices.Contains(groupTools[g], name) {
			return true
		}
	}
	return false
}

// annotationsFor are the hints a client uses to decide whether to ask its
// user before a call. Left out, a hint means the worst: "destructive" and
// "open world".
func annotationsFor(name string, readOnly bool) *mcp.ToolAnnotations {
	outside := reachesOutside(name)
	a := &mcp.ToolAnnotations{ReadOnlyHint: readOnly, OpenWorldHint: &outside}
	if readOnly || name == "mail_save_draft" {
		notDestructive := false
		a.DestructiveHint = &notDestructive
	}
	return a
}

// registryTool describes a registry tool to an MCP client.
func registryTool(spec ToolSpec) *mcp.Tool {
	tool := &mcp.Tool{
		Name:        spec.Name,
		Description: spec.Description,
		InputSchema: spec.InputSchema,
		Annotations: annotationsFor(spec.Name, spec.ReadOnly),
	}
	if t, ok := toolTexts[spec.Name]; ok {
		tool.Description = t.description
		if t.schema != "" {
			tool.InputSchema = json.RawMessage(t.schema)
		}
	}
	return tool
}

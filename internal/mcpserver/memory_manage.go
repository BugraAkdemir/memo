// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// memory_list, memory_update and memory_forget: without them "I use pnpm now,
// not yarn" could only be saved as a second fact next to the wrong one.
//
// They change saved facts only, in the pool saves go to. Every call resolves
// that pool again, so an agent in one project cannot reach the general memory
// or another project by an id it has seen somewhere.

// MemoryID is the short id an agent sees for a saved fact, made from the
// store's own unique id. It never changes and is never given to another fact.
func MemoryID(uuid string) string {
	sum := sha256.Sum256([]byte(uuid))
	return hex.EncodeToString(sum[:4])
}

// ErrUnknownMemory: no saved fact with that id in the pool of the call.
var ErrUnknownMemory = errors.New("there is no saved fact with this id in the memory of this workspace; take the id from memory_list or memory_search. Facts of other projects can only be changed from there")

// SavedMemory is what became of a memory_save.
type SavedMemory struct {
	ID  string // of the saved fact, or of the one that was there already
	New bool
	// Similar is the text of a fact that says nearly the same, when that is
	// why nothing was saved; empty when the very same fact exists.
	Similar string
}

// folderTag marks the folder outside Memo projects a fact was saved from.
const folderTag = "dir:"

// SavedInFolder is the folder outside Memo projects a fact was saved from,
// "" if none is known.
func SavedInFolder(tags string) string {
	_, folder := cutFolderTag(tags)
	return folder
}

// cutFolderTag takes the folder out of a memory's tags.
func cutFolderTag(tags string) (rest, folder string) {
	if !strings.Contains(tags, folderTag) {
		return tags, ""
	}
	var keep []string
	for _, t := range strings.Split(tags, ",") {
		if f, ok := strings.CutPrefix(strings.TrimSpace(t), folderTag); ok {
			folder = f
		} else {
			keep = append(keep, t)
		}
	}
	return strings.Join(keep, ","), folder
}

var memoryListKinds = []string{"fact", MemoryKindRule, MemoryKindDecision, MemoryKindSource, MemoryKindConversation}

func init() {
	yes, no := true, false
	nativeTools["memory_list"] = nativeTool{
		tool: mcp.Tool{
			Name: "memory_list",
			Description: "List what is in Memo's memory for this workspace, newest first, optionally one kind only. " +
				"Use it to see what was decided lately, or to find the #id of a saved fact for memory_update or memory_forget.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"kind":{"type":"string","enum":["fact","rule","decision","source","conversation"],"description":"Leave out for everything"},"limit":{"type":"integer","description":"How many, at most (default 20, max 50)"},"offset":{"type":"integer","description":"How many to skip, to read on"}}}`),
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: &no, OpenWorldHint: &no},
		},
		handler: memoryListHandler,
	}
	nativeTools["memory_update"] = nativeTool{
		tool: mcp.Tool{
			Name: "memory_update",
			Description: "Correct a saved fact, rule or decision that is no longer true, by its #id. The new text replaces the old one, also in the user's memory notes. " +
				"Use it when the user says that something changed.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string","description":"The #id from memory_list, memory_known_facts or memory_search"},"content":{"type":"string","description":"The whole new text"}},"required":["id","content"]}`),
			Annotations: &mcp.ToolAnnotations{DestructiveHint: &yes, IdempotentHint: true, OpenWorldHint: &no},
		},
		handler: memoryUpdateHandler,
	}
	nativeTools["memory_forget"] = nativeTool{
		tool: mcp.Tool{
			Name:        "memory_forget",
			Description: "Remove one saved fact, by its #id, from Memo's memory and the user's memory notes. Only when the user asks to forget it or it is plainly wrong; if it changed, use memory_update.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string","description":"The #id from memory_list, memory_known_facts or memory_search"}},"required":["id"]}`),
			Annotations: &mcp.ToolAnnotations{DestructiveHint: &yes, IdempotentHint: true, OpenWorldHint: &no},
		},
		handler: memoryForgetHandler,
	}
}

func memoryListHandler(b Backend, c Client) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var args struct {
			Kind   string `json:"kind"`
			Limit  int    `json:"limit"`
			Offset int    `json:"offset"`
		}
		if json.Unmarshal(orEmpty(req.Params.Arguments), &args) != nil {
			return textResult(true, "kind is a text, limit and offset are numbers"), nil
		}
		kind := strings.ToLower(strings.TrimSpace(args.Kind))
		if kind != "" && !slices.Contains(memoryListKinds, kind) {
			return textResult(true, "kind must be one of %s, or left out", strings.Join(memoryListKinds, ", ")), nil
		}
		a := resolveMemoryAccess(ctx, b, c, req.Session)
		if r := memoryPrecheck(b, a); r != nil {
			return r, nil
		}
		a = a.writable()
		limit, offset := clampLimit(args.Limit, 20, 50), max(args.Offset, 0)
		// One more than asked for tells whether there is a next page.
		items, err := b.ListMemories(ctx, a, kind, offset, limit+1)
		if err != nil {
			return textResult(true, "listing the memory failed: %v", err), nil
		}
		more := len(items) > limit
		if more {
			items = items[:limit]
		}
		text := formatItems(a, items, "Nothing here yet.")
		if more {
			return textResult(false, "%sThere is more: call memory_list with offset=%d.", text, offset+limit), nil
		}
		return textResult(false, "%s", text), nil
	}
}

func memoryUpdateHandler(b Backend, c Client) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var args struct {
			ID      string `json:"id"`
			Content string `json:"content"`
		}
		_ = json.Unmarshal(orEmpty(req.Params.Arguments), &args)
		id, content := cleanMemoryID(args.ID), strings.TrimSpace(args.Content)
		if id == "" || content == "" {
			return textResult(true, "id and content are required"), nil
		}
		if len([]rune(content)) > maxSavedMemory {
			return textResult(true, "content is too long (max %d characters); save a short fact instead", maxSavedMemory), nil
		}
		a := resolveMemoryAccess(ctx, b, c, req.Session)
		if r := memoryPrecheck(b, a); r != nil {
			return r, nil
		}
		old, err := b.UpdateMemory(ctx, a.writable(), id, content)
		if err != nil {
			return textResult(true, "nothing was changed: %v", err), nil
		}
		return textResult(false, "Updated #%s in %s. It said: %q", id, a.writable().describe(), old.Content), nil
	}
}

func memoryForgetHandler(b Backend, c Client) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var args struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(orEmpty(req.Params.Arguments), &args)
		id := cleanMemoryID(args.ID)
		if id == "" {
			return textResult(true, "id is required"), nil
		}
		a := resolveMemoryAccess(ctx, b, c, req.Session)
		if r := memoryPrecheck(b, a); r != nil {
			return r, nil
		}
		old, err := b.ForgetMemory(ctx, a.writable(), id)
		if err != nil {
			return textResult(true, "nothing was removed: %v", err), nil
		}
		return textResult(false, "Removed #%s from %s. It said: %q. If that was a mistake, save it again.", id, a.writable().describe(), old.Content), nil
	}
}

func cleanMemoryID(s string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(s), "#"))
}

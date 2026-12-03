// SPDX-License-Identifier: AGPL-3.0-or-later

package replcli

import (
	"context"
	"net/http"
)

// NotesPool is one memory notes folder.
type NotesPool struct {
	Name      string `json:"name"`
	ProjectID string `json:"project_id"`
	Dir       string `json:"dir"`
}

// NotesSyncReport is what one notes sync did.
type NotesSyncReport struct {
	Imported int      `json:"imported"`
	Updated  int      `json:"updated"`
	Moved    int      `json:"moved"`
	Retired  int      `json:"retired"`
	Exported int      `json:"exported"`
	Removed  int      `json:"removed"`
	Files    []string `json:"files"`
}

// NotesVaultLink is one folder linked into an Obsidian vault.
type NotesVaultLink struct {
	Pool   string `json:"pool"`
	Link   string `json:"link"`
	Target string `json:"target"`
	Status string `json:"status"`
}

// MemoryNotesPools lists the memory notes folders.
func (c *Client) MemoryNotesPools(ctx context.Context) ([]NotesPool, error) {
	var out struct {
		Pools []NotesPool `json:"pools"`
	}
	err := c.doJSON(ctx, http.MethodGet, "/api/memory/notes", nil, &out)
	return out.Pools, err
}

// SyncMemoryNotes runs one notes sync now.
func (c *Client) SyncMemoryNotes(ctx context.Context) (NotesSyncReport, error) {
	var rep NotesSyncReport
	err := c.doJSON(ctx, http.MethodPost, "/api/memory/notes/sync", map[string]any{}, &rep)
	return rep, err
}

// LinkMemoryNotesVault links the notes folders into an Obsidian vault.
func (c *Client) LinkMemoryNotesVault(ctx context.Context, vault string) ([]NotesVaultLink, error) {
	var out struct {
		Links []NotesVaultLink `json:"links"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/api/memory/notes/vault", map[string]string{"vault": vault}, &out)
	return out.Links, err
}

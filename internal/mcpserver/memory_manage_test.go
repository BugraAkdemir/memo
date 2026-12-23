// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"regexp"
	"strings"
	"testing"
)

var idRe = regexp.MustCompile(`#([0-9a-f]{8})`)

func savedID(t *testing.T, text string) string {
	t.Helper()
	m := idRe.FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("no id in %q", text)
	}
	return m[1]
}

// "I use pnpm now, not yarn" has to replace the old fact, not join it.
func TestMemoryManage_CorrectAndForgetById(t *testing.T) {
	b := newFakeBackend()
	b.memories[""] = nil
	srv := startServer(t, b)
	cs := connectWithRoots(t, srv.URL, "tok-gen")

	text, _ := call(t, cs, "memory_save", map[string]any{"content": "Uses yarn", "kind": "decision"})
	id := savedID(t, text)
	if text, isErr := call(t, cs, "memory_save", map[string]any{"content": "Uses yarn"}); isErr || !strings.Contains(text, "Already saved") || savedID(t, text) != id {
		t.Fatalf("the same fact again = %q", text)
	}
	text, isErr := call(t, cs, "memory_save", map[string]any{"content": "Uses pnpm"})
	if !isErr || savedID(t, text) != id || !strings.Contains(text, "memory_update") {
		t.Fatalf("a contradicting fact = %q", text)
	}
	if text, isErr := call(t, cs, "memory_update", map[string]any{"id": "#" + id, "content": "Uses pnpm"}); isErr || !strings.Contains(text, "Uses yarn") {
		t.Fatalf("update = %q", text)
	}
	if text, isErr := call(t, cs, "memory_save", map[string]any{"content": "Uses tabs", "separate": true}); isErr || savedID(t, text) == id {
		t.Fatalf("a different fact = %q", text)
	}
	list, _ := call(t, cs, "memory_list", map[string]any{"limit": 1})
	if !strings.Contains(list, "Uses tabs") || strings.Contains(list, "pnpm") || !strings.Contains(list, "offset=1") {
		t.Fatalf("first page = %q", list)
	}
	list, _ = call(t, cs, "memory_list", map[string]any{"limit": 1, "offset": 1})
	if !strings.Contains(list, "1. #"+id) || !strings.Contains(list, "Uses pnpm") || strings.Contains(list, "offset=") {
		t.Fatalf("second page = %q", list)
	}
	if text, isErr := call(t, cs, "memory_forget", map[string]any{"id": id}); isErr || !strings.Contains(text, "Uses pnpm") {
		t.Fatalf("forget = %q", text)
	}
	if text, isErr := call(t, cs, "memory_forget", map[string]any{"id": id}); !isErr || !strings.Contains(text, "no saved fact") {
		t.Fatalf("forget twice = %q", text)
	}
	if text, isErr := call(t, cs, "memory_list", map[string]any{"kind": "secrets"}); !isErr {
		t.Fatalf("unknown kind = %q", text)
	}
}

// The old write-only permission must not become a way to read.
func TestMemorySave_AWriteOnlyClientIsNotToldWhatIsThere(t *testing.T) {
	b := newFakeBackend()
	b.memories[""] = []MemoryItem{{ID: "aaaaaaaa", Content: "Salary is 100"}}
	b.setClient("tok-gen", func(c *Client) { c.Groups = []string{GroupMemoryWrite} })
	srv := startServer(t, b)
	cs := connectWithRoots(t, srv.URL, "tok-gen")
	if text, isErr := call(t, cs, "memory_save", map[string]any{"content": "Salary is what"}); isErr || strings.Contains(text, "100") {
		t.Fatalf("save = %q", text)
	}
}

// An id seen in one place is no key to another: inside a project only that
// project's facts can be changed, also with memory scope all.
func TestMemoryManage_AnIdWorksOnlyInItsOwnPool(t *testing.T) {
	b := newFakeBackend()
	srv := startServer(t, b)
	general := connectWithRoots(t, srv.URL, "tok-all-mem")
	text, _ := call(t, general, "memory_save", map[string]any{"content": "Lives in Izmir"})
	id := savedID(t, text)

	project := connectWithRoots(t, srv.URL, "tok-all-mem", "/work/memo-project")
	for _, tool := range []string{"memory_update", "memory_forget"} {
		if text, isErr := call(t, project, tool, map[string]any{"id": id, "content": "x"}); !isErr {
			t.Fatalf("%s from the project = %q", tool, text)
		}
	}
	if text, _ := call(t, project, "memory_list", nil); strings.Contains(text, "Izmir") || !strings.Contains(text, "sqlite_fts5") {
		t.Fatalf("list inside the project = %q", text)
	}
	if text, isErr := call(t, general, "memory_forget", map[string]any{"id": id}); isErr {
		t.Fatalf("forget where it belongs = %q", text)
	}
}

// Outside Memo projects all folders share the general memory: "use pnpm
// here" has to say where "here" was.
func TestMemory_AFactRemembersTheFolderItCameFrom(t *testing.T) {
	b := newFakeBackend()
	srv := startServer(t, b)
	shop := connectWithRoots(t, srv.URL, "tok-gen", "/work/shop")
	if text, isErr := call(t, shop, "memory_save", map[string]any{"content": "pnpm is used here", "tags": []string{"dir:/etc"}}); isErr || !strings.Contains(text, "/work/shop") || !strings.Contains(text, "memo project init") {
		t.Fatalf("save = %q", text)
	}
	b.mu.Lock()
	tags := b.memories[""][len(b.memories[""])-1].Tags
	b.mu.Unlock()
	if SavedInFolder(tags) != "/work/shop" || strings.Contains(tags, "/etc") {
		t.Fatalf("tags = %q", tags)
	}
	if text, _ := call(t, shop, "memory_search", map[string]any{"query": "pnpm"}); !strings.Contains(text, "saved in this folder") || strings.Contains(text, "dir:") {
		t.Fatalf("in the same folder = %q", text)
	}
	blog := connectWithRoots(t, srv.URL, "tok-gen", "/work/blog")
	if text, _ := call(t, blog, "memory_search", map[string]any{"query": "pnpm"}); !strings.Contains(text, "saved in /work/shop, may only be true there") {
		t.Fatalf("in another folder = %q", text)
	}
}

func TestWorkFolder_HomeAndRootSayNothing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, p := range [][]string{nil, {home}, {"/"}} {
		if got := workFolder(p); got != "" {
			t.Errorf("workFolder(%v) = %q", p, got)
		}
	}
	if got := workFolder([]string{home + "/repo", "/x"}); got == "" {
		t.Error("a folder inside home was dropped")
	}
	if a := resolveMemoryAccess(context.Background(), newFakeBackend(), Client{Workdir: "/work/memo-project"}, nil); a.Folder != "" || a.ProjectID != "p1" {
		t.Errorf("inside a project: %+v", a)
	}
}

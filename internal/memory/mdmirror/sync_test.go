// SPDX-License-Identifier: AGPL-3.0-or-later

package mdmirror

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"memo/internal/memory"
)

type env struct {
	t      *testing.T
	ctx    context.Context
	st     *memory.Store
	pools  []Pool
	base   string
	embeds atomic.Int32
}

func newEnv(t *testing.T) *env {
	t.Helper()
	root := t.TempDir()
	e := &env{t: t, ctx: context.Background(), base: filepath.Join(root, "mirror-state.json")}
	st, err := memory.NewStore(memory.StoreConfig{Dir: filepath.Join(root, "db"), Dimension: 3,
		EmbeddingFunc: func(_ context.Context, s string) ([]float32, error) {
			e.embeds.Add(1)
			return []float32{1, float32(len(s) % 7), 0.5}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e.st = st
	e.pools = []Pool{
		{ProjectID: "", Name: "Hafıza", Dir: filepath.Join(root, "notes")},
		{ProjectID: "p-memo", Name: "memo", Dir: filepath.Join(root, "memo", ".memo", "memory")},
		{ProjectID: "p-shop", Name: "shop", Dir: filepath.Join(root, "shop", ".memo", "memory")},
	}
	return e
}

func (e *env) sync() Report {
	e.t.Helper()
	rep, err := Sync(e.ctx, e.st, LangFor("tr"), e.pools, e.base, "2026-12-04")
	if err != nil {
		e.t.Fatalf("sync: %v", err)
	}
	return rep
}

func (e *env) path(pool int, note string) string {
	return filepath.Join(e.pools[pool].Dir, FileName(note))
}

func (e *env) read(pool int, note string) string {
	e.t.Helper()
	data, err := os.ReadFile(e.path(pool, note))
	if err != nil {
		e.t.Fatal(err)
	}
	return string(data)
}

func (e *env) write(pool int, note, content string) {
	e.t.Helper()
	if err := os.MkdirAll(e.pools[pool].Dir, 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(e.path(pool, note), []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) edit(pool int, note, old, new string) {
	e.t.Helper()
	c := e.read(pool, note)
	if !strings.Contains(c, old) {
		e.t.Fatalf("%q not in %s:\n%s", old, note, c)
	}
	e.write(pool, note, strings.Replace(c, old, new, 1))
}

func (e *env) pinned(projectID string) map[string]memory.PinnedEntry {
	e.t.Helper()
	rs, err := e.st.ListPinned(e.ctx, memory.ProjectScope(projectID))
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[string]memory.PinnedEntry{}
	for _, r := range rs {
		out[r.Content] = r
	}
	return out
}

func (e *env) save(projectID, content, tags string) {
	e.t.Helper()
	if err := e.st.SaveExplicit(e.ctx, memory.ProjectScope(projectID), content, tags); err != nil {
		e.t.Fatal(err)
	}
}

// savingStore has the user save a note while the sync embeds the first new line.
type savingStore struct {
	Store
	save func()
	once sync.Once
}

func (s *savingStore) InsertPinned(ctx context.Context, w memory.PinnedWrite) (int64, string, error) {
	s.once.Do(s.save)
	return s.Store.InsertPinned(ctx, w)
}

// Embedding a pasted list takes a while and the user goes on writing. What they
// saved in that time was overwritten with the note as it was before.
func TestSync_KeepsWhatTheUserSavesMeanwhile(t *testing.T) {
	const note = "memo - Kurallar"
	e := newEnv(t)
	e.save("p-memo", "Deploy cuma yapılmaz", "rule")
	e.save("p-memo", "Eski kural", "rule")
	e.save("p-memo", "Dallar kısa ömürlü", "rule")
	e.sync()
	// Memo forgot two rules and learned one; the user added one by hand.
	old := e.pinned("p-memo")
	if err := e.st.RetirePinned(e.ctx, []int64{old["Eski kural"].RowID, old["Dallar kısa ömürlü"].RowID}); err != nil {
		t.Fatal(err)
	}
	e.save("p-memo", "Node 22 kullanılır", "rule")
	e.write(1, note, e.read(1, note)+"- Testler önce koşar\n")

	// While that line is embedded they add another and rewrite one Memo forgot.
	st := &savingStore{Store: e.st, save: func() {
		e.edit(1, note, "Dallar kısa ömürlü", "Dallar bir gün yaşar")
		e.write(1, note, e.read(1, note)+"- Dal adları küçük harf\n")
	}}
	if _, err := Sync(e.ctx, st, LangFor("tr"), e.pools, e.base, "2026-12-04"); err != nil {
		t.Fatal(err)
	}
	c := e.read(1, note)
	for _, want := range []string{"- Deploy cuma yapılmaz #kural ^m-", "- Testler önce koşar ^m-", "- Node 22 kullanılır #kural ^m-", "- Dallar bir gün yaşar #kural ^m-", "- Dal adları küçük harf\n"} {
		if !strings.Contains(c, want) {
			t.Errorf("%q is not in the note", want)
		}
	}
	if strings.Contains(c, "Eski kural") {
		t.Error("the rule Memo forgot is still in the note")
	}

	e.sync()
	rows, err := e.st.ListPinned(e.ctx, memory.ProjectScope("p-memo"))
	if err != nil {
		t.Fatal(err)
	}
	var have []string
	for _, r := range rows {
		have = append(have, r.Content)
	}
	slices.Sort(have)
	if want := []string{"Dal adları küçük harf", "Dallar bir gün yaşar", "Deploy cuma yapılmaz", "Node 22 kullanılır", "Testler önce koşar"}; !slices.Equal(have, want) {
		t.Errorf("Memo remembers %q, want %q", have, want)
	}
	if rep := e.sync(); rep.Changed() {
		t.Errorf("not settled: %s", rep)
	}
	if t.Failed() {
		t.Logf("the note:\n%s", c)
	}
}

func TestSync_FirstRunExportsByKindAndIsIdempotent(t *testing.T) {
	e := newEnv(t)
	e.save("", "Editörüm Helix", "")
	e.save("", "Cevaplar kısa olsun", "rule")
	e.save("p-memo", "Kullanıcı tablo seviyor", "auto-extracted")
	e.save("p-memo", "Codex roots göndermiyor", "mcp,mcp:c1a2,agent:claude-code")

	rep := e.sync()
	if rep.Exported != 4 {
		t.Fatalf("first run: %s", rep)
	}
	if c := e.read(0, "Bilgiler"); !strings.Contains(c, "- Editörüm Helix ^m-") || !strings.Contains(c, `üst: "[[Hafıza]]"`) {
		t.Fatalf("facts note:\n%s", c)
	}
	if c := e.read(0, "Kurallar"); !strings.Contains(c, "- Cevaplar kısa olsun #kural ^m-") {
		t.Fatalf("rules note:\n%s", c)
	}
	ai := e.read(1, "memo - AI notları")
	if !strings.Contains(ai, "(ai · ") || !strings.Contains(ai, "Kullanıcı tablo seviyor") || !strings.Contains(ai, "(ai: claude-code · ") {
		t.Fatalf("ai note:\n%s", ai)
	}
	hub := e.read(1, "memo")
	if !strings.Contains(hub, "memo: hub") || !strings.Contains(hub, "[[Hafıza]]") || !strings.Contains(hub, "- [[memo - AI notları]]") {
		t.Fatalf("project hub:\n%s", hub)
	}
	if g := e.read(0, "Hafıza"); !strings.Contains(g, "- [[Kurallar]]") {
		t.Fatalf("general hub:\n%s", g)
	}
	// No memories in shop: no folder made for it.
	if _, err := os.Stat(e.pools[2].Dir); !os.IsNotExist(err) {
		t.Fatal("empty project got a folder")
	}

	before := e.embeds.Load()
	if rep := e.sync(); rep.Changed() {
		t.Fatalf("second sync changed things: %s", rep)
	}
	if e.embeds.Load() != before {
		t.Fatal("second sync re-embedded")
	}
}

func TestSync_UserEditsAddsDeletesAndMoves(t *testing.T) {
	e := newEnv(t)
	e.save("p-memo", "Deploy cuma yapılmaz", "rule")
	e.save("p-memo", "Paket yöneticisi pnpm", "")
	e.sync()

	// Edit text: updated in place, searchable, the old text gone.
	e.edit(1, "memo - Kurallar", "Deploy cuma yapılmaz", "Deploy cuma ve cumartesi yapılmaz")
	// New line without an id.
	e.edit(1, "memo - Bilgiler", "- Paket yöneticisi pnpm", "- Node sürümü 22\n- Paket yöneticisi pnpm")
	rep := e.sync()
	if rep.Updated != 1 || rep.Imported != 1 {
		t.Fatalf("edit+add: %s", rep)
	}
	p := e.pinned("p-memo")
	if _, ok := p["Deploy cuma ve cumartesi yapılmaz"]; !ok {
		t.Fatalf("edit not in store: %v", p)
	}
	if r := p["Node sürümü 22"]; r.MDID == "" || r.ProjectID != "p-memo" || r.MDNote != "memo - Bilgiler" {
		t.Fatalf("added = %+v", r)
	}
	if !strings.Contains(e.read(1, "memo - Bilgiler"), "- Node sürümü 22 ^m-") {
		t.Fatal("id not written back into the note")
	}
	lex, _ := e.st.RetrieveLexicalContext(e.ctx, memory.ProjectScope("p-memo"), "cumartesi", 5)
	if len(lex) != 1 {
		t.Fatalf("search misses the edit: %+v", lex)
	}

	// Move between notes of the same project: no re-embed.
	rule := e.pinned("p-memo")["Deploy cuma ve cumartesi yapılmaz"]
	c := e.read(1, "memo - Kurallar")
	line := ""
	for _, l := range strings.Split(c, "\n") {
		if strings.Contains(l, rule.MDID) {
			line = l
		}
	}
	e.write(1, "memo - Kurallar", strings.Replace(c, line+"\n", "", 1))
	e.write(1, "memo · Deploy", "# Deploy\n"+line+"\n")
	before := e.embeds.Load()
	rep = e.sync()
	if rep.Moved != 1 || rep.Retired != 0 || e.embeds.Load() != before {
		t.Fatalf("move within project: %s (embeds %d→%d)", rep, before, e.embeds.Load())
	}
	if r := e.pinned("p-memo")["Deploy cuma ve cumartesi yapılmaz"]; r.RowID != rule.RowID || r.MDNote != "memo · Deploy" {
		t.Fatalf("after move = %+v", r)
	}
	if !strings.Contains(e.read(1, "memo"), "- [[memo · Deploy]]") {
		t.Fatal("hub does not link the user's new note")
	}

	// Move to another project's folder: the memory changes project.
	e.write(1, "memo · Deploy", "# Deploy\n")
	e.write(2, "shop - Kurallar", line+"\n")
	rep = e.sync()
	if rep.Moved != 1 || rep.Retired != 0 {
		t.Fatalf("move across projects: %s", rep)
	}
	if r := e.pinned("p-shop")["Deploy cuma ve cumartesi yapılmaz"]; r.RowID != rule.RowID {
		t.Fatalf("not moved to shop: %+v", e.pinned("p-shop"))
	}

	// Delete a line: soft delete in the store.
	e.edit(1, "memo - Bilgiler", "- Node sürümü 22", "- (silindi)")
	e.edit(1, "memo - Bilgiler", "- (silindi)", "")
	rep = e.sync()
	if rep.Retired != 1 {
		t.Fatalf("delete: %s", rep)
	}
	if _, ok := e.pinned("p-memo")["Node sürümü 22"]; ok {
		t.Fatal("deleted line still pinned")
	}
}

func TestSync_MemoSideChangesReachTheNotes(t *testing.T) {
	e := newEnv(t)
	e.save("", "Editörüm Helix", "")
	e.sync()

	// Memo deletes a fact (the desktop's delete is a hard delete): it must
	// leave the note, not come back from it.
	r := e.pinned("")["Editörüm Helix"]
	if _, err := e.st.DeleteByUUIDs(e.ctx, []string{r.UUID}); err != nil {
		t.Fatal(err)
	}
	rep := e.sync()
	if rep.Removed != 1 || rep.Imported != 0 {
		t.Fatalf("memo delete: %s", rep)
	}
	if strings.Contains(e.read(0, "Bilgiler"), "Helix") {
		t.Fatal("deleted fact still in the note")
	}

	// Memo adds a fact: it lands in its kind's note.
	e.save("", "Kahve yerine çay", "auto-extracted")
	if rep := e.sync(); rep.Exported != 1 {
		t.Fatalf("memo add: %s", rep)
	}
	if !strings.Contains(e.read(0, "AI notları"), "Kahve yerine çay") {
		t.Fatal("new fact not exported")
	}
}

func TestSync_UserEditWinsOverMemoDelete(t *testing.T) {
	e := newEnv(t)
	e.save("", "Editörüm Vim", "")
	e.sync()
	r := e.pinned("")["Editörüm Vim"]
	if _, err := e.st.DeleteByUUIDs(e.ctx, []string{r.UUID}); err != nil {
		t.Fatal(err)
	}
	e.edit(0, "Bilgiler", "Editörüm Vim", "Editörüm Helix")
	if rep := e.sync(); rep.Imported != 1 || rep.Removed != 0 {
		t.Fatalf("edit after delete: %s", rep)
	}
	if _, ok := e.pinned("")["Editörüm Helix"]; !ok {
		t.Fatal("the user's edit was lost")
	}
}

func TestSync_DecorationIsNotAnEdit(t *testing.T) {
	e := newEnv(t)
	e.save("p-memo", "Codex roots göndermiyor", "")
	e.sync()
	e.edit(1, "memo - Bilgiler", "Codex roots", "[[Codex]] roots")
	before := e.embeds.Load()
	if rep := e.sync(); rep.Updated != 0 || e.embeds.Load() != before {
		t.Fatalf("adding a link re-indexed: %s", rep)
	}
}

func TestSync_DeletedFolderIsNotAMassDelete(t *testing.T) {
	e := newEnv(t)
	e.save("p-memo", "Bir", "")
	e.save("p-memo", "İki", "rule")
	e.sync()
	if err := os.RemoveAll(e.pools[1].Dir); err != nil {
		t.Fatal(err)
	}
	rep := e.sync()
	if rep.Retired != 0 || rep.Exported != 2 {
		t.Fatalf("deleted folder: %s", rep)
	}
	if len(e.pinned("p-memo")) != 2 {
		t.Fatal("memories lost")
	}
	if !strings.Contains(e.read(1, "memo - Kurallar"), "İki #kural") {
		t.Fatal("not written back")
	}
}

func TestSync_DuplicateIdsAndHubListsAreSafe(t *testing.T) {
	e := newEnv(t)
	e.save("", "Bir", "")
	e.sync()
	c := e.read(0, "Bilgiler")
	var line string
	for _, l := range strings.Split(c, "\n") {
		if strings.HasPrefix(l, "- Bir ") {
			line = l
		}
	}
	// The user copies the line (same id) into another note and edits it.
	e.write(0, "Genel · Kopya", strings.Replace(line, "Bir", "Bir buçuk", 1)+"\n")
	rep := e.sync()
	if rep.Imported != 1 || rep.Updated != 0 {
		t.Fatalf("duplicate id: %s", rep)
	}
	p := e.pinned("")
	if len(p) != 2 || p["Bir"].MDID == p["Bir buçuk"].MDID {
		t.Fatalf("pinned = %+v", p)
	}
	// Hub list items are links, never memories.
	for content := range p {
		if strings.Contains(content, "[[") || strings.HasPrefix(content, "Genel") {
			t.Fatalf("hub link imported as memory: %q", content)
		}
	}
	if rep := e.sync(); rep.Changed() {
		t.Fatalf("not settled: %s", rep)
	}
}

func TestRelated_ReadsTheHubInEitherLanguage(t *testing.T) {
	e := newEnv(t)
	e.write(2, "shop", "---\nmemo: hub\nilişkili: [\"[[memo]]\", \"[[api|API]]\"]\n---\n# shop\n")
	if got := Related(e.pools[2]); len(got) != 2 || got[0] != "memo" || got[1] != "api" {
		t.Fatalf("tr = %v", got)
	}
	e.write(1, "memo", "---\nmemo: hub\nrelated: [[shop]]\n---\n")
	if got := Related(e.pools[1]); len(got) != 1 || got[0] != "shop" {
		t.Fatalf("en = %v", got)
	}
	if got := Related(e.pools[0]); got != nil {
		t.Fatalf("no hub = %v", got)
	}
}

func TestLinkVault_LinksEveryPoolOnceAndLeavesOthersAlone(t *testing.T) {
	e := newEnv(t)
	vault := t.TempDir()
	links, err := LinkVault(vault, "Memo hafızası", e.pools)
	if err != nil || len(links) != 3 {
		t.Fatalf("%+v %v", links, err)
	}
	for _, l := range links {
		if l.Status != "created" {
			t.Fatalf("%+v", l)
		}
	}
	// A note written through the link is in the pool's folder.
	if err := os.WriteFile(filepath.Join(vault, "Memo hafızası", "memo", "x.md"), []byte("- a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.pools[1].Dir, "x.md")); err != nil {
		t.Fatal("link does not reach the pool folder")
	}
	// Second run: nothing new; a foreign folder with a pool's name is kept.
	if err := os.RemoveAll(filepath.Join(vault, "Memo hafızası", "shop")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(vault, "Memo hafızası", "shop"), 0o755); err != nil {
		t.Fatal(err)
	}
	links, _ = LinkVault(vault, "Memo hafızası", e.pools)
	if links[0].Status != "exists" || links[1].Status != "exists" || !strings.Contains(links[2].Status, "left alone") {
		t.Fatalf("second run: %+v", links)
	}
	if _, err := LinkVault(filepath.Join(vault, "missing"), "x", e.pools); err == nil {
		t.Fatal("missing vault accepted")
	}
}

func TestSync_ProjectNotesAreGitignoredOnce(t *testing.T) {
	e := newEnv(t)
	memoDir := filepath.Dir(e.pools[1].Dir)
	if err := os.MkdirAll(memoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memoDir, ".gitignore"), []byte("permissions.json\ncache/"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.save("p-memo", "Bir", "")
	e.sync()
	gi, _ := os.ReadFile(filepath.Join(memoDir, ".gitignore"))
	if string(gi) != "permissions.json\ncache/\n# Memo memory notes (personal); remove this line to commit them\nmemory/\n" {
		t.Fatalf(".gitignore:\n%s", gi)
	}
	// The user takes the line out to share the notes: Memo does not re-add it.
	if err := os.WriteFile(filepath.Join(memoDir, ".gitignore"), []byte("permissions.json\ncache/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.save("p-memo", "İki", "")
	e.sync()
	if gi, _ := os.ReadFile(filepath.Join(memoDir, ".gitignore")); strings.Contains(string(gi), "memory/") {
		t.Fatal("re-added after the user removed it")
	}
	// The general pool is not a project: nothing written next to it.
	if _, err := os.Stat(filepath.Join(filepath.Dir(e.pools[0].Dir), ".gitignore")); !os.IsNotExist(err) {
		t.Fatal("gitignore written for the general pool")
	}
}

func TestSync_HubDropsLinksToDeletedNotesOnly(t *testing.T) {
	e := newEnv(t)
	e.write(0, "Genel · Test", "- bir not\n")
	e.sync()
	hub := e.read(0, "Hafıza")
	if !strings.Contains(hub, "- [[Genel · Test]]") {
		t.Fatalf("hub:\n%s", hub)
	}
	// The user also links a note that does not exist yet, in their own words.
	e.write(0, "Hafıza", hub+"Plan: [[Gelecek not]]\n- [[Gelecek not|takma ad]]\n")
	if err := os.Remove(e.path(0, "Genel · Test")); err != nil {
		t.Fatal(err)
	}
	e.sync()
	hub = e.read(0, "Hafıza")
	if strings.Contains(hub, "[[Genel · Test]]") || !strings.Contains(hub, "Plan: [[Gelecek not]]") || !strings.Contains(hub, "- [[Gelecek not|takma ad]]") {
		t.Fatalf("hub after delete:\n%s", hub)
	}
}

// Notes written under the older naming ("General memory", "General memory ·
// Facts", "memo · Kurallar") get the short names on the next sync: same
// memories, same rows, links and headings follow; a note the user named
// on their own keeps its name.
func TestSync_RenamesOlderNoteNamesWithoutLosingMemories(t *testing.T) {
	e := newEnv(t)
	e.save("", "Editörüm Helix", "")
	e.save("p-memo", "Deploy cuma yapılmaz", "rule")
	e.write(0, "Go - Rules", "- benim kendi notum\n")
	e.sync()
	before := map[string]int64{"Editörüm Helix": e.pinned("")["Editörüm Helix"].RowID, "Deploy cuma yapılmaz": e.pinned("p-memo")["Deploy cuma yapılmaz"].RowID}

	// Lay the folders out the way an older version (in English) wrote them.
	legacy := func(pool int, from, to string, links map[string]string) {
		c := e.read(pool, from)
		c = strings.Replace(c, "\n# "+from+"\n", "\n# "+to+"\n", 1)
		for o, n := range links {
			c = strings.ReplaceAll(c, "[["+o+"]]", "[["+n+"]]")
		}
		if err := os.Remove(e.path(pool, from)); err != nil {
			t.Fatal(err)
		}
		e.write(pool, to, c)
	}
	general := map[string]string{"Hafıza": "General memory", "Bilgiler": "General memory · Facts"}
	legacy(0, "Bilgiler", "General memory · Facts", general)
	legacy(0, "Hafıza", "General memory", general)
	legacy(1, "memo - Kurallar", "memo · Kurallar", map[string]string{"memo - Kurallar": "memo · Kurallar", "Hafıza": "General memory"})
	legacy(1, "memo", "memo", map[string]string{"memo - Kurallar": "memo · Kurallar", "Hafıza": "General memory"})

	rep := e.sync()
	if rep.Imported != 0 || rep.Retired != 0 || rep.Removed != 0 {
		t.Fatalf("rename must not import, retire or remove: %+v", rep)
	}
	for c, id := range before {
		rows := e.pinned("")
		if _, ok := rows[c]; !ok {
			rows = e.pinned("p-memo")
		}
		if rows[c].RowID != id {
			t.Fatalf("%q: row %d, want %d", c, rows[c].RowID, id)
		}
	}
	for _, gone := range []struct {
		pool int
		name string
	}{{0, "General memory · Facts"}, {0, "General memory"}, {1, "memo · Kurallar"}} {
		if _, err := os.Stat(e.path(gone.pool, gone.name)); !os.IsNotExist(err) {
			t.Fatalf("%s still there (%v)", gone.name, err)
		}
	}
	if c := e.read(0, "Bilgiler"); !strings.Contains(c, "Editörüm Helix ^m-") || !strings.Contains(c, "[[Hafıza]]") || !strings.Contains(c, "\n# Bilgiler\n") {
		t.Fatalf("Bilgiler:\n%s", c)
	}
	if c := e.read(0, "Hafıza"); !strings.Contains(c, "[[Bilgiler]]") || strings.Contains(c, "General memory") {
		t.Fatalf("hub:\n%s", c)
	}
	if c := e.read(1, "memo - Kurallar"); !strings.Contains(c, "Deploy cuma yapılmaz") {
		t.Fatalf("memo - Kurallar:\n%s", c)
	}
	if c := e.read(1, "memo"); !strings.Contains(c, "[[memo - Kurallar]]") || !strings.Contains(c, "[[Hafıza]]") || strings.Contains(c, "·") {
		t.Fatalf("project hub:\n%s", c)
	}
	if c := e.read(0, "Go - Rules"); !strings.Contains(c, "benim kendi notum") {
		t.Fatalf("user's own note changed:\n%s", c)
	}

	// Idempotent: a second sync changes nothing.
	if rep := e.sync(); rep.Imported+rep.Retired+rep.Removed+rep.Moved+rep.Exported != 0 {
		t.Fatalf("second sync: %+v", rep)
	}
}

func TestLangFor_FollowsTheUILanguageThenTheSystemLocale(t *testing.T) {
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	t.Setenv("LANG", "tr_TR.UTF-8")
	if l := LangFor(""); l.General != "Hafıza" {
		t.Fatalf("system tr: %q", l.General)
	}
	if l := LangFor("en"); l.General != "Memory" {
		t.Fatalf("ui en: %q", l.General)
	}
	if l := LangFor("tr-TR"); l.Titles[KindRule] != "Kurallar" {
		t.Fatalf("tr-TR: %q", l.Titles[KindRule])
	}
	t.Setenv("LANG", "C")
	if l := LangFor(""); l.General != "Memory" {
		t.Fatalf("C locale: %q", l.General)
	}
}

// Switching the interface language renames Memo's own notes, the general
// hub included.
func TestSync_LanguageSwitchRenamesTheHubToo(t *testing.T) {
	e := newEnv(t)
	e.pools[0].Name = "Memory"
	e.save("", "Editörüm Helix", "")
	if _, err := Sync(e.ctx, e.st, LangFor("en"), e.pools, e.base, "2026-12-04"); err != nil {
		t.Fatal(err)
	}
	if c := e.read(0, "Memory"); !strings.Contains(c, "[[Facts]]") {
		t.Fatalf("en hub:\n%s", c)
	}
	e.pools[0].Name = "Hafıza"
	if rep := e.sync(); rep.Imported+rep.Retired+rep.Removed != 0 {
		t.Fatalf("switch: %+v", rep)
	}
	for _, gone := range []string{"Memory", "Facts"} {
		if _, err := os.Stat(e.path(0, gone)); !os.IsNotExist(err) {
			t.Fatalf("%s still there (%v)", gone, err)
		}
	}
	if c := e.read(0, "Hafıza"); !strings.Contains(c, "[[Bilgiler]]") || !strings.Contains(c, "\n# Hafıza\n") {
		t.Fatalf("tr hub:\n%s", c)
	}
	if c := e.read(0, "Bilgiler"); !strings.Contains(c, "Editörüm Helix") || !strings.Contains(c, "[[Hafıza]]") {
		t.Fatalf("Bilgiler:\n%s", c)
	}
}

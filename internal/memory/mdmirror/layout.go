// SPDX-License-Identifier: AGPL-3.0-or-later

package mdmirror

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"memo/internal/fileutil"
)

// Pool is one memory pool and the folder its notes live in.
type Pool struct {
	ProjectID string // "" = the general pool
	Name      string // hub note name: the project's name, or Lang.General
	Dir       string
}

// hubKey marks a hub note in its frontmatter; hubs are navigation only,
// their list items are links, not memories.
const hubKey = "memo"

func isHub(n *Note) bool { return n.Frontmatter()[hubKey] == "hub" }

// FileName turns a note name into a safe file name.
func FileName(note string) string {
	r := strings.NewReplacer("/", "-", `\`, "-", ":", "-", "*", "-", "?", "", `"`, "", "<", "", ">", "", "|", "-")
	return strings.TrimSpace(r.Replace(note)) + ".md"
}

// TopicNote is the default note for kind in a pool: "Kurallar" in the
// general pool, "memo - Kurallar" in a project (whose folder may be linked
// into the same Obsidian vault as the general one).
func TopicNote(l Lang, pool Pool, kind Kind) string {
	if pool.ProjectID == "" {
		return noteName(l.Titles[kind])
	}
	return noteName(pool.Name + NoteSep + l.Titles[kind])
}

// noteName is the name a note gets back when its file is read: the file
// name without ".md", so names Memo creates survive a round trip.
func noteName(name string) string { return strings.TrimSuffix(FileName(name), ".md") }

// folder is one pool's notes as read from disk.
type folder struct {
	pool  Pool
	notes map[string]*Note // by note name
	order []string         // note names, sorted
	hub   string           // hub note name, "" if none
	dirty map[string]bool
	sigs  map[string]string // note name -> content as read (to skip unchanged writes)
	// again: Memo's changes to a note, for write to make once more when the
	// user saved that note in the meantime.
	again map[string][]func(*Note)
	// gone: files of notes renamed in this sync, removed after the
	// new files are written.
	gone []string
}

// readFolder parses every .md file directly in the pool's folder. A
// missing folder is an empty one.
func readFolder(p Pool) (*folder, error) {
	f := &folder{pool: p, notes: map[string]*Note{}, dirty: map[string]bool{}, sigs: map[string]string{}, again: map[string][]func(*Note){}}
	ents, err := os.ReadDir(p.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(p.Dir, e.Name()))
		if err != nil {
			return nil, err
		}
		name := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		n := Parse(name, string(data))
		f.notes[name] = n
		f.sigs[name] = string(data)
		if isHub(n) && f.hub == "" {
			f.hub = name
		}
	}
	f.sort()
	return f, nil
}

func (f *folder) sort() {
	f.order = f.order[:0]
	for name := range f.notes {
		f.order = append(f.order, name)
	}
	sort.Strings(f.order)
}

// memoryNotes are the notes whose list items are memories (all but hubs).
func (f *folder) memoryNotes() []*Note {
	var out []*Note
	for _, name := range f.order {
		if n := f.notes[name]; !isHub(n) {
			out = append(out, n)
		}
	}
	return out
}

// note returns the named note, creating a topic note under the hub.
func (f *folder) note(l Lang, name string) *Note {
	if n, ok := f.notes[name]; ok {
		return n
	}
	content := fmt.Sprintf("---\n%s: \"[[%s]]\"\n---\n# %s\n%s\n\n", l.Parent, f.pool.Name, name, l.Comment)
	n := Parse(name, content)
	f.notes[name] = n
	f.dirty[name] = true
	f.sort()
	return n
}

// ensureHub creates the hub note when missing and links every note from
// it. Existing links and anything the user wrote in the hub stay.
func (f *folder) ensureHub(l Lang, general string) {
	if f.hub == "" {
		name := noteName(f.pool.Name)
		var b strings.Builder
		fmt.Fprintf(&b, "---\n%s: hub\n", hubKey)
		if f.pool.ProjectID != "" {
			fmt.Fprintf(&b, "%s: []\n", l.Related)
		}
		fmt.Fprintf(&b, "---\n# %s\n", name)
		if f.pool.ProjectID != "" {
			fmt.Fprintf(&b, l.Intro+"\n\n", "[["+general+"]]")
		} else {
			fmt.Fprintf(&b, "%s\n\n", l.Comment)
		}
		f.notes[name] = Parse(name, b.String())
		f.hub = name
		f.dirty[name] = true
		f.sort()
	}
	hub := f.notes[f.hub]
	// Drop the "- [[name]]" lines Memo wrote for notes that are gone. Only
	// that exact form is touched; links the user wrote elsewhere stay.
	kept := hub.Lines[:0]
	for _, l := range hub.Lines {
		if name, ok := hubLink(l.Raw); ok && f.notes[name] == nil && name != f.hub {
			f.dirty[f.hub] = true
			continue
		}
		kept = append(kept, l)
	}
	hub.Lines = kept
	content := hub.Format()
	for _, name := range f.order {
		if name == f.hub || strings.Contains(content, "[["+name+"]]") {
			continue
		}
		// A hub's list items are links, never memories: plain raw lines.
		hub.Lines = append(hub.Lines, Line{Raw: "- [[" + name + "]]"})
		content += "[[" + name + "]]"
		f.dirty[f.hub] = true
	}
}

// write saves every changed note atomically and returns the paths written.
func (f *folder) write() ([]string, error) {
	var written []string
	for name := range f.dirty {
		n := f.notes[name]
		path := filepath.Join(f.pool.Dir, FileName(name))
		// Embedding what is new takes its time, and the user goes on writing. What
		// they saved since the note was read stays, with Memo's changes made to it.
		// (Not while notes are renamed: their content is not in the new file yet.)
		if now, err := os.ReadFile(path); err == nil && string(now) != f.sigs[name] && len(f.gone) == 0 {
			if isHub(n) {
				continue // the next sync links what is missing
			}
			n = Parse(name, string(now))
			for _, change := range f.again[name] {
				change(n)
			}
			f.notes[name], f.sigs[name] = n, string(now)
		}
		out := n.Format()
		if out == f.sigs[name] {
			continue
		}
		if err := os.MkdirAll(f.pool.Dir, 0o755); err != nil {
			return written, err
		}
		if f.pool.ProjectID != "" {
			ignoreInProjectGit(f.pool.Dir)
		}
		if err := fileutil.AtomicWrite(path, []byte(out), 0o644); err != nil {
			return written, err
		}
		f.sigs[name] = out
		written = append(written, path)
	}
	f.dirty = map[string]bool{}
	for _, old := range f.gone {
		if f.notes[old] == nil {
			if err := os.Remove(filepath.Join(f.pool.Dir, FileName(old))); err != nil && !errors.Is(err, os.ErrNotExist) {
				return written, err
			}
		}
	}
	f.gone = nil
	return written, nil
}

// rename moves a note to a new name (and file) in memory; write() writes the
// new file and then removes the old one.
func (f *folder) rename(oldName, newName string, content string) {
	delete(f.notes, oldName)
	delete(f.sigs, oldName)
	delete(f.dirty, oldName)
	f.notes[newName] = Parse(newName, content)
	f.dirty[newName] = true
	f.gone = append(f.gone, oldName)
	if f.hub == oldName {
		f.hub = newName
	}
	f.sort()
}

// migrateNames renames notes written under older naming — "General memory",
// "General memory · Decisions", "memo · Kurallar", or another language's
// titles — to the current ones ("Hafıza", "Kararlar", "memo - Kurallar"),
// and rewrites the [[links]] and headings that named them. A note whose new
// name is already taken is left as it is. Memories keep their ids, so the
// sync that follows sees them as moved, never as deleted and re-added.
func migrateNames(folders []*folder, l Lang) {
	links := map[string]string{} // old note name -> new
	for _, f := range folders {
		if f.pool.ProjectID == "" && f.hub != "" {
			want := noteName(f.pool.Name)
			if f.hub != want && legacyGeneral[f.hub] && f.notes[want] == nil {
				links[f.hub] = want
			}
		}
		for _, name := range slices.Clone(f.order) {
			kind := NoteKind(name)
			if kind == "" || isHub(f.notes[name]) {
				continue
			}
			want := TopicNote(l, f.pool, kind)
			if want != name && f.notes[want] == nil && isMemoTopicName(l, f.pool, name, kind) {
				links[name] = want
			}
		}
	}
	if len(links) == 0 {
		return
	}
	for _, f := range folders {
		for _, name := range slices.Clone(f.order) {
			content := f.notes[name].Format()
			fixed := content
			for old, want := range links {
				fixed = strings.ReplaceAll(fixed, "[["+old+"]]", "[["+want+"]]")
				fixed = strings.ReplaceAll(fixed, "[["+old+"|", "[["+want+"|")
				fixed = strings.ReplaceAll(fixed, "[["+old+"#", "[["+want+"#")
			}
			want, renamed := links[name]
			if renamed {
				fixed = strings.Replace(fixed, "\n# "+name+"\n", "\n# "+want+"\n", 1)
				f.rename(name, want, fixed)
			} else if fixed != content {
				f.notes[name] = Parse(name, fixed)
				f.dirty[name] = true
			}
		}
	}
}

// isMemoTopicName reports whether name is a topic note name Memo itself
// wrote for kind in this pool under some naming — so a note the user named
// on their own ("Kurallar taslak", "Go - Rules" in the general pool) is
// never renamed.
func isMemoTopicName(l Lang, pool Pool, name string, kind Kind) bool {
	prefixes := []string{""}
	if pool.ProjectID == "" {
		for g := range legacyGeneral {
			prefixes = append(prefixes, g+legacyNoteSep)
		}
		prefixes = append(prefixes, pool.Name+legacyNoteSep)
	} else {
		prefixes = append(prefixes, noteName(pool.Name)+legacyNoteSep, noteName(pool.Name)+NoteSep)
	}
	for _, other := range langs {
		for _, p := range prefixes {
			if name == noteName(p+other.Titles[kind]) {
				return true
			}
		}
	}
	return false
}

// Related returns the names a pool's hub note lists as related projects
// ("ilişkili: [[[memo]], [[shop]]]" or "related: …"), without brackets.
func Related(p Pool) []string {
	f, err := readFolder(p)
	if err != nil || f.hub == "" {
		return nil
	}
	fm := f.notes[f.hub].Frontmatter()
	var out []string
	for _, l := range langs {
		for _, g := range wikiRe.FindAllStringSubmatch(fm[l.Related], -1) {
			if name := strings.TrimSpace(g[1]); name != "" {
				out = append(out, name)
			}
		}
	}
	return out
}

// ignoreInProjectGit keeps a project's memory notes out of its git
// repository by default: they hold personal notes, and .memo/ itself is
// usually committed. It adds "memory/" to <project>/.memo/.gitignore once;
// the user may remove the line to share the notes with the repository.
func ignoreInProjectGit(dir string) {
	memoDir := filepath.Dir(dir)
	if filepath.Base(memoDir) != ".memo" || filepath.Base(dir) != "memory" {
		return
	}
	path := filepath.Join(memoDir, ".gitignore")
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return
	}
	marker := ".memory-notes-gitignored"
	if _, err := os.Stat(filepath.Join(memoDir, "cache", marker)); err == nil {
		return // added once already; the user may have taken it out on purpose
	}
	for _, l := range strings.Split(string(data), "\n") {
		if t := strings.TrimSpace(l); t == "memory/" || t == "memory" || t == "/memory/" {
			return
		}
	}
	out := string(data)
	if out != "" && !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	out += "# Memo memory notes (personal); remove this line to commit them\nmemory/\n"
	if fileutil.AtomicWrite(path, []byte(out), 0o644) == nil {
		_ = os.MkdirAll(filepath.Join(memoDir, "cache"), 0o755)
		_ = os.WriteFile(filepath.Join(memoDir, "cache", marker), nil, 0o644)
	}
}

// hubLink reads a hub line Memo writes, "- [[name]]".
func hubLink(raw string) (string, bool) {
	if !strings.HasPrefix(raw, "- [[") || !strings.HasSuffix(raw, "]]") {
		return "", false
	}
	name := strings.TrimSuffix(strings.TrimPrefix(raw, "- [["), "]]")
	if strings.ContainsAny(name, "[]|#") {
		return "", false
	}
	return name, true
}

package agent

import (
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"memo/internal/agent/tools"
)

// This file is about what ONE turn changed: the list a chat shows at the end of
// the reply, the difference of each file, and taking all of it back. It is read
// from the backups the file tools make anyway; what a shell command changed is
// not in there.

// EventFileChanges carries the files the turn has changed so far. It is sent
// each time the list changes; a client keeps the latest one of a turn.
const EventFileChanges AgentEventType = "file_changes"

// FileChange is what a turn did to one file or folder.
type FileChange struct {
	Name    string           `json:"name"` // the path inside the project, or the full path
	Action  BackupActionType `json:"action"`
	Added   int              `json:"added"` // lines
	Removed int              `json:"removed"`
	Folder  bool             `json:"folder,omitempty"`
	// NoText: there are no lines to count (a picture, a very large file), or the
	// version the turn left is no longer kept.
	NoText bool `json:"no_text,omitempty"`
}

// FileDiff is a FileChange with its changed lines.
type FileDiff struct {
	FileChange
	Diff string `json:"diff,omitempty"`
	// ChangedSince: the file is not as the turn left it any more.
	ChangedSince bool `json:"changed_since,omitempty"`
}

// TurnUndo says what taking a turn back did.
type TurnUndo struct {
	Restored []string `json:"restored"`
	// Kept were changed after the turn and are left as they are.
	Kept []string `json:"kept"`
}

const (
	// diffReadMax is the largest file that is compared line by line.
	diffReadMax = 2 * 1024 * 1024
	// turnDiffMax bounds the text of all differences of one answer.
	turnDiffMax = 1024 * 1024
)

// turnFile is one path a turn changed: the state before its first change and
// after its last one.
type turnFile struct {
	first, last BackupEntry
	lastAt      int // position of last in the history
}

func (bm *BackupManager) turnFilesLocked(sessionID, turnID string) []turnFile {
	if turnID == "" {
		return nil
	}
	var files []turnFile
	at := map[string]int{}
	for i, e := range bm.history {
		if !e.Scoped || e.SessionID != sessionID || e.TurnID != turnID {
			continue
		}
		if n, seen := at[e.FilePath]; seen {
			files[n].last, files[n].lastAt = e, i
			continue
		}
		at[e.FilePath] = len(files)
		files = append(files, turnFile{first: e, last: e, lastAt: i})
	}
	return files
}

// describeLocked compares a file before the turn with how the turn left it.
// changed is false when nothing came of it in the end.
func (bm *BackupManager) describeLocked(f turnFile) (d FileDiff, changed bool) {
	d.Name = f.first.displayName()
	existed := f.first.Action != ActionCreate
	gone := f.last.AfterState == stateMissing
	switch {
	case !existed && gone:
		return d, false
	case !existed:
		d.Action = ActionCreate
	case gone:
		d.Action = ActionDelete
	default:
		d.Action = ActionModify
	}

	after := f.last.FilePath
	if f.last.AfterState == "" || fileState(after) != f.last.AfterState {
		d.ChangedSince = true
		after = bm.leftByLocked(f)
	}
	before := ""
	if existed {
		before = f.first.beforeState()
	}
	if before == stateFolder || f.last.AfterState == stateFolder {
		d.Folder = true
		return d, true
	}
	if existed && before != "" && before == f.last.AfterState {
		return d, false
	}

	oldText, newText, ok := "", "", true
	if existed {
		oldText, ok = readForDiff(f.first.BackupPath)
	}
	if ok && !gone {
		newText, ok = readForDiff(after)
	}
	if !ok {
		d.NoText = true
		return d, true
	}
	d.Diff, d.Added, d.Removed = tools.DiffOf(oldText, newText)
	return d, true
}

// leftByLocked finds a copy of what the turn left behind for a file that was
// changed again: the backup the next change made. "" when there is none.
func (bm *BackupManager) leftByLocked(f turnFile) string {
	for _, e := range bm.history[f.lastAt+1:] {
		if e.FilePath != f.last.FilePath {
			continue
		}
		if e.Action != ActionCreate && e.beforeState() == f.last.AfterState {
			return e.BackupPath
		}
		return ""
	}
	return ""
}

func readForDiff(path string) (string, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > diffReadMax {
		return "", false
	}
	data, err := os.ReadFile(path)
	if err != nil || !utf8.Valid(data) || slices.Contains(data, 0) {
		return "", false
	}
	return string(data), true
}

// TurnChange describes one path a turn changed; ok is false when it is back to
// how it was before the turn.
func (bm *BackupManager) TurnChange(sessionID, turnID, path string) (change FileChange, ok bool) {
	bm.mu.Lock()
	defer bm.mu.Unlock()
	for _, f := range bm.turnFilesLocked(sessionID, turnID) {
		if f.last.FilePath == path {
			d, changed := bm.describeLocked(f)
			return d.FileChange, changed
		}
	}
	return FileChange{}, false
}

// TurnDiffs lists what a turn changed, with the changed lines.
func (bm *BackupManager) TurnDiffs(sessionID, turnID string) ([]FileDiff, error) {
	bm.mu.Lock()
	defer bm.mu.Unlock()
	var out []FileDiff
	size := 0
	for _, f := range bm.turnFilesLocked(sessionID, turnID) {
		d, changed := bm.describeLocked(f)
		if !changed {
			continue
		}
		if size += len(d.Diff); size > turnDiffMax {
			d.Diff = tools.T("Bu yanıtın farkları burada gösterilemeyecek kadar uzun.", "The differences of this reply are too long to show here.")
		}
		out = append(out, d)
	}
	if len(out) == 0 {
		return nil, ErrNothingToUndo
	}
	return out, nil
}

// UndoTurn puts the files a turn changed back to how they were before it. name
// limits it to one of them ("" = all). A file that was changed after the turn is
// never overwritten; it is reported as kept.
func (bm *BackupManager) UndoTurn(sessionID, turnID, name string) (TurnUndo, error) {
	bm.mu.Lock()
	defer bm.mu.Unlock()

	done := TurnUndo{Restored: []string{}, Kept: []string{}}
	files := bm.turnFilesLocked(sessionID, turnID)
	// Backwards: a file edited and then deleted with its folder needs the folder
	// first.
	slices.SortFunc(files, func(a, b turnFile) int { return b.lastAt - a.lastAt })
	restored := map[string]bool{}
	found := false
	var failed error
	for _, f := range files {
		display := f.first.displayName()
		if name != "" && display != name {
			continue
		}
		found = true
		path := f.last.FilePath
		now := fileState(path)
		if now == "" || now != f.last.AfterState {
			if now == "" || now == stateFolder || now != f.first.beforeState() {
				done.Kept = append(done.Kept, display)
				continue
			}
			// Somebody already put it back: only the record is left to drop.
		} else if err := restoreEntry(f.first, path); err != nil {
			failed = err
			break
		}
		restored[path] = true
		done.Restored = append(done.Restored, display)
	}
	if !found {
		return done, ErrNothingToUndo
	}
	if len(restored) == 0 {
		return done, failed
	}

	previous := bm.history
	kept := make([]BackupEntry, 0, len(previous))
	var dropped []string
	for _, e := range previous {
		if e.Scoped && e.SessionID == sessionID && e.TurnID == turnID && restored[e.FilePath] {
			dropped = append(dropped, e.BackupPath)
			continue
		}
		kept = append(kept, e)
	}
	bm.history = kept
	if err := bm.saveHistoryLocked(); err != nil {
		bm.history = previous
		return done, err
	}
	for _, path := range dropped {
		if path != "" {
			os.RemoveAll(path)
		}
	}
	return done, failed
}

// reportChanges sends the list of changed files after a tool call that made
// backups.
func (p *Pipeline) reportChanges(scope *BackupScope, onEvent func(AgentEvent)) {
	if p.backup == nil || p.sessionID == "" || p.turnID == "" || len(scope.paths) == 0 {
		return
	}
	had := len(p.changes) > 0
	for _, path := range scope.paths {
		change, ok := p.backup.TurnChange(p.sessionID, p.turnID, path)
		i := slices.IndexFunc(p.changes, func(c FileChange) bool { return c.Name == change.Name })
		switch {
		case ok && i >= 0:
			p.changes[i] = change
		case ok:
			p.changes = append(p.changes, change)
		case i >= 0:
			p.changes = slices.Delete(p.changes, i, i+1)
		}
	}
	if !had && len(p.changes) == 0 {
		return
	}
	onEvent(AgentEvent{Type: EventFileChanges, TurnID: p.turnID, Files: slices.Clone(p.changes)})
}

// TurnDiffs lists what one turn of a chat changed; see BackupManager.TurnDiffs.
func (e *Executor) TurnDiffs(sessionID, turnID string) ([]FileDiff, error) {
	if e.backup == nil || strings.TrimSpace(turnID) == "" {
		return nil, ErrNothingToUndo
	}
	return e.backup.TurnDiffs(sessionID, turnID)
}

// UndoTurn takes back what one turn of a chat changed; see
// BackupManager.UndoTurn.
func (e *Executor) UndoTurn(sessionID, turnID, name string) (TurnUndo, error) {
	if e.backup == nil || strings.TrimSpace(turnID) == "" {
		return TurnUndo{}, ErrNothingToUndo
	}
	return e.backup.UndoTurn(sessionID, turnID, name)
}

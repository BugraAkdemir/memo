package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"memo/internal/agent/tools"
	"memo/internal/fileutil"
	"memo/internal/logx"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type BackupActionType string

const (
	ActionModify BackupActionType = "modify"
	ActionCreate BackupActionType = "create"
	ActionDelete BackupActionType = "delete"
)

type BackupEntry struct {
	ID         string           `json:"id"`
	Action     BackupActionType `json:"action"`
	FilePath   string           `json:"file_path"`   // Absolute path to the original file
	BackupPath string           `json:"backup_path"` // Absolute path to the backup file
	Timestamp  time.Time        `json:"timestamp"`

	// Entries written by versions before 5.3 have none of the fields below:
	// whose change it was and what the file looked like afterwards is unknown.

	// Scoped is true when SessionID was recorded; an empty SessionID then means
	// work outside any chat (a sub-agent).
	Scoped    bool   `json:"scoped,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	TurnID    string `json:"turn_id,omitempty"`
	Tool      string `json:"tool,omitempty"`
	Project   string `json:"project,omitempty"`
	// AfterState is what the agent left behind (fileState); Undo compares it with
	// the file as it is now, to notice changes made since.
	AfterState string `json:"after_state,omitempty"`
	// Mode holds the permission bits the file had.
	Mode uint32 `json:"mode,omitempty"`
}

type BackupManager struct {
	mu          sync.Mutex
	backupDir   string
	history     []BackupEntry
	historyFile string
	maxEntries  int
}

// The states fileState reports for something that is not a plain file.
const (
	stateMissing = "missing"
	stateFolder  = "folder"
)

// fileState describes a path well enough to notice a change: a hash of the
// content, or that it is missing or a folder. "" means it could not be read.
func fileState(path string) string {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return stateMissing
	}
	if err != nil {
		return ""
	}
	if info.IsDir() {
		return stateFolder
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// BackupScope collects the backups of one tool call.
type BackupScope struct {
	bm    *BackupManager
	entry BackupEntry // the fields shared by every backup of the call
	ids   []string
	paths []string // what was backed up, also when nothing came of it
}

// Begin starts the backups of one tool call of a chat. Create is the createBackup
// function a tool gets; Finish must follow when the tool is done.
func (bm *BackupManager) Begin(sessionID, turnID, tool, project string) *BackupScope {
	return &BackupScope{bm: bm, entry: BackupEntry{Scoped: true, SessionID: sessionID, TurnID: turnID, Tool: tool, Project: project}}
}

// Create saves path as it is now, before the tool changes it.
func (s *BackupScope) Create(path string) error {
	if s.bm == nil {
		return nil
	}
	id, err := s.bm.create(path, s.entry)
	if err != nil {
		return err
	}
	s.ids = append(s.ids, id)
	s.paths = append(s.paths, path)
	return nil
}

// Finish records what the tool left behind. Files it did not change after all
// (it failed, or wrote the same text) leave nothing to undo.
func (s *BackupScope) Finish() {
	if s.bm == nil || len(s.ids) == 0 {
		return
	}
	s.bm.finish(s.ids)
}

func (bm *BackupManager) finish(ids []string) {
	bm.mu.Lock()
	defer bm.mu.Unlock()
	kept := make([]BackupEntry, 0, len(bm.history))
	var dropped []string
	for _, e := range bm.history {
		if slices.Contains(ids, e.ID) {
			after := fileState(e.FilePath)
			if after != "" && after != stateFolder && after == e.beforeState() {
				dropped = append(dropped, e.BackupPath)
				continue
			}
			e.AfterState = after
			if after == stateMissing && e.Action == ActionModify {
				e.Action = ActionDelete
			}
		}
		kept = append(kept, e)
	}
	previous := bm.history
	bm.history = kept
	if err := bm.saveHistoryLocked(); err != nil {
		bm.history = previous
		logx.Printf("AGENT: %v", err)
		return
	}
	for _, path := range dropped {
		if path != "" {
			os.RemoveAll(path)
		}
	}
}

// beforeState is the state the entry's backup holds.
func (e BackupEntry) beforeState() string {
	if e.Action == ActionCreate {
		return stateMissing
	}
	return fileState(e.BackupPath)
}

func NewBackupManager(dataDir string) *BackupManager {
	backupDir := filepath.Join(dataDir, "agent-backups")
	historyFile := filepath.Join(backupDir, "history.json")

	os.MkdirAll(backupDir, 0755)

	bm := &BackupManager{
		backupDir:   backupDir,
		historyFile: historyFile,
		maxEntries:  200, // shared by all chats
	}
	bm.loadHistory()
	return bm
}

func (bm *BackupManager) loadHistory() {
	data, err := os.ReadFile(bm.historyFile)
	if err == nil {
		if err := json.Unmarshal(data, &bm.history); err != nil {
			logx.Printf("AGENT: failed to parse backup history: %v", err)
		}
	}
}

func (bm *BackupManager) saveHistoryLocked() error {
	// Keep only the last maxEntries
	if len(bm.history) > bm.maxEntries {
		// Clean up old backup files
		for i := 0; i < len(bm.history)-bm.maxEntries; i++ {
			if bm.history[i].BackupPath != "" {
				os.RemoveAll(bm.history[i].BackupPath)
			}
		}
		bm.history = bm.history[len(bm.history)-bm.maxEntries:]
	}

	if fileutil.Held(bm.historyFile) {
		return nil
	}
	data, err := json.MarshalIndent(bm.history, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal backup history: %w", err)
	}
	if err := os.WriteFile(bm.historyFile, data, 0600); err != nil {
		return fmt.Errorf("failed to write backup history: %w", err)
	}
	return nil
}

// create takes a snapshot of a file before modification or deletion.
// If the file does not exist, it's considered a "create" action.
func (bm *BackupManager) create(filePath string, entry BackupEntry) (id string, err error) {
	bm.mu.Lock()
	defer bm.mu.Unlock()

	entry.ID = fmt.Sprintf("%d", time.Now().UnixNano())
	for n := 1; bm.indexLocked(entry.ID) >= 0; n++ { // a coarse clock
		entry.ID = fmt.Sprintf("%d-%d", time.Now().UnixNano(), n)
	}
	entry.FilePath = filePath
	entry.Timestamp = time.Now()

	info, err := os.Stat(filePath)
	switch {
	case os.IsNotExist(err):
		entry.Action = ActionCreate
	case err != nil:
		return "", fmt.Errorf("failed to stat file: %w", err)
	default:
		entry.Action = ActionModify // finish turns it into a delete when the file is gone
		entry.Mode = uint32(info.Mode().Perm())
		entry.BackupPath = filepath.Join(bm.backupDir, fmt.Sprintf("%s_%s.bak", filepath.Base(filePath), entry.ID))
		if info.IsDir() {
			err = copyFolder(filePath, entry.BackupPath)
		} else {
			err = copyFile(filePath, entry.BackupPath)
		}
		if err != nil {
			os.RemoveAll(entry.BackupPath)
			return "", fmt.Errorf("failed to copy file to backup: %w", err)
		}
	}

	bm.history = append(bm.history, entry)
	if err := bm.saveHistoryLocked(); err != nil {
		// Roll back the in-memory entry so it stays consistent with what's
		// actually on disk; otherwise a later Undo could reference a
		// backup entry that was never persisted.
		bm.history = bm.history[:len(bm.history)-1]
		return "", fmt.Errorf("failed to persist backup history: %w", err)
	}
	return entry.ID, nil
}

func (bm *BackupManager) indexLocked(id string) int {
	return slices.IndexFunc(bm.history, func(e BackupEntry) bool { return e.ID == id })
}

// UndoInfo describes the change an undo would take back.
type UndoInfo struct {
	ID     string           `json:"id"`
	Path   string           `json:"path"`
	Name   string           `json:"name"` // the path inside the project, or the full path
	Action BackupActionType `json:"action"`
	Tool   string           `json:"tool,omitempty"`
	Time   time.Time        `json:"time"`
	// ChangedSince: the file is not as the agent left it (somebody edited it, or
	// another chat did), or an older version did not record how it was left.
	ChangedSince bool `json:"changed_since"`
	// KeptAs is, after an undo that kept both, where the earlier version is.
	KeptAs string `json:"kept_as,omitempty"`
}

var (
	// ErrNothingToUndo: the chat has no change left to take back.
	ErrNothingToUndo = errors.New("no actions to undo")
	// ErrUndoChanged: the file was changed after the agent; undo would lose that.
	ErrUndoChanged = errors.New("the file was changed after the agent's edit")
	// ErrUndoStale: the change that was confirmed is no longer the latest one.
	ErrUndoStale = errors.New("another change was made meanwhile")
)

// lastLocked finds the newest entry of a chat; "" looks at all of them. A chat
// without changes of its own falls back to entries from before chats were
// recorded; they count as changed since, so nothing is lost without a question.
func (bm *BackupManager) lastLocked(sessionID string) int {
	old := -1
	for i := len(bm.history) - 1; i >= 0; i-- {
		e := bm.history[i]
		if sessionID == "" || (e.Scoped && e.SessionID == sessionID) {
			return i
		}
		if !e.Scoped && old < 0 {
			old = i
		}
	}
	return old
}

// displayName is the path inside the project, or the full path.
func (e BackupEntry) displayName() string {
	if e.Project != "" {
		if rel, err := filepath.Rel(e.Project, e.FilePath); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return rel
		}
	}
	return e.FilePath
}

func (e BackupEntry) undoInfo() UndoInfo {
	info := UndoInfo{ID: e.ID, Path: e.FilePath, Name: e.displayName(), Action: e.Action, Tool: e.Tool, Time: e.Timestamp}
	now := fileState(e.FilePath)
	switch {
	case now == e.beforeState() && now != "" && now != stateFolder:
		// Already as it was before the agent: nothing can be lost.
	case e.AfterState == "" || now != e.AfterState:
		info.ChangedSince = true
	}
	return info
}

// PeekUndo describes the last change of a chat ("" = of any chat).
func (bm *BackupManager) PeekUndo(sessionID string) (UndoInfo, error) {
	bm.mu.Lock()
	defer bm.mu.Unlock()
	i := bm.lastLocked(sessionID)
	if i < 0 {
		return UndoInfo{}, ErrNothingToUndo
	}
	return bm.history[i].undoInfo(), nil
}

// Undo takes back the last change of a chat ("" = of any chat). wantID, when
// given, must be the change the person confirmed. A file that was changed since
// is left alone (ErrUndoChanged), unless keepBoth is set: then the file stays as
// it is and the earlier version is written next to it.
func (bm *BackupManager) Undo(sessionID, wantID string, keepBoth bool) (UndoInfo, error) {
	bm.mu.Lock()
	defer bm.mu.Unlock()

	i := bm.lastLocked(sessionID)
	if i < 0 {
		return UndoInfo{}, ErrNothingToUndo
	}
	entry := bm.history[i]
	info := entry.undoInfo()
	if wantID != "" && wantID != entry.ID {
		return info, ErrUndoStale
	}
	if info.ChangedSince && !keepBoth {
		return info, ErrUndoChanged
	}

	target := entry.FilePath
	if info.ChangedSince {
		target = ""
		if entry.Action != ActionCreate { // a created file has no earlier version
			target = freeName(entry.FilePath + ".before-memo")
			info.KeptAs = target
		}
	}
	if target != "" {
		if err := restoreEntry(entry, target); err != nil {
			return info, err
		}
	}

	// Remove the entry from history
	previous := bm.history
	bm.history = slices.Concat(previous[:i], previous[i+1:])
	if err := bm.saveHistoryLocked(); err != nil {
		// Roll back the in-memory removal so it stays consistent with what's
		// actually on disk, and surface the failure to the caller instead of
		// silently succeeding.
		bm.history = previous
		return info, fmt.Errorf("undo succeeded but failed to persist updated history: %w", err)
	}
	if entry.BackupPath != "" {
		os.RemoveAll(entry.BackupPath)
	}
	return info, nil
}

// restoreEntry puts what the entry saved at target.
func restoreEntry(entry BackupEntry, target string) error {
	if entry.Action == ActionCreate {
		// File was created, so undo means deleting it
		if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("failed to delete created file: %w", err)
		}
		return nil
	}
	if entry.BackupPath == "" {
		return fmt.Errorf("no backup path found for entry %s", entry.ID)
	}
	saved, err := os.Stat(entry.BackupPath)
	if err != nil {
		return fmt.Errorf("failed to restore file from backup: %w", err)
	}
	// Ensure destination directory exists
	os.MkdirAll(filepath.Dir(target), 0755)
	if saved.IsDir() {
		err = copyFolder(entry.BackupPath, target)
	} else {
		err = copyFile(entry.BackupPath, target)
	}
	if err != nil {
		return fmt.Errorf("failed to restore file from backup: %w", err)
	}
	if entry.Mode != 0 {
		if err := os.Chmod(target, os.FileMode(entry.Mode)); err != nil {
			logx.Printf("AGENT: undo restored %s without its permission bits: %v", target, err)
		}
	}
	return nil
}

// freeName returns path, or path with a number when it is taken.
func freeName(path string) string {
	name := path
	for n := 2; ; n++ {
		if _, err := os.Lstat(name); os.IsNotExist(err) {
			return name
		}
		name = fmt.Sprintf("%s-%d", path, n)
	}
}

// copyFolder copies a folder with its files. It refuses one that is too large to
// keep a copy of, so that nothing is deleted that undo could not bring back.
func copyFolder(src, dst string) error {
	files, size := 0, int64(0)
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(to, info.Mode().Perm()|0700)
		case info.Mode()&os.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, to)
		case !info.Mode().IsRegular():
			return fmt.Errorf("%s is not a regular file", rel)
		}
		files++
		size += info.Size()
		if files > tools.FolderBackupMaxFiles || size > tools.FolderBackupMaxBytes {
			return tools.ErrFolderTooLarge()
		}
		if err := copyFile(path, to); err != nil {
			return err
		}
		return os.Chmod(to, info.Mode().Perm())
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()

	if _, err = io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}

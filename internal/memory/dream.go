// SPDX-License-Identifier: AGPL-3.0-or-later

package memory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"memo/internal/logx"
	"memo/internal/memory/memcmd"
)

// Dream merges pinned facts that say the same thing twice ("dog is named
// Zeytin" pinned in March and "has a dog called Zeytin" in June), so the
// pinned set does not fill up with repeats that each cost a slice of every
// prompt. runPinnedConsolidation only sees pairs with almost the same
// embedding; Dream lets a model read the whole list.
//
// The model never rewrites the list. It names the lines each merged line
// replaces, and only those leave — everything it does not mention stays as it
// is. Around that:
//   - only facts Memo wrote itself are ever offered to it (machineMade):
//     rules, decisions, sources, /remember and everything a person edited are
//     not;
//   - an answer that is empty, cut off or not in the format changes nothing,
//     and neither does one that would remove more than half of the facts;
//   - a merge that loses a name, a number or a "not" is dropped;
//   - the replaced facts are soft-deleted under the run's id, so a run shows
//     what it changed (ListTidyRuns) and can be undone (UndoTidyRun).

// DreamMerge is one proposal: the 1-based numbers of the facts that say the
// same thing and the one line that replaces them.
type DreamMerge struct {
	From []int
	Text string
}

// DreamFunc asks a model which of facts are repeats of each other. No
// merges and no error means there is nothing to tidy.
type DreamFunc func(ctx context.Context, facts []string) ([]DreamMerge, error)

// ErrUnusableAnswer: the model's answer was not used and nothing changed.
var ErrUnusableAnswer = errors.New("the model's answer could not be used, nothing was changed")

// mergedFactMaxRunes: a merged line longer than this is no longer one fact.
const mergedFactMaxRunes = 400

var dreamLineRe = regexp.MustCompile(`^\[?\s*(\d+(?:\s*[,+&]\s*\d+)*)\s*\]?\s*(?:=>|->|→)\s*(.+)$`)

// ParseDreamReply reads a model's answer for n numbered facts: lines of
// "3,7 => merged text" closed by END, or just NONE. Anything else — a missing
// END (cut off), a line in another form, a number that was not offered or is
// used twice — makes the whole answer unusable: a model that does not follow
// the format cannot be trusted with the content either.
func ParseDreamReply(reply string, n int) ([]DreamMerge, error) {
	if i := strings.LastIndex(reply, "</think>"); i >= 0 {
		reply = reply[i+len("</think>"):]
	}
	var out []DreamMerge
	used := map[int]bool{}
	ended := false
	for line := range strings.SplitSeq(reply, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "\x60\x60\x60") {
			continue
		}
		word := strings.Trim(line, "*. ")
		if ended && !strings.EqualFold(word, "end") {
			return nil, fmt.Errorf("%w: text after its end", ErrUnusableAnswer)
		}
		if strings.EqualFold(word, "end") || (strings.EqualFold(word, "none") && len(out) == 0) {
			ended = true
			continue
		}
		m := dreamLineRe.FindStringSubmatch(strings.TrimSpace(strings.TrimLeft(line, "-*• ")))
		if m == nil {
			return nil, fmt.Errorf("%w: a line is not in the expected form", ErrUnusableAnswer)
		}
		var from []int
		for _, f := range strings.FieldsFunc(m[1], func(r rune) bool { return !unicode.IsDigit(r) }) {
			id, err := strconv.Atoi(f)
			if err != nil || id < 1 || id > n || used[id] {
				return nil, fmt.Errorf("%w: number %s was not offered or is used twice", ErrUnusableAnswer, f)
			}
			used[id] = true
			from = append(from, id)
		}
		if len(from) < 2 {
			continue // a fact repeated back on its own: it stays as it is
		}
		out = append(out, DreamMerge{From: from, Text: strings.TrimSpace(m[2])})
	}
	if !ended {
		return nil, fmt.Errorf("%w: it is empty or cut off", ErrUnusableAnswer)
	}
	return out, nil
}

// machineMade reports whether a pinned fact was written by Memo itself and
// never touched by a person — the only facts Memo may merge or replace on its
// own. A fact without a known machine tag (/remember, a line typed into the
// notes) counts as the person's.
func machineMade(tags string, userEdited bool) bool {
	if userEdited {
		return false
	}
	made := false
	for _, t := range strings.Split(tags, ",") {
		switch t = strings.ToLower(strings.TrimSpace(t)); {
		case t == TagLearned, t == "imported", t == "dream", t == "explicit", t == "ai":
			made = true // "explicit" is what earlier versions tagged Dream's lines with
		case t != "":
			return false // rule, decision, source, an MCP client, anything unknown
		}
	}
	return made
}

// notWords are the ways a line says "not"; merging must neither lose nor
// invent one. Words cuts "doesn't" at the apostrophe.
var notWords = map[string]bool{
	"not": true, "no": true, "never": true, "without": true, "don": true, "doesn": true, "isn": true, "didn": true, "won": true,
	"değil": true, "yok": true, "asla": true, "hiç": true, "hiçbir": true,
}

func saysNot(s string) bool {
	for _, w := range memcmd.Words(s) {
		if notWords[w] {
			return true
		}
	}
	return false
}

// notNames are capitalized words that are not names.
var notNames = map[string]bool{"user": true, "users": true, "the": true, "kullanici": true, "assistant": true}

// details are the parts of a line a merge must not lose: every word with a
// digit in it, and every name — a capitalized word that does not only open a
// sentence, or that carries an apostrophe ending ("Ankara'da").
func details(s string) (numbers, names []string) {
	opens := true
	for _, raw := range strings.Fields(s) {
		w := strings.TrimFunc(raw, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		stem, _, cut := strings.Cut(strings.ReplaceAll(w, "’", "'"), "'")
		first := opens
		opens = strings.HasSuffix(raw, ".") || strings.HasSuffix(raw, "!") || strings.HasSuffix(raw, "?") || strings.HasSuffix(raw, ":")
		if stem == "" {
			continue
		}
		folded := memcmd.Fold(stem)
		switch {
		case strings.ContainsFunc(stem, unicode.IsDigit):
			numbers = append(numbers, memcmd.Words(stem)...)
		case unicode.IsUpper([]rune(stem)[0]) && len([]rune(stem)) > 1 && !notNames[folded] && (!first || cut):
			names = append(names, folded)
		}
	}
	return numbers, names
}

// keepsDetail reports whether merged still says everything the lines in from
// say, as far as that can be checked without a model: no number, name or
// "not" may be lost. A name may take another ending ("Zeytin" → "Zeytini").
func keepsDetail(from []string, merged string) bool {
	if merged = strings.TrimSpace(merged); merged == "" || len([]rune(merged)) > mergedFactMaxRunes {
		return false
	}
	words := memcmd.Words(merged)
	has := func(want string, ending bool) bool {
		for _, w := range words {
			if w == want || (ending && (strings.HasPrefix(w, want) || (len([]rune(w)) >= 3 && strings.HasPrefix(want, w)))) {
				return true
			}
		}
		return false
	}
	not := saysNot(merged)
	for _, line := range from {
		if saysNot(line) != not {
			return false
		}
		numbers, names := details(line)
		for _, n := range numbers {
			if !has(n, false) {
				return false
			}
		}
		for _, n := range names {
			if !has(n, true) {
				return false
			}
		}
	}
	return true
}

// storedTurnRe is the "[2026-12-01T10:00:00Z] " a stored chat turn starts with.
var storedTurnRe = regexp.MustCompile(`^\[[^\]]*\]\s*`)

// mergeText is a row's text without the bookkeeping of a stored chat turn.
func mergeText(content string) string { return storedTurnRe.ReplaceAllString(content, "") }

// mergeable reports whether two similar rows can be the same statement at
// all: with other numbers ("rent is 5000" / "rent is 8000") or a "not" on one
// side they are not, however close their embeddings are.
func mergeable(a, b string) bool {
	a, b = mergeText(a), mergeText(b)
	if len([]rune(a)) > mergedFactMaxRunes || len([]rune(b)) > mergedFactMaxRunes {
		return false
	}
	return saysNot(a) == saysNot(b) && sameStringSet(digitTokenSet(a), digitTokenSet(b))
}

// dreamFact is one fact offered to the model.
type dreamFact struct {
	id        int64
	content   string
	timestamp string
}

// dreamCandidates are the general pool's machine-made pinned facts, newest
// first, at most pinnedFactsLimit.
func (s *Store) dreamCandidates(ctx context.Context) ([]dreamFact, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, content, timestamp, tags, user_edited FROM memories
		WHERE source = 'explicit' AND importance = 5 AND pending_deletion = 0`+s.generalOnlySQL()+`
		ORDER BY timestamp DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []dreamFact
	for rows.Next() && len(out) < pinnedFactsLimit {
		var f dreamFact
		var tags string
		var edited bool
		if err := rows.Scan(&f.id, &f.content, &f.timestamp, &tags, &edited); err != nil {
			return nil, err
		}
		if machineMade(tags, edited) {
			out = append(out, f)
		}
	}
	return out, rows.Err()
}

// runDream is the scheduled pass (runDreamScheduler). It waits for
// dreamThreshold facts so the daily check does not spend a model call on a
// set that has barely grown; RunDreamNow, asked for by the person, only needs
// two.
func (s *Store) runDream(ctx context.Context, fn DreamFunc) {
	before, after, ran, err := s.dreamPass(ctx, fn, dreamThreshold)
	if err != nil {
		logx.Printf("MEMORY: dream: %v", err)
		return
	}
	if ran {
		logx.Printf("MEMORY: dream: %d facts -> %d facts", before, after)
	}
}

// RunDreamNow runs a Dream pass immediately, bypassing the scheduler's
// dreamThreshold. Returns how many facts Memo may tidy before and after, and
// whether anything was merged. Fails when Dream is disabled, i.e.
// SetDreamFunc(nil).
func (s *Store) RunDreamNow(ctx context.Context) (before, after int, ran bool, err error) {
	s.mu.RLock()
	fn := s.dreamFn
	s.mu.RUnlock()
	if fn == nil {
		return 0, 0, false, fmt.Errorf("dream is disabled")
	}
	return s.dreamPass(ctx, fn, 2)
}

func (s *Store) dreamPass(ctx context.Context, fn DreamFunc, minCount int) (before, after int, ran bool, err error) {
	facts, err := s.dreamCandidates(ctx)
	if err != nil {
		return 0, 0, false, fmt.Errorf("scan: %w", err)
	}
	before = len(facts)
	if before < minCount {
		return before, before, false, nil
	}
	contents := make([]string, len(facts))
	for i, f := range facts {
		contents[i] = f.content
	}

	dreamCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	merges, err := fn(dreamCtx, contents)
	cancel()
	if err != nil {
		return before, before, false, fmt.Errorf("LLM: %w", err)
	}

	kept := merges[:0:0]
	gone := 0
	for _, m := range merges {
		var from []string
		for _, n := range m.From {
			if n >= 1 && n <= len(contents) {
				from = append(from, contents[n-1])
			}
		}
		if len(from) < 2 || len(from) != len(m.From) || !keepsDetail(from, m.Text) {
			logx.Printf("MEMORY: dream: a merge of %d facts would lose something, skipped", len(m.From))
			continue
		}
		kept = append(kept, m)
		gone += len(m.From) - 1
	}
	if len(kept) == 0 {
		return before, before, false, nil
	}
	if gone > max(before/2, 2) {
		return before, before, false, fmt.Errorf("%w: it would remove %d of %d facts", ErrUnusableAnswer, gone, before)
	}
	removed, err := s.applyDream(ctx, facts, kept)
	if err != nil {
		return before, before, false, fmt.Errorf("save: %w", err)
	}
	return before, before - removed, removed > 0, nil
}

// applyDream writes the merged lines and retires the facts they replace, all
// under one run id, and returns by how many facts the set shrank. A group
// with a fact that was edited or deleted while the model was thinking is left
// alone. Embeddings are computed before the transaction opens: embedding
// calls another process and must never happen while holding the write lock.
func (s *Store) applyDream(ctx context.Context, facts []dreamFact, merges []DreamMerge) (int, error) {
	now := time.Now()
	runID := fmt.Sprintf("dream_%d", now.UnixNano())
	type line struct {
		uuid, text, timestamp string
		from                  []dreamFact
		vec                   []float32
		blob                  []byte
	}
	lines := make([]line, 0, len(merges))
	for i, m := range merges {
		l := line{uuid: fmt.Sprintf("%s_%d", runID, i), text: m.Text}
		for _, n := range m.From {
			f := facts[n-1]
			l.from = append(l.from, f)
			// As recent as the newest fact in it: tidying is not news.
			if f.timestamp > l.timestamp {
				l.timestamp = f.timestamp
			}
		}
		l.vec, l.blob = s.embedForRow(ctx, m.Text)
		lines = append(lines, l)
	}

	removed := 0
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		removed = 0
		for _, l := range lines {
			same := true
			ids := make([]int64, len(l.from))
			for i, f := range l.from {
				ids[i] = f.id
				var live int
				if err := tx.QueryRow("SELECT COUNT(*) FROM memories WHERE id = ? AND pending_deletion = 0 AND content = ?", f.id, f.content).Scan(&live); err != nil {
					return err
				}
				same = same && live == 1
			}
			if !same {
				continue
			}
			res, err := tx.Exec(
				`INSERT INTO memories(uuid, role, content, timestamp, user_msg, assist_msg, embedding,
				                      chunk_index, parent_uuid, total_chunks,
				                      session_id, importance, tags, source, retrieve_count)
				 VALUES (?, 'user', ?, ?, ?, '', ?, 0, ?, 1, '', 5, 'dream', 'explicit', 0)`,
				l.uuid, l.text, l.timestamp, l.text, l.blob, l.uuid,
			)
			if err != nil {
				return err
			}
			rowID, err := res.LastInsertId()
			if err != nil {
				return err
			}
			if err := inheritChat(tx, rowID, ids); err != nil {
				return err
			}
			if err := s.writeIndexRows(tx, rowID, l.text, l.vec); err != nil {
				return err
			}
			n, err := s.retireRows(tx, ids, retirement{reason: ReasonDream, replacedBy: l.uuid, changeID: runID})
			if err != nil {
				return err
			}
			removed += n - 1
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return removed, nil
}

// TidyChange is one merge of a run: the texts that left and the line that
// took their place.
type TidyChange struct {
	From []string `json:"from"`
	Into string   `json:"into"`
}

// TidyRun is one background run that merged memories and can still be undone.
type TidyRun struct {
	ID      string       `json:"id"`
	At      string       `json:"at"`
	Reason  string       `json:"reason"` // ReasonDream or ReasonMerged
	Changes []TidyChange `json:"changes"`
}

// ListTidyRuns returns the runs whose replaced memories can still be
// restored, newest first.
func (s *Store) ListTidyRuns(ctx context.Context) ([]TidyRun, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT m.change_id, m.deleted_at, m.deleted_reason, m.replaced_by,
		       CASE WHEN m.user_msg != '' THEN m.user_msg ELSE m.content END, COALESCE(n.content, '')
		FROM memories m
		LEFT JOIN memories n ON n.uuid = m.replaced_by
		WHERE m.pending_deletion = 1 AND m.change_id != '' AND m.deleted_reason IN (?, ?)
		ORDER BY m.deleted_at DESC, m.change_id DESC, m.replaced_by, m.id
		LIMIT 500`, ReasonDream, ReasonMerged)
	if err != nil {
		return nil, fmt.Errorf("memory.ListTidyRuns: %w", err)
	}
	defer rows.Close()
	var out []TidyRun
	into := ""
	for rows.Next() {
		var id, at, reason, replacedBy, text, merged string
		if err := rows.Scan(&id, &at, &reason, &replacedBy, &text, &merged); err != nil {
			return nil, fmt.Errorf("memory.ListTidyRuns scan: %w", err)
		}
		if len(out) == 0 || out[len(out)-1].ID != id {
			out = append(out, TidyRun{ID: id, At: at, Reason: reason})
			into = ""
		}
		run := &out[len(out)-1]
		if len(run.Changes) == 0 || into != replacedBy {
			run.Changes = append(run.Changes, TidyChange{Into: merged})
			into = replacedBy
		}
		c := &run.Changes[len(run.Changes)-1]
		c.From = append(c.From, text)
	}
	return out, rows.Err()
}

// UndoTidyRun brings back every memory a run replaced and removes the lines
// it wrote, except lines a person has edited since. It returns how many came
// back; 0 means there was nothing left to undo.
func (s *Store) UndoTidyRun(ctx context.Context, runID string) (int, error) {
	if runID == "" {
		return 0, nil
	}
	n := 0
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		n = 0
		rows, err := tx.Query(`SELECT DISTINCT n.id FROM memories m
			JOIN memories n ON n.uuid = m.replaced_by
			WHERE m.pending_deletion = 1 AND m.change_id = ? AND m.deleted_reason IN (?, ?)
			  AND n.pending_deletion = 0 AND n.user_edited = 0`, runID, ReasonDream, ReasonMerged)
		if err != nil {
			return err
		}
		var written []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			written = append(written, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		ids, err := changeRows(tx, runID)
		if err != nil {
			return err
		}
		if _, err := s.retireRows(tx, written, retirement{reason: ReasonUndone, changeID: "undo_" + runID}); err != nil {
			return err
		}
		n, err = s.restoreRows(tx, ids)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("memory.UndoTidyRun: %w", err)
	}
	return n, nil
}

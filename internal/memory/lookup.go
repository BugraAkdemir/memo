package memory

import (
	"context"
	"fmt"
	"strings"
)

// Lookup returns the stored memories with these uuids, by the uuid that was
// asked for. Memories that were deleted are missing. One whose place another
// row took (replaced_by, where the database has it) is answered with that row.
func (s *Store) Lookup(ctx context.Context, uuids []string) (map[string]MemoryResult, error) {
	found := make(map[string]MemoryResult, len(uuids))
	if len(uuids) == 0 {
		return found, nil
	}
	var follows int
	_ = s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM pragma_table_info('memories') WHERE name = 'replaced_by'").Scan(&follows)
	replacedBy := "''"
	if follows > 0 {
		replacedBy = "replaced_by"
	}

	asked := make(map[string][]string, len(uuids)) // row to read → uuids it answers
	for _, id := range uuids {
		asked[id] = []string{id}
	}
	for hop := 0; hop < 5 && len(asked) > 0; hop++ {
		marks := make([]string, 0, len(asked))
		args := make([]any, 0, len(asked))
		for id := range asked {
			marks = append(marks, "?")
			args = append(args, id)
		}
		rows, err := s.db.QueryContext(ctx, `
			SELECT uuid, content, timestamp, user_msg, assist_msg,
			       importance, source, tags, session_id, retrieve_count, pending_deletion, `+replacedBy+`
			FROM memories
			WHERE uuid IN (`+strings.Join(marks, ",")+")", args...)
		if err != nil {
			return nil, fmt.Errorf("memory.Lookup: %w", err)
		}
		next := map[string][]string{}
		for rows.Next() {
			var r MemoryResult
			var deleted bool
			var successor string
			if err := rows.Scan(&r.ID, &r.Content, &r.Timestamp, &r.UserMsg, &r.AssistMsg,
				&r.Importance, &r.Source, &r.Tags, &r.SessionID, &r.RetrieveCount, &deleted, &successor); err != nil {
				rows.Close()
				return nil, fmt.Errorf("memory.Lookup: %w", err)
			}
			switch {
			case !deleted:
				for _, id := range asked[r.ID] {
					found[id] = r
				}
			case successor != "" && successor != r.ID:
				next[successor] = append(next[successor], asked[r.ID]...)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, fmt.Errorf("memory.Lookup: %w", err)
		}
		asked = next
	}
	return found, nil
}

// OwnWords is what a memory gives the model: the person's own words for a kept
// conversation, the text itself for a fact. See FormatMemoriesUserOnly.
func OwnWords(m MemoryResult) string {
	if m.UserMsg != "" {
		return m.UserMsg
	}
	return stripAssistantReply(m.Content)
}

// InPrompt returns the memories whose text really is in block. A small model
// has room for the first ones only (identity.BuildMemoryBlock cuts the rest).
func InPrompt(memories []MemoryResult, block string) []MemoryResult {
	var in []MemoryResult
	for i, m := range memories {
		if strings.Contains(block, fmt.Sprintf("[Memory %d | ", i+1)) {
			in = append(in, m)
		}
	}
	return in
}

package replcli

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// splitQuoted splits a command line into words the way a shell does: text in
// quotes is one word. quoted counts the words that were quoted. Straight and
// curly double quotes work, single ones do not: Turkish and English both need
// the apostrophe.
func splitQuoted(line string) (words []string, quoted int) {
	var word strings.Builder
	inQuotes, started := false, false
	flush := func() {
		if started {
			words = append(words, word.String())
		}
		word.Reset()
		started = false
	}
	runes := []rune(line)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case r == '\\' && i+1 < len(runes) && runes[i+1] == '"':
			word.WriteRune('"')
			started = true
			i++
		case r == '"' || r == '“' || r == '”':
			if !inQuotes {
				quoted++
			}
			inQuotes = !inQuotes
			started = true
		case !inQuotes && (r == ' ' || r == '\t'):
			flush()
		default:
			word.WriteRune(r)
			started = true
		}
	}
	flush()
	return words, quoted
}

// taskListArgs turns what was typed after "/tasklist" into arguments: for
// create a title and the tasks, for the other commands the full id of the
// list that was meant. ok=false: the reason has been printed.
func (s *session) taskListArgs(rest string) (args []string, ok bool) {
	args, quoted := splitQuoted(rest)
	if len(args) == 0 {
		return nil, true
	}
	if args[0] == "create" {
		return s.newTaskListArgs(args[1:], quoted)
	}
	if args[0] != "list" && len(args) > 1 {
		id, ok := s.resolveTaskList(args[1])
		if !ok {
			return nil, false
		}
		args[1] = id
	}
	return args, true
}

// newTaskListArgs returns "create", the title and the tasks. Without quotes
// nobody can tell where one task ends and the next begins (every single word
// used to become a task), so then the tasks are asked for line by line.
func (s *session) newTaskListArgs(words []string, quoted int) ([]string, bool) {
	if quoted >= 2 {
		return append([]string{"create"}, words...), true
	}
	if s.keys == nil {
		fmt.Fprintln(s.out, yellow(t("tasklist_create_usage")))
		return nil, false
	}
	title := strings.TrimSpace(strings.Join(words, " "))
	if title == "" {
		answer, ok := s.promptLine(t("tasklist_ask_title"))
		title = strings.TrimSpace(answer)
		if !ok || title == "" {
			fmt.Fprintln(s.out, dim(t("cancelled_dot")))
			return nil, false
		}
	}
	args := []string{"create", title}
	fmt.Fprintln(s.out, dim(t("tasklist_ask_items")))
	for {
		answer, ok := s.promptLine(fmt.Sprintf("  %d. ", len(args)-1))
		item := strings.TrimSpace(answer)
		if !ok || item == "" {
			break
		}
		args = append(args, item)
	}
	if len(args) == 2 {
		fmt.Fprintln(s.out, dim(t("cancelled_dot")))
		return nil, false
	}
	return args, true
}

// sortedTaskLists returns the task lists newest first. The order decides the
// numbers people type, and the backend keeps the lists in a map.
func (s *session) sortedTaskLists() ([]TaskListInfo, error) {
	lists, err := s.client.ListTaskLists(s.ctx)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(lists, func(a, b TaskListInfo) int {
		return cmp.Or(cmp.Compare(b.CreatedAt, a.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	return lists, nil
}

// resolveTaskList finds the list meant by its number in /tasklist list, its id
// or the start of its id.
func (s *session) resolveTaskList(query string) (string, bool) {
	lists, err := s.sortedTaskLists()
	if err != nil {
		return query, true // let the command itself report what is wrong
	}
	var matches []TaskListInfo
	for i, tl := range lists {
		if tl.ID == query || fmt.Sprint(i+1) == query {
			return tl.ID, true
		}
		if strings.HasPrefix(tl.ID, strings.TrimSuffix(query, "...")) {
			matches = append(matches, tl)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0].ID, true
	case 0:
		fmt.Fprintln(s.out, yellow(fmt.Sprintf(t("tasklist_not_found"), query)))
	default:
		fmt.Fprintln(s.out, yellow(fmt.Sprintf(t("tasklist_ambiguous"), query)))
		for _, tl := range matches {
			fmt.Fprintf(s.out, "  %s  %s\n", tl.ID, dim(tl.Title))
		}
	}
	return "", false
}

// shortID is the start of an id, as listed; it is enough to type.
func shortID(id string) string {
	r := []rune(id)
	return string(r[:min(len(r), 8)])
}

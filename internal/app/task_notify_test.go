package app

import (
	"strings"
	"testing"

	"memo/internal/taskloop"
)

func TestFormatTaskNotification_UsesBodyVerbatim(t *testing.T) {
	report := "2/3 madde tamamlandı.\ngreeting.txt ve notes.md yazıldı.\n3. madde takıldı: model boş yanıt verdi."
	got := formatTaskNotification(taskloop.Notification{
		Event:     "finished",
		ListTitle: "Task.md",
		Body:      report,
	}, "en")
	if got != report {
		t.Fatalf("Body not used verbatim.\n got: %q\nwant: %q", got, report)
	}
}

func TestFormatTaskNotification_FallsBackToOneLinerWithoutBody(t *testing.T) {
	got := formatTaskNotification(taskloop.Notification{Event: "item_stuck", ListTitle: "T", Detail: "x"}, "tr")
	if !strings.Contains(got, "T") || !strings.Contains(got, "takıldı") {
		t.Fatalf("one-liner fallback wrong: %q", got)
	}
	// With an English interface these used to arrive in Turkish.
	got = formatTaskNotification(taskloop.Notification{Event: "item_stuck", ListTitle: "T"}, "en")
	if !strings.Contains(got, "item stuck") {
		t.Fatalf("English one-liner wrong: %q", got)
	}
}

func TestFactualTaskRollup(t *testing.T) {
	tl := &taskloop.TaskList{
		Title: "T",
		Items: []taskloop.TaskItem{
			{Text: "a", Status: "done"},
			{Text: "b", Status: "done"},
			{Text: "c", Status: "stuck", Note: "boş yanıt"},
		},
	}
	if got := factualTaskRollup(tl, "en"); !strings.Contains(got, "2/3 items done, 1 stuck") {
		t.Fatalf("English rollup = %q", got)
	}
	got := factualTaskRollup(tl, "tr")
	if !strings.Contains(got, "2/3") || !strings.Contains(got, "1 takıldı") || !strings.Contains(got, "boş yanıt") {
		t.Fatalf("rollup = %q", got)
	}
}

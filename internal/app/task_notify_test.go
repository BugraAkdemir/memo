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

// Whoever is named for the list is gone: the report is the one made of facts, and
// it says why the list ended.
func TestGenerateTaskReport_NamedProviderCannotBeUsed(t *testing.T) {
	a, sm := taskProvidersApp(t)
	reqs := &capturedRequests{}
	inUse := newSendMessageTestApp(t, reqs)
	a.providerRouter, a.providerCfgMgr, a.activeProviderName = inUse.providerRouter, inUse.providerCfgMgr, "test"
	for _, header := range []string{"# sağlayıcı: local\n", "# mod: worker\n# sağlayıcı: old\n", "# doğrulayıcı: old\n"} {
		tl, _ := listFromTaskMd(t, a, sm, header+"\n- [ ] a private item\n")
		tl.Note = "why it ended"
		if got := a.generateTaskReport(tl); got != "" {
			t.Errorf("%q: report = %q", header, got)
		}
		if got := factualTaskRollup(tl, "en"); got != "0/1 items done\nwhy it ended" {
			t.Errorf("%q: facts = %q", header, got)
		}
	}
	if got := reqs.String(); got != "" {
		t.Errorf("went to the provider in use:\n%s", got)
	}
	tl, _ := listFromTaskMd(t, a, sm, "\n- [ ] an item\n")
	if a.generateTaskReport(tl); !reqs.containsAny("an item") {
		t.Error("a list that names nobody gets no report from the provider in use any more")
	}
}

// The live line about another provider is in the language of the person.
func TestDispatchTaskEvent_ProviderChangedInTheirLanguage(t *testing.T) {
	a, _ := newSelfDrivingTaskApp(t)
	var line string
	a.taskNotifyBus = taskloop.NewNotifyBus()
	a.taskloopEngine = taskloop.NewEngine(a.taskloopStore, nil, nil, func(bool) {}, func(_, data string) { line = data })
	for lang, want := range map[string]string{"en": "Provider changed → home", "tr": "Sağlayıcı değişti → home"} {
		a.cfg.Identity.UILanguage = lang
		a.dispatchTaskEvent("taskloop:provider_switched", "L1:home")
		if !strings.HasSuffix(line, want) {
			t.Errorf("%s: %q, want %q", lang, line, want)
		}
	}
}

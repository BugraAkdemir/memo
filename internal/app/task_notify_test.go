package app

import (
	"context"
	"encoding/json"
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

type notifySenderFunc func(taskloop.Notification)

func (f notifySenderFunc) SendNotification(_ context.Context, n taskloop.Notification) error {
	f(n)
	return nil
}

// A list that waits to try again says when and why in words, wherever a person reads
// it: in its chat, on the live card there and in the message to the phone.
func TestWaitingToTryAgain_InWords(t *testing.T) {
	for lang, want := range map[string]string{
		"en": "trying again in 5 min (attempt 1/2). Reason: No answer: try later.",
		"tr": "5 dk sonra yeniden denenecek (1/2. deneme). Sebep: No answer: try later.",
	} {
		a, sm := newSelfDrivingTaskApp(t)
		a.cfg.Identity.UILanguage = lang
		tl, _ := listFromTaskMd(t, a, sm, "- [ ] a\n")
		phone := ""
		a.taskNotifyBus = taskloop.NewNotifyBus()
		a.taskNotifyBus.AddSender(notifySenderFunc(func(n taskloop.Notification) { phone = formatTaskNotification(n, lang) }))
		card, unsub := a.SubscribeTaskEvents()

		const event = "taskloop:waiting_retry"
		data := tl.ID + ":1/2:5m0s:No answer: try later."
		a.publishTaskEvent(event, data)
		a.dispatchTaskEvent(event, data)
		unsub()

		var ev taskChatEvent
		if err := json.Unmarshal([]byte(<-card), &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Detail != want {
			t.Errorf("%s: live card: %q, want %q", lang, ev.Detail, want)
		}
		if !strings.HasSuffix(phone, "("+want+")") {
			t.Errorf("%s: phone: %q, want %q in it", lang, phone, want)
		}
		if msgs := sm.GetActiveMessagesForSession(tl.ChatID); len(msgs) != 1 || !strings.HasSuffix(msgs[0].Content, " — "+want) {
			t.Errorf("%s: chat: %+v, want one message with %q", lang, msgs, want)
		}
	}
}

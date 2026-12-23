package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"memo/internal/api"
	"memo/internal/calendar"
	"memo/internal/config"
	"memo/internal/intent"
	"memo/internal/memory"
	"memo/internal/mood"
	"memo/internal/routine"
	"memo/internal/stt"
	"memo/internal/taskloop"
)

const (
	askedInTest    = "zebrafish: what does the doctor's letter say?"
	answeredInTest = "periwinkle: the letter says nothing serious"
)

// answeringProvider gives the same answer to every request, streamed or not.
func answeringProvider(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"stream":true`) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, answeredInTest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: [DONE]\n\n", answeredInTest)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func assertNotLogged(t *testing.T, log string) {
	t.Helper()
	for _, line := range strings.Split(log, "\n") {
		if strings.Contains(line, "zebrafish") || strings.Contains(line, "periwinkle") {
			t.Errorf("a text is in the log: %s", line)
		}
	}
}

// Every message was written to backend.log word for word, those of Incognito
// too, and the log is what people are asked for in a bug report.
func TestLog_HoldsNothingOfAConversation(t *testing.T) {
	a, _, chatID := chatAppOn(t, answeringProvider(t).URL)
	logged := recordLog(t)
	ctx := context.Background()
	answered := func(ch <-chan api.StreamChunk) {
		t.Helper()
		var text strings.Builder
		for c := range ch {
			if c.Error != "" {
				t.Fatalf("the turn failed: %s", c.Error)
			}
			text.WriteString(c.Content)
		}
		if !strings.Contains(text.String(), answeredInTest) {
			t.Fatalf("answer = %q", text.String())
		}
	}

	for _, private := range []bool{false, true} {
		if private {
			a.ToggleIncognito(true)
		}
		if got := a.SendMessage(askedInTest); !strings.Contains(got, answeredInTest) {
			t.Fatalf("private=%v: answer = %q", private, got)
		}
		answered(a.SendMessageStream(ctx, askedInTest))
		answered(a.SendMessageStreamTo(ctx, chatID, askedInTest))
		answered(a.SendAttachmentStream(ctx, chatID, askedInTest, "letter.txt", []byte(answeredInTest), false))
	}
	a.ToggleIncognito(false)
	readAll(t, a.SendMessageStreamToAsAgent(ctx, chatID, askedInTest)) // no agent here: an error, after the log line
	answered(a.SendMessageWithImageStreamTo(ctx, chatID, askedInTest, fakePNG("letter"), "image/png", false))
	readAll(t, a.SendLiveDelegatedMessageStream(ctx, askedInTest, 0))

	log := logged()
	assertNotLogged(t, log)
	// What helps with a problem stays: which chat, how much.
	if want := fmt.Sprintf("SendMessageStreamTo(%s): %d chars", chatID, len(askedInTest)); !strings.Contains(log, want) {
		t.Errorf("the log does not say %q", want)
	}
}

func TestLog_HoldsNothingOfWhatMemoRemembersOrIsSent(t *testing.T) {
	a, _, _ := chatAppOn(t, answeringProvider(t).URL)
	a.store = newExtractionTestStore(t)
	drainBackground(t, a) // again: it has to be done before the store closes
	a.cfg.Memory = config.MemoryConfig{MemoryEnabled: true}
	cal, err := calendar.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cal.Close() })
	a.calendarStore = cal
	a.lifecycleCtx = context.Background()
	speech := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"text":%q}`, askedInTest)
	}))
	t.Cleanup(speech.Close)
	a.sttRouter = stt.NewRouter([]stt.ProviderConfig{{Type: stt.ProviderCustom, Name: "mine", BaseURL: speech.URL, Enabled: true}})
	logged := recordLog(t)
	ctx := context.Background()

	a.saveMemorySync(ctx, memory.AllProjects, askedInTest, answeredInTest)
	a.cfg.Memory.AutoFactExtraction = true
	for range 2 { // the second time it is a duplicate
		a.extractAndPinFacts(ctx, "", askedInTest, 1)
	}
	if facts, _ := a.store.GetPinnedFacts(ctx, memory.AllProjects); len(facts) != 1 {
		t.Fatalf("facts = %+v, want one", facts)
	}

	a.intentExtractor = intent.NewExtractor(func(context.Context, string, string) (string, error) {
		return `{"has_intent": true, "is_calendar_event": true, "summary": "zebrafish", "event_title": "zebrafish",
			"event_time_iso": "` + time.Now().Add(48*time.Hour).Format("2006-01-02T15:04:05") + `", "time_explicit": true}`, nil
	})
	a.processMessageIntent("zebrafish: doctor's appointment on Friday at 15:00", intent.SourceChat, "", time.Now())
	if events, _ := cal.ListUpcoming(ctx, time.Now(), 10); len(events) != 1 {
		t.Fatalf("events = %+v, want one", events)
	}

	a.emitEvent("mail:received", `{"from":"zebrafish","subject":"periwinkle"}`)
	if text, err := a.TranscribeAudio([]byte("audio")); err != nil || text != askedInTest {
		t.Fatalf("TranscribeAudio = %q, %v", text, err)
	}

	assertNotLogged(t, logged())
}

// A model that answers with something else than the JSON it was asked for: the
// error is logged, and the answer is about what the person wrote.
func TestLog_HoldsNoAnswerThatCouldNotBeRead(t *testing.T) {
	a, _, _ := chatAppOn(t, answeringProvider(t).URL)
	logged := recordLog(t)
	ctx := context.Background()
	answer := func(context.Context, string, string) (string, error) { return answeredInTest, nil }

	mood.NewScorer(answer).Score(ctx, askedInTest)
	if _, err := intent.NewExtractor(answer).Extract(ctx, askedInTest, intent.SourceChat, "", time.Now()); err != nil {
		assertNotLogged(t, err.Error())
	}
	_, planErr := taskloop.ParsePlannerJSON(answeredInTest)
	_, configErr := a.askPlanConfigLLM(ctx, &taskRunConfig{}, nil, []string{"a task"})
	_, routineErr := routine.NewExtractor(answer).Extract(ctx, askedInTest, time.Now())
	_, _, reviewErr := taskloop.ExtractAndParseReview("{" + answeredInTest + "}")
	for name, err := range map[string]error{
		"plan": planErr, "plan config": configErr, "routine": routineErr, "review": taskloop.ReviewErrorReason(reviewErr),
	} {
		if err == nil {
			t.Errorf("%s: no error for an answer that is no JSON", name)
			continue
		}
		assertNotLogged(t, name+": "+err.Error())
	}
	if plain := errors.New("no connection"); taskloop.ReviewErrorReason(plain) != plain {
		t.Error("the reason of a plain error got lost")
	}

	assertNotLogged(t, logged())
}

// Why a step did not pass its check is written by the checking model. The person
// reads it in the task list; the log gets only that the check failed.
func TestLog_HoldsNoReasonOfAFailedCheck(t *testing.T) {
	store, err := taskloop.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	list, err := store.Create("chat", "letter", []string{"answer the letter"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetMode(list.ID, taskloop.ModePlanner); err != nil {
		t.Fatal(err)
	}
	stuck := make(chan struct{}, 1)
	engine := taskloop.NewEngine(store,
		func(context.Context, string, string) (string, error) { return "", nil },
		func(context.Context, string, string) (bool, string, error) { return true, "", nil },
		func(bool) {}, func(name, data string) {
			if name == "taskloop:activity" && strings.Contains(data, "step_stuck") {
				stuck <- struct{}{}
			}
		},
		taskloop.WithAutoApprovePlan(true),
		taskloop.WithMaxExecutorAttempts(2), // tried again once, then stuck: both are logged
		taskloop.WithPlanner(func(_ context.Context, listID, _, _, _ string, _ []string, _ string) (*taskloop.Plan, error) {
			return &taskloop.Plan{ListID: listID, Steps: []taskloop.PlanStep{{ID: "S1", ItemID: "1", Text: "write"}}}, nil
		}),
		taskloop.WithStepRunner(func(context.Context, string, taskloop.PlanStep, string) (string, error) { return "written", nil }),
		taskloop.WithAcceptanceChecker(func(context.Context, string, taskloop.PlanStep) (bool, string, error) {
			return false, answeredInTest, nil
		}),
	)
	logged := recordLog(t)
	if err := engine.Start(context.Background(), list.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stuck:
	case <-time.After(20 * time.Second):
		t.Fatal("the step did not get stuck")
	}
	engine.Shutdown(context.Background())

	plan, err := store.GetPlan(list.ID)
	if err != nil {
		t.Fatal(err)
	}
	if note := plan.Steps[0].Note; !strings.Contains(note, answeredInTest) {
		t.Errorf("the list does not say what was missing: %q", note)
	}
	log := logged()
	assertNotLogged(t, log)
	if got := strings.Count(log, "did not pass its check"); got != 2 {
		t.Errorf("the log says %d times that the check failed, want 2:\n%s", got, log)
	}
}

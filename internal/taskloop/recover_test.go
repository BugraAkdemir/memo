package taskloop

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// waitIdle waits until the engine has let go of a list; its status is written a
// moment earlier.
func waitIdle(t *testing.T, e *Engine, id string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for e.IsRunning(id) {
		if time.Now().After(deadline) {
			t.Fatal("the engine did not let go of the list")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func english(_, en string) string { return en }

func TestRetryFailed_WorkerListRunsOnlyWhatFailed(t *testing.T) {
	store, _ := NewStore(t.TempDir())
	tl, _ := store.Create("c1", "T", []string{"first", "second"})

	var mu sync.Mutex
	broken := true
	ran := map[string]int{}
	eng := NewEngine(store,
		func(ctx context.Context, chatID, prompt string) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			ran[prompt]++
			if prompt == "second" && broken {
				return "", errors.New("boom")
			}
			return "wrote " + prompt, nil
		},
		func(ctx context.Context, itemText, workerOutput string) (bool, string, error) { return true, "", nil },
		func(bool) {}, nil,
		WithText(english),
	)
	if err := eng.Start(context.Background(), tl.ID); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, store, tl.ID, taskListDone, 3*time.Second)
	waitIdle(t, eng, tl.ID)

	got, _ := store.Get(tl.ID)
	if got.Items[0].Result != "wrote first" {
		t.Errorf("result of the finished item = %q", got.Items[0].Result)
	}
	if got.Items[1].Status != "stuck" || !strings.Contains(got.Items[1].Note, "boom") || strings.Contains(got.Items[1].Note, "hatası") {
		t.Errorf("stuck item = %+v, want the reason in English", got.Items[1])
	}
	if info := store.List()[0]; info.StuckCount != 1 || info.DoneCount != 1 || info.ChatID != "c1" {
		t.Errorf("list info = %+v", info)
	}

	mu.Lock()
	broken = false
	mu.Unlock()
	if err := eng.RetryFailed(context.Background(), tl.ID); err != nil {
		t.Fatalf("RetryFailed: %v", err)
	}
	waitForStatus(t, store, tl.ID, taskListDone, 3*time.Second)
	waitIdle(t, eng, tl.ID)
	got, _ = store.Get(tl.ID)
	if got.Items[1].Status != "done" || got.Items[1].Note != "" {
		t.Errorf("retried item = %+v, want done without the old reason", got.Items[1])
	}
	mu.Lock()
	defer mu.Unlock()
	if ran["first"] != 1 || ran["second"] != 2 {
		t.Errorf("runs = %v, want the finished item left alone", ran)
	}
}

func TestRetryFailed_PlannerListRedoesOnlyStuckSteps(t *testing.T) {
	store, _ := NewStore(t.TempDir())
	tl, _ := store.Create("c1", "T", []string{"item a", "item b"})
	_ = store.SetMode(tl.ID, ModePlanner)
	plan := Plan{Steps: []PlanStep{
		{ID: "S1", ItemID: "1", Text: "write a"},
		{ID: "S2", ItemID: "2", Text: "write b", DependsOn: []string{"S1"}},
		{ID: "S3", ItemID: "2", Text: "check b", DependsOn: []string{"S2"}},
	}}
	var mu sync.Mutex
	broken := true
	eng, _, stepped := newPlanExecEngine(t, store, plan,
		WithAutoApprovePlan(true),
		WithMaxExecutorAttempts(1),
		WithText(english),
		WithAcceptanceChecker(func(ctx context.Context, listID string, step PlanStep) (bool, string, error) {
			mu.Lock()
			defer mu.Unlock()
			return step.ID != "S2" || !broken, "b.txt is missing", nil
		}),
	)
	_ = eng.Start(context.Background(), tl.ID)
	waitForStatus(t, store, tl.ID, taskListDone, 4*time.Second)
	waitIdle(t, eng, tl.ID)

	got, _ := store.Get(tl.ID)
	if !strings.Contains(got.Items[0].Result, "S1 — did S1") {
		t.Errorf("result of the finished item = %q", got.Items[0].Result)
	}
	if note := got.Items[1].Note; !strings.Contains(note, "S2") || !strings.Contains(note, "write b") || !strings.Contains(note, "b.txt is missing") {
		t.Errorf("reason = %q, want the step that failed and why", note)
	}

	mu.Lock()
	broken = false
	mu.Unlock()
	if err := eng.RetryFailed(context.Background(), tl.ID); err != nil {
		t.Fatalf("RetryFailed: %v", err)
	}
	// S1, S2 (failed), then S2 and S3.
	deadline := time.Now().Add(4 * time.Second)
	for {
		got, _ = store.Get(tl.ID)
		if got.Status == taskListDone && got.Items[1].Status == "done" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("list after the retry = %+v", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
	waitIdle(t, eng, tl.ID)
	if *stepped != 4 {
		t.Errorf("step runs = %d, want 4", *stepped)
	}
}

// A step that is cut off by a pause used to stay "running" in the saved plan, and
// nothing ever picked it up again: the item ended stuck after a resume.
func TestPlanner_PausedStepIsPickedUpAgain(t *testing.T) {
	store, _ := NewStore(t.TempDir())
	tl, _ := store.Create("c1", "T", []string{"item"})
	_ = store.SetMode(tl.ID, ModePlanner)

	started := make(chan struct{}, 2)
	var mu sync.Mutex
	hang := true
	eng := NewEngine(store,
		func(ctx context.Context, chatID, prompt string) (string, error) { return "ok", nil },
		func(ctx context.Context, itemText, workerOutput string) (bool, string, error) { return true, "", nil },
		func(bool) {}, nil,
		WithPlanner(func(ctx context.Context, listID, chatID, root, preamble string, items []string, gran string) (*Plan, error) {
			return &Plan{Steps: []PlanStep{{ID: "S1", ItemID: "1", Text: "x"}}}, nil
		}),
		WithStepRunner(func(ctx context.Context, listID string, step PlanStep, stateDoc string) (string, error) {
			started <- struct{}{}
			mu.Lock()
			wait := hang
			mu.Unlock()
			if wait {
				<-ctx.Done()
				return "", ctx.Err()
			}
			return "ok", nil
		}),
		WithAutoApprovePlan(true),
		WithMaxExecutorAttempts(1),
	)
	_ = eng.Start(context.Background(), tl.ID)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("the step never started")
	}
	eng.Stop(tl.ID)
	// Stop lets go of the list at once; wait for the cut-off run itself.
	eng.runWG.Wait()

	mu.Lock()
	hang = false
	mu.Unlock()
	if err := eng.Start(context.Background(), tl.ID); err != nil {
		t.Fatalf("resume: %v", err)
	}
	waitForStatus(t, store, tl.ID, taskListDone, 3*time.Second)
	if got, _ := store.Get(tl.ID); got.Items[0].Status != "done" {
		t.Fatalf("item = %+v, want done after the resume", got.Items[0])
	}
}

func TestFailedPlanSaysWhyAndCanBeStartedAgain(t *testing.T) {
	store, _ := NewStore(t.TempDir())
	tl, _ := store.Create("c1", "T", []string{"x"})
	_ = store.SetMode(tl.ID, ModePlanner)
	eng := NewEngine(store,
		func(ctx context.Context, chatID, prompt string) (string, error) { return "ok", nil },
		func(ctx context.Context, itemText, workerOutput string) (bool, string, error) { return true, "", nil },
		func(bool) {}, nil,
		WithPlanner(func(ctx context.Context, listID, chatID, root, preamble string, items []string, gran string) (*Plan, error) {
			return &Plan{Steps: []PlanStep{{ID: "S1", ItemID: "1", Text: "x"}}}, nil
		}),
		WithAutoApprovePlan(true),
		WithText(english),
	)
	_ = eng.Start(context.Background(), tl.ID)
	waitForStatus(t, store, tl.ID, taskListFailed, 3*time.Second)
	waitIdle(t, eng, tl.ID)
	if got, _ := store.Get(tl.ID); !strings.Contains(got.Note, "not available") {
		t.Fatalf("note = %q, want the reason", got.Note)
	}

	WithStepRunner(func(ctx context.Context, listID string, step PlanStep, stateDoc string) (string, error) {
		return "ok", nil
	})(eng)
	if err := eng.RetryFailed(context.Background(), tl.ID); err != nil {
		t.Fatalf("RetryFailed: %v", err)
	}
	waitForStatus(t, store, tl.ID, taskListDone, 3*time.Second)
	if got, _ := store.Get(tl.ID); got.Note != "" {
		t.Errorf("note after a good run = %q", got.Note)
	}
}

func TestFinishedListKeepsItsResult(t *testing.T) {
	store, _ := NewStore(t.TempDir())
	tl, _ := store.Create("c1", "T", []string{"x"})
	_ = store.SetItemDone(tl.ID, tl.Items[0].ID)
	_ = store.SetStatus(tl.ID, taskListDone)
	eng := NewEngine(store,
		func(ctx context.Context, chatID, prompt string) (string, error) { return "ok", nil },
		func(ctx context.Context, itemText, workerOutput string) (bool, string, error) { return true, "", nil },
		func(bool) {}, nil,
	)

	eng.Cancel(tl.ID)
	if got, _ := store.Get(tl.ID); got.Status != taskListDone {
		t.Errorf("status after cancelling a finished list = %q, want done", got.Status)
	}
	if err := eng.RetryFailed(context.Background(), tl.ID); !errors.Is(err, ErrNothingToRetry) {
		t.Errorf("RetryFailed on a list without failures = %v, want ErrNothingToRetry", err)
	}
}

func TestStartTwiceIsRecognisable(t *testing.T) {
	store, _ := NewStore(t.TempDir())
	tl, _ := store.Create("c1", "T", []string{"x"})
	release := make(chan struct{})
	eng := NewEngine(store,
		func(ctx context.Context, chatID, prompt string) (string, error) { <-release; return "ok", nil },
		func(ctx context.Context, itemText, workerOutput string) (bool, string, error) { return true, "", nil },
		func(bool) {}, nil,
		WithText(english),
	)
	if err := eng.Start(context.Background(), tl.ID); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := eng.Start(context.Background(), tl.ID); !errors.Is(err, ErrAlreadyRunning) || err.Error() != "This list is already running." {
		t.Errorf("second Start = %v", err)
	}
	close(release)
	waitForStatus(t, store, tl.ID, taskListDone, 3*time.Second)
	waitIdle(t, eng, tl.ID)
}

func TestTruncateLineKeepsWholeLetters(t *testing.T) {
	if got := truncateLine("aşş", 2); got != "a…" {
		t.Errorf("truncateLine = %q, want the letter left out whole", got)
	}
}

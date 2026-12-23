package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"memo/internal/config"
	"memo/internal/taskloop"
)

func TestTaskFinishMessage_SaysWhyAndWhatToDo(t *testing.T) {
	a, sm := newSelfDrivingTaskApp(t)
	a.cfg = &config.AppConfig{Identity: config.IdentityConfig{UILanguage: "en"}}
	chat := sm.NewAgentChat(t.TempDir())

	tl, err := a.CreateTaskList(chat, "Site", []string{"build page", "add search"})
	if err != nil {
		t.Fatalf("CreateTaskList: %v", err)
	}
	if err := a.taskloopStore.SetNote(tl.ID, "the plan could not be made"); err != nil {
		t.Fatal(err)
	}
	a.postTaskFinishMessage(tl.ID + ":failed")

	if err := a.taskloopStore.SetNote(tl.ID, ""); err != nil {
		t.Fatal(err)
	}
	_ = a.taskloopStore.SetItemDone(tl.ID, tl.Items[0].ID)
	_ = a.taskloopStore.SetItemStuck(tl.ID, tl.Items[1].ID, "the test failed")
	a.postTaskFinishMessage(tl.ID + ":done")

	msgs := sm.GetActiveMessagesForSession(chat)
	if len(msgs) != 2 {
		t.Fatalf("messages = %d, want 2", len(msgs))
	}
	if got := msgs[0].Content; !strings.Contains(got, "Task failed") || !strings.Contains(got, "the plan could not be made") {
		t.Errorf("failed list: %q", got)
	}
	if got := msgs[1].Content; !strings.Contains(got, "1/2") || !strings.Contains(got, "add search: the test failed") || !strings.Contains(got, "try the unfinished ones again") {
		t.Errorf("partly finished list: %q", got)
	}
}

func TestRetryAndCancelOfAFinishedList(t *testing.T) {
	a, sm := newSelfDrivingTaskApp(t)
	chat := sm.NewAgentChat(t.TempDir())
	tl, err := a.CreateTaskList(chat, "Site", []string{"build page"})
	if err != nil {
		t.Fatalf("CreateTaskList: %v", err)
	}
	_ = a.taskloopStore.SetItemDone(tl.ID, tl.Items[0].ID)
	_ = a.taskloopStore.SetStatus(tl.ID, "done")

	if err := a.RetryTaskList(context.Background(), tl.ID); !errors.Is(err, taskloop.ErrNothingToRetry) {
		t.Errorf("retry = %v, want ErrNothingToRetry", err)
	}
	if err := a.CancelTaskList(tl.ID); err == nil {
		t.Error("a finished list was cancelled")
	}
	if got, _ := a.taskloopStore.Get(tl.ID); got.Status != "done" {
		t.Errorf("status = %q, want done", got.Status)
	}
}

// Text that is no plan used to be written over Plan.md; approving then ran the
// earlier plan without a word about the edit.
func TestSaveTaskPlanMd_RefusesTextWithoutAPlan(t *testing.T) {
	a, sm := newSelfDrivingTaskApp(t)
	dir := t.TempDir()
	chat := sm.NewAgentChat(dir)
	tl, err := a.CreateTaskListFromTaskMd(chat, "Site", writeTaskMd(t, dir, "- [ ] build page\n"))
	if err != nil {
		t.Fatalf("CreateTaskListFromTaskMd: %v", err)
	}
	planPath := taskloop.PlanMdPath(filepath.Join(dir, "Task.md"))
	plan := taskloop.Plan{Steps: []taskloop.PlanStep{{ID: "S1", ItemID: "1", Text: "write it"}}}
	if err := taskloop.WritePlanMd(planPath, plan, nil); err != nil {
		t.Fatal(err)
	}

	if err := a.SaveTaskPlanMd(tl.ID, "# just words"); err == nil {
		t.Error("text without a plan was accepted")
	}
	if p, err := taskloop.ParsePlanMd(planPath); err != nil || len(p.Steps) != 1 {
		t.Errorf("Plan.md after the refused save: %+v, %v", p, err)
	}
}

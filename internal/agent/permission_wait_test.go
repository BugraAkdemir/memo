package agent

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// A question nobody answers must not keep a turn waiting forever, however long
// the caller is willing to wait.
func TestPermissionWait_EndsWithNo(t *testing.T) {
	e := NewExecutor(t.TempDir(), nil, nil, nil)
	ctx := WithPermissionWait(context.Background(), 50*time.Millisecond)
	start := time.Now()
	_, err := e.ExecuteToolCall(ctx, "sess-1", "write_file", json.RawMessage(`{"path":"a.txt","content":"x"}`), nil)
	if err == nil {
		t.Fatal("an unanswered question must refuse the tool")
	}
	if time.Since(start) > 10*time.Second {
		t.Error("the caller's own wait was ignored")
	}
	if e.PendingPermission("sess-1") != nil {
		t.Error("the expired question is still offered")
	}
	if got := permissionWait(context.Background()); got != defaultPermissionWait {
		t.Errorf("default wait = %v", got)
	}
}

package webserver

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"memo/internal/models"
)

func TestHandleMascotActivity(t *testing.T) {
	bridge := &swarmStubBridge{
		getActivityStatus: func() models.ActivityStatus {
			return models.ActivityStatus{State: models.ActivityWriting, ToolName: "edit_file"}
		},
	}
	s := &Server{fullBridge: bridge}

	req := httptest.NewRequest(http.MethodGet, "/api/mascot/activity", nil)
	w := httptest.NewRecorder()
	s.handleMascotActivity(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%q", w.Code, w.Body.String())
	}
	var got models.ActivityStatus
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.State != models.ActivityWriting || got.ToolName != "edit_file" {
		t.Fatalf("unexpected payload: %+v", got)
	}
}

// watchingBridge hands out one status after the other; each is replaced as soon
// as somebody watches it, the last one stays.
type watchingBridge struct {
	swarmStubBridge
	states []models.ActivityState
}

func (b *watchingBridge) WatchActivity() (models.ActivityStatus, <-chan struct{}) {
	changed := make(chan struct{})
	st := models.ActivityStatus{State: b.states[0]}
	if len(b.states) > 1 {
		b.states = b.states[1:]
		close(changed)
	}
	return st, changed
}

func TestHandleMascotActivity_Stream(t *testing.T) {
	b := &watchingBridge{states: []models.ActivityState{models.ActivityIdle, models.ActivityTool, models.ActivityWaiting}}
	srv := httptest.NewServer(http.HandlerFunc((&Server{fullBridge: b}).handleMascotActivity))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/?stream=1", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type = %q", ct)
	}
	var got []models.ActivityState
	lines := bufio.NewScanner(res.Body)
	for len(got) < 3 && lines.Scan() {
		data, ok := strings.CutPrefix(lines.Text(), "data: ")
		if !ok {
			continue
		}
		var st models.ActivityStatus
		if err := json.Unmarshal([]byte(data), &st); err != nil {
			t.Fatal(err)
		}
		got = append(got, st.State)
	}
	if want := []models.ActivityState{models.ActivityIdle, models.ActivityTool, models.ActivityWaiting}; !slices.Equal(got, want) {
		t.Errorf("stream = %v, want %v", got, want)
	}
}

func TestHandleMascotActivity_RejectsNonGet(t *testing.T) {
	s := &Server{fullBridge: &swarmStubBridge{}}
	req := httptest.NewRequest(http.MethodPost, "/api/mascot/activity", nil)
	w := httptest.NewRecorder()
	s.handleMascotActivity(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", w.Code)
	}
}

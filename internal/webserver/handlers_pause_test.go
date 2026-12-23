package webserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type pauseTestBridge struct {
	mockBridge
	paused bool
}

func (b *pauseTestBridge) EverythingPaused() bool { return b.paused }
func (b *pauseTestBridge) SetEverythingPaused(p bool) error {
	b.paused = p
	return nil
}

func TestPauseHandler(t *testing.T) {
	b := &pauseTestBridge{}
	s := &Server{bridge: b}
	call := func(method, body string) (int, string) {
		w := httptest.NewRecorder()
		s.handlePause(w, httptest.NewRequest(method, "/api/pause", strings.NewReader(body)))
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	if code, body := call(http.MethodGet, ""); code != http.StatusOK || body != `{"paused":false}` {
		t.Errorf("GET = %d %s", code, body)
	}
	if code, body := call(http.MethodPut, `{"paused":true}`); code != http.StatusOK || body != `{"paused":true}` || !b.paused {
		t.Errorf("PUT = %d %s, paused %v", code, body, b.paused)
	}
	// A body without the field must not resume by accident.
	if code, _ := call(http.MethodPut, "{}"); code != http.StatusBadRequest || !b.paused {
		t.Errorf("empty PUT = %d, paused %v", code, b.paused)
	}
}

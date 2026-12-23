package webserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"memo/internal/mcpserver"
)

type approvalBridge struct {
	*mockBridge
	err error
}

func (b approvalBridge) ResolveMCPApproval(string, bool) error { return b.err }

// The app tells the person apart "expired, nothing was sent" and "answered
// on another device" by these codes.
func TestHandleMCPApproval_StatusSaysWhyAnAnswerHadNoEffect(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{
		{nil, http.StatusOK},
		{mcpserver.ErrApprovalExpired, http.StatusGone},
		{mcpserver.ErrApprovalAnswered, http.StatusConflict},
	} {
		s := &Server{bridge: approvalBridge{&mockBridge{}, tc.err}}
		w := httptest.NewRecorder()
		s.handleMCPApproval(w, httptest.NewRequest(http.MethodPost, "/api/mcp/approvals/x", strings.NewReader(`{"approve":true}`)))
		if w.Code != tc.want {
			t.Errorf("%v: status %d, want %d", tc.err, w.Code, tc.want)
		}
	}
}

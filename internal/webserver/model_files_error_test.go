package webserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type codedError struct{}

func (codedError) Error() string     { return "Check your internet." }
func (codedError) ErrorCode() string { return "download_offline" }

// Without a connection the list of files used to come back empty, which the app
// showed as "this model has no files".
func TestModelFiles_SaysWhenItCannotAsk(t *testing.T) {
	s := &Server{fullBridge: &swarmStubBridge{modelFilesErr: codedError{}}}
	w := httptest.NewRecorder()
	s.handleModelFiles(w, httptest.NewRequest(http.MethodGet, "/api/models/files?repo=a/b", nil))
	if w.Code != http.StatusBadGateway || w.Header().Get(wordedErrorHeader) != "download_offline" ||
		strings.TrimSpace(w.Body.String()) != "Check your internet." {
		t.Fatalf("got %d %q %q", w.Code, w.Header().Get(wordedErrorHeader), w.Body.String())
	}
}

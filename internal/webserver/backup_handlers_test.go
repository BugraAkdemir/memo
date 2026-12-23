package webserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"memo/internal/apierr"
	"memo/internal/models"
)

type apiErrorBody struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

func decodeAPIError(t *testing.T, w *httptest.ResponseRecorder) apiErrorBody {
	t.Helper()
	var body apiErrorBody
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("the error is not JSON, so the app cannot read it: %q", w.Body.String())
	}
	return body
}

func TestHandleImport_ReportsWhyAndCanGoOn(t *testing.T) {
	stub := &swarmStubBridge{restoreErr: apierr.New(apierr.SafetyCopyFailed, errors.New("disk full"))}
	s := New(stub)

	w := httptest.NewRecorder()
	s.handleImport(w, httptest.NewRequest(http.MethodPost, "/api/import", strings.NewReader("zip")))
	if body := decodeAPIError(t, w); w.Code != http.StatusConflict || body.Code != apierr.SafetyCopyFailed || body.Error != "disk full" {
		t.Errorf("status %d, body %+v", w.Code, body)
	}

	w = httptest.NewRecorder()
	s.handleImport(w, httptest.NewRequest(http.MethodPost, "/api/import?without_copy=1", strings.NewReader("zip")))
	if w.Code != http.StatusOK {
		t.Errorf("after the person agreed: status %d, body %s", w.Code, w.Body.String())
	}

	stub.restoreErr = errors.New("unexpected")
	w = httptest.NewRecorder()
	s.handleImport(w, httptest.NewRequest(http.MethodPost, "/api/import", strings.NewReader("zip")))
	if body := decodeAPIError(t, w); w.Code != http.StatusInternalServerError || body.Code != "" || body.Error != "unexpected" {
		t.Errorf("an unknown error: status %d, body %+v", w.Code, body)
	}
}

func TestHandleBackups_ListAndRestore(t *testing.T) {
	stub := &swarmStubBridge{backupCopies: []models.BackupCopy{{Name: "pre_import_20261223_101500.zip", Kind: "before_restore", Size: 42}}}
	s := New(stub)

	w := httptest.NewRecorder()
	s.handleBackups(w, httptest.NewRequest(http.MethodGet, "/api/backups", nil))
	if !strings.Contains(w.Body.String(), `"name":"pre_import_20261223_101500.zip"`) {
		t.Errorf("list: %s", w.Body.String())
	}
	w = httptest.NewRecorder()
	s.handleBackupRestore(w, httptest.NewRequest(http.MethodPost, "/api/backups/restore", strings.NewReader(`{"name":"pre_import_20261223_101500.zip"}`)))
	if w.Code != http.StatusOK || stub.restoredCopy != "pre_import_20261223_101500.zip" {
		t.Errorf("restore: status %d, copy %q", w.Code, stub.restoredCopy)
	}
}

func TestHandleBackups_DailyCopySwitch(t *testing.T) {
	stub := &swarmStubBridge{}
	s := New(stub)
	call := func(method, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.handleBackups(w, httptest.NewRequest(method, "/api/backups", strings.NewReader(body)))
		return w
	}
	if w := call(http.MethodGet, ""); !strings.Contains(w.Body.String(), `"auto":{"enabled":true}`) {
		t.Errorf("on by default: %s", w.Body.String())
	}
	if w := call(http.MethodPut, `{"auto":false}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"auto":{"enabled":false}`) {
		t.Errorf("switched off: status %d, %s", w.Code, w.Body.String())
	}
	if w := call(http.MethodPut, `{}`); w.Code != http.StatusBadRequest || !stub.autoBackupOff {
		t.Errorf("a request that says nothing changed something: status %d", w.Code)
	}
}

func TestHandleSync_ReportsFailures(t *testing.T) {
	stub := &swarmStubBridge{
		syncErr:    apierr.New(apierr.SyncNotConfigured, errors.New("credentials missing")),
		syncStatus: models.SyncStatus{LastErrorCode: apierr.SyncDriveFull, LastErrorOp: "backup", LastError: "upload failed"},
	}
	s := New(stub)
	for name, h := range map[string]http.HandlerFunc{"trigger": s.handleSyncTrigger, "pull": s.handleSyncPull} {
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest(http.MethodPost, "/api/sync/"+name, nil))
		if body := decodeAPIError(t, w); w.Code != http.StatusBadRequest || body.Code != apierr.SyncNotConfigured {
			t.Errorf("%s: status %d, body %+v", name, w.Code, body)
		}
	}
	w := httptest.NewRecorder()
	s.handleSyncStatus(w, httptest.NewRequest(http.MethodGet, "/api/sync/status", nil))
	if !strings.Contains(w.Body.String(), `"last_error_code":"sync_drive_full"`) {
		t.Errorf("status: %s", w.Body.String())
	}
}

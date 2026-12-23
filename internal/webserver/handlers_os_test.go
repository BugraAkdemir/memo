// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"memo/internal/proactive"
)

func startMockSysdSocket(t *testing.T) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "sysd.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/health", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "mode": "hybrid"})
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

func TestOSHandlers_DoctorAndStatus(t *testing.T) {
	t.Setenv("KORTEKS_SYSD_SOCKET", startMockSysdSocket(t))
	t.Setenv("KORTEKS_OS_MODE", "1")

	s := &Server{}

	// 1. POST /api/os/doctor/event
	payload := proactive.DoctorEventPayload{
		Source: "hale-doctor",
		Report: proactive.DoctorHealthReport{
			Status:    "critical",
			CheckedAt: time.Now().UTC(),
			Incidents: []proactive.DoctorIncident{{
				ID:            "btrfs-io-warning",
				Category:      "btrfs",
				Severity:      "critical",
				Summary:       "Btrfs checksum mismatch detected",
				SuggestedTool: "sys_btrfs_snapshot",
				DetectedAt:    time.Now().UTC(),
			}},
		},
		VRAM: proactive.DoctorVRAMDecision{Action: "keep", Reason: "ok"},
	}
	raw, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/api/os/doctor/event", bytes.NewReader(raw))
	w := httptest.NewRecorder()
	s.handleOSDoctorEvent(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("doctor event status=%d body=%s", w.Code, w.Body.String())
	}

	// 2. GET /api/os/status
	reqStatus := httptest.NewRequest(http.MethodGet, "/api/os/status", nil)
	wStatus := httptest.NewRecorder()
	s.handleOSStatus(wStatus, reqStatus)
	if wStatus.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", wStatus.Code, wStatus.Body.String())
	}
	var statusResp map[string]any
	if err := json.Unmarshal(wStatus.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if statusResp["os_mode"] != true || statusResp["sysd_reachable"] != true {
		t.Fatalf("unexpected os status: %+v", statusResp)
	}
	if _, ok := statusResp["latest_doctor_report"]; !ok {
		t.Fatalf("expected latest_doctor_report in /api/os/status")
	}
}
